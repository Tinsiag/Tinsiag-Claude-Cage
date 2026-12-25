package vm

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"github.com/docker/go-units"
	"github.com/goccy/go-yaml"
	"github.com/opencontainers/go-digest"

	"github.com/lima-vm/lima/v2/pkg/driverutil"
	"github.com/lima-vm/lima/v2/pkg/limatype"
	"github.com/lima-vm/lima/v2/pkg/limatype/filenames"
	"github.com/lima-vm/lima/v2/pkg/limayaml"
	"github.com/lima-vm/lima/v2/pkg/yqutil"

	"github.com/Lee-xeo/Claude-Cage/internal/paths"
	"github.com/Lee-xeo/Claude-Cage/shared/guestidentity"
)

var (
	// ErrLinkedDisk is a disk image that is only complete with another file.
	ErrLinkedDisk = errors.New("虚拟磁盘依赖另一个镜像文件")
	// ErrImportedConfig is a package whose VM settings Cage would not have written.
	ErrImportedConfig = errors.New("导出包中的虚拟机配置无效")
)

// noProxyEnv keeps the host's proxy variables out of the guest, which has its
// own egress.
const noProxyEnv = `{"http_proxy":"","https_proxy":"","ftp_proxy":"","no_proxy":"","HTTP_PROXY":"","HTTPS_PROXY":"","FTP_PROXY":"","NO_PROXY":"","ALL_PROXY":"","all_proxy":""}`

const maxImportedConfig = 1 << 20

// NativePlatform is the guest architecture and VM type this build runs, in
// Lima's names.
func NativePlatform() (arch, vmType string) {
	return limatype.NewArch(runtime.GOARCH), limatype.DefaultDriver()
}

// Portable is a stopped VM as a package takes it.
type Portable struct {
	// Config is lima.yaml. It names no folder of this computer, and spells
	// out the guest account, which Lima otherwise derives from the account
	// running it.
	Config []byte
	// Disk is the file that holds the whole disk, DiskBytes the capacity the
	// guest sees.
	Disk       string
	DiskFormat string
	DiskBytes  int64
	Dir        string
}

// Export describes the VM name for a package. The VM must stay stopped until
// its disk has been read.
func (l *Lima) Export(ctx context.Context, name string) (Portable, error) {
	inst, err := l.inspect(ctx, name)
	if err != nil {
		return Portable{}, err
	}
	if inst.Config == nil {
		return Portable{}, errors.Join(inst.Errors...)
	}
	if len(inst.Config.AdditionalDisks) > 0 {
		return Portable{}, errors.New("这个环境使用了附加磁盘，无法完整导出。请先把附加磁盘上的数据移到系统盘并移除附加磁盘")
	}
	user := inst.Config.User
	account, err := json.Marshal(map[string]any{"name": user.Name, "home": user.Home, "comment": user.Comment, "uid": user.UID})
	if err != nil {
		return Portable{}, err
	}
	old, err := os.ReadFile(filepath.Join(inst.Dir, filenames.LimaYAML))
	if err != nil {
		return Portable{}, err
	}
	out := Portable{Dir: inst.Dir, DiskFormat: diskFormat(inst.Dir)}
	out.Config, err = yqutil.EvaluateExpression(ctx, yqutil.Join([]string{".mounts = []", ".user = (.user // {}) * " + string(account)}), old)
	if err != nil {
		return Portable{}, err
	}
	if out.DiskFormat == "" || (&Instance{VMType: inst.VMType, DiskFormat: out.DiskFormat}).DiskFromOtherDriver() {
		return Portable{}, fmt.Errorf("无法读取虚拟磁盘，或其格式 %q 不受支持", out.DiskFormat)
	}
	// An instance made by an old Lima has a link to its disk. The storage
	// itself may be a junction, which filepath.EvalSymlinks does not follow.
	if out.Disk, err = paths.Resolve(filepath.Join(inst.Dir, filenames.Disk)); err != nil {
		return Portable{}, err
	}
	out.DiskBytes = inst.Disk
	if out.DiskFormat == "qcow2" {
		out.DiskBytes, err = standaloneDisk(out.Disk)
	}
	return out, err
}

// importedConfig is all that PrepareImported takes from a package's lima.yaml.
type importedConfig struct {
	MinimumLimaVersion string `yaml:"minimumLimaVersion"`
	VMType             string `yaml:"vmType"`
	OS                 string `yaml:"os"`
	Arch               string `yaml:"arch"`
	Images             []struct {
		Location string `yaml:"location"`
		Arch     string `yaml:"arch"`
		Digest   string `yaml:"digest"`
		Variant  string `yaml:"variant"`
	} `yaml:"images"`
	CPUs      int    `yaml:"cpus"`
	Memory    string `yaml:"memory"`
	Disk      string `yaml:"disk"`
	Provision []struct {
		Mode   string `yaml:"mode"`
		Script string `yaml:"script"`
	} `yaml:"provision"`
	TimeZone string `yaml:"timezone"`
	User     struct {
		Name    string `yaml:"name"`
		Home    string `yaml:"home"`
		Comment string `yaml:"comment"`
		UID     uint32 `yaml:"uid"`
	} `yaml:"user"`
	Video struct {
		Display string `yaml:"display"`
	} `yaml:"video"`
	GuestIdentity *guestidentity.Identity `yaml:"guestIdentity"`
}

var (
	importedVersion = regexp.MustCompile(`^[0-9]{1,4}\.[0-9]{1,4}\.[0-9]{1,4}$`)
	importedUser    = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)
	importedHome    = regexp.MustCompile(`^/[A-Za-z0-9_][A-Za-z0-9_./-]{0,126}$`)
	importedZone    = regexp.MustCompile(`^[A-Za-z0-9_+/-]{1,64}$`)
)

// PrepareImported makes the instance folder dir, unpacked from a package,
// safe to start here. lima.yaml can open the host to the guest: shares,
// networks, forwarded ports, files copied out, playbooks run by the host. A
// package may come from someone else, so the file is written anew from the
// few fields a Cage VM needs, each checked. It has no share: the next start
// writes those of this computer. The disk in dir has to be complete by itself
// and of the format the VM type of this computer uses. PrepareImported
// returns the capacity the guest sees.
func (l *Lima) PrepareImported(ctx context.Context, dir string) (diskBytes int64, err error) {
	path := filepath.Join(dir, filenames.LimaYAML)
	old, err := readSmall(path, maxImportedConfig)
	if err != nil {
		return 0, err
	}
	var in importedConfig
	if err := yaml.Unmarshal(old, &in); err != nil {
		return 0, fmt.Errorf("%w：%w", ErrImportedConfig, err)
	}
	out, err := in.config()
	if err != nil {
		return 0, err
	}
	data, err := limayaml.Marshal(out, false)
	if err != nil {
		return 0, err
	}
	none, sshfs := []Mount{}, ReverseSSHFS
	edits, err := exprs(Settings{NoContainerd: true, noEphemeralPorts: true, noImplicitPortForwards: true, Mounts: &none, MountType: &sshfs})
	if err != nil {
		return 0, err
	}
	data, err = yqutil.EvaluateExpression(ctx, yqutil.Join(append(edits, ".propagateProxyEnv = false", ".env = "+noProxyEnv)), data)
	if err != nil {
		return 0, err
	}
	cfg, err := limayaml.LoadWithWarnings(ctx, data, path)
	if err == nil {
		err = driverutil.ResolveVMType(cfg)
	}
	if err == nil {
		err = limayaml.Validate(cfg, false)
	}
	if err == nil {
		err = NetworkConfined(cfg)
	}
	if err != nil {
		return 0, fmt.Errorf("%w：%w", ErrImportedConfig, err)
	}
	if arch, vmType := NativePlatform(); *cfg.Arch != arch || *cfg.VMType != vmType {
		return 0, fmt.Errorf("%w：需要 %s 的 %s 虚拟机", ErrImportedConfig, *cfg.Arch, *cfg.VMType)
	}
	disk := &Instance{VMType: *cfg.VMType, DiskFormat: diskFormat(dir)}
	if disk.DiskFormat == "" || disk.DiskFromOtherDriver() {
		return 0, fmt.Errorf("%w：虚拟磁盘格式 %q 不能在本机使用", ErrImportedConfig, disk.DiskFormat)
	}
	if disk.DiskFormat == "qcow2" {
		diskBytes, err = standaloneDisk(filepath.Join(dir, filenames.Disk))
	} else {
		diskBytes, err = units.RAMInBytes(*cfg.Disk)
	}
	if err != nil {
		return 0, err
	}
	return diskBytes, replaceFile(path, data, 0o644)
}

func (in importedConfig) config() (*limatype.LimaYAML, error) {
	invalid := func(field string) (*limatype.LimaYAML, error) {
		return nil, fmt.Errorf("%w：%s", ErrImportedConfig, field)
	}
	out := &limatype.LimaYAML{MountTypesUnsupported: []string{limatype.NINEP}}
	if in.MinimumLimaVersion != "" {
		if !importedVersion.MatchString(in.MinimumLimaVersion) {
			return invalid("minimumLimaVersion")
		}
		out.MinimumLimaVersion = &in.MinimumLimaVersion
	}
	if in.OS != "" && in.OS != limatype.LINUX {
		return invalid("os")
	}
	arch, vmType := NativePlatform()
	if in.Arch != "" && in.Arch != arch {
		return invalid("arch")
	}
	if in.VMType != "" && in.VMType != vmType {
		return invalid("vmType")
	}
	// Lima requires an image, and downloads it only for a VM without a disk.
	// An environment installed from a local file names that file, which is not
	// here; its digest still keeps any other image out.
	for _, image := range in.Images {
		file := limatype.File{Location: image.Location, Arch: image.Arch, Digest: digest.Digest(image.Digest)}
		if file.Digest.Validate() != nil {
			continue
		}
		if !strings.HasPrefix(file.Location, "https://") {
			file.Location = debianImageMirrors[0].base + file.Digest.Encoded()
		}
		out.Images = append(out.Images, limatype.Image{File: file, Variant: image.Variant})
	}
	if len(out.Images) == 0 {
		return invalid("images")
	}
	// The memory and CPUs of this computer's settings replace these on start.
	if in.CPUs < 0 || in.CPUs > 1024 {
		return invalid("cpus")
	}
	if in.CPUs > 0 {
		out.CPUs = &in.CPUs
	}
	for _, size := range []struct {
		name, value string
		field       **string
	}{{"memory", in.Memory, &out.Memory}, {"disk", in.Disk, &out.Disk}} {
		if size.value == "" {
			continue
		}
		if n, err := units.RAMInBytes(size.value); err != nil || n <= 0 {
			return invalid(size.name)
		}
		value := size.value
		*size.field = &value
	}
	// These scripts run in the guest, whose disk the package brings anyway.
	for _, p := range in.Provision {
		switch p.Mode {
		case limatype.ProvisionModeDependency, limatype.ProvisionModeSystem, limatype.ProvisionModeBoot, limatype.ProvisionModeUser:
		default:
			continue
		}
		if p.Script == "" {
			continue
		}
		script := p.Script
		out.Provision = append(out.Provision, limatype.Provision{Mode: p.Mode, Script: &script})
	}
	if in.TimeZone != "" {
		if !importedZone.MatchString(in.TimeZone) {
			return invalid("timezone")
		}
		out.TimeZone = &in.TimeZone
	}
	user := in.User
	if !importedUser.MatchString(user.Name) || user.Name == "root" {
		return invalid("user.name")
	}
	if !importedHome.MatchString(user.Home) || path.Clean(user.Home) != user.Home {
		return invalid("user.home")
	}
	// The number comes from the account of the exporting computer: six digits
	// on Windows with the tools of Git, more with a directory service.
	if slices.Contains([]uint32{0, math.MaxUint16 - 1, math.MaxUint16, math.MaxUint32 - 1, math.MaxUint32}, user.UID) {
		return invalid("user.uid")
	}
	if len(user.Comment) > 256 || strings.ContainsAny(user.Comment, ":\r\n\x00") {
		return invalid("user.comment")
	}
	out.User = limatype.User{Name: &user.Name, Home: &user.Home, Comment: &user.Comment, UID: &user.UID}
	if in.GuestIdentity != nil {
		if err := in.GuestIdentity.Validate(); err != nil {
			return invalid("guestIdentity")
		}
		out.GuestIdentity = in.GuestIdentity
	}
	// VirGL, the one display besides Lima's own that Cage sets.
	if in.Video.Display == "egl-headless" && runtime.GOOS == "linux" {
		out.VMType, out.Video.Display = &vmType, &in.Video.Display
	}
	return out, nil
}

// qcow2 header fields, as in QEMU's docs/interop/qcow2.txt.
const (
	qcow2HeaderBytes   = 104
	qcow2BackingFile   = 8
	qcow2VirtualSize   = 24
	qcow2Encryption    = 32
	qcow2Incompatible  = 72
	qcow2Corrupt       = 1 << 1
	qcow2ExternalData  = 1 << 2
	qcow2KnownFeatures = 1<<0 | qcow2Corrupt | qcow2ExternalData | 1<<3 | 1<<4
)

// standaloneDisk returns the capacity of the qcow2 image at path, and fails
// unless the image holds its whole disk. QEMU opens the backing or data file
// an image names wherever it is, so one made for the purpose would show the
// guest a file of the host.
func standaloneDisk(path string) (int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	h := make([]byte, qcow2HeaderBytes)
	if n, err := io.ReadFull(f, h); err != nil && (!errors.Is(err, io.ErrUnexpectedEOF) || n < 72) {
		return 0, fmt.Errorf("%w：虚拟磁盘不完整", ErrImportedConfig)
	}
	version := binary.BigEndian.Uint32(h[4:])
	if !bytes.Equal(h[:4], []byte("QFI\xfb")) || version != 2 && version != 3 {
		return 0, fmt.Errorf("%w：虚拟磁盘不是 qcow2 格式", ErrImportedConfig)
	}
	if binary.BigEndian.Uint64(h[qcow2BackingFile:]) != 0 {
		return 0, ErrLinkedDisk
	}
	size := binary.BigEndian.Uint64(h[qcow2VirtualSize:])
	if size == 0 || size > math.MaxInt64 || binary.BigEndian.Uint32(h[qcow2Encryption:]) != 0 {
		return 0, fmt.Errorf("%w：虚拟磁盘无法使用", ErrImportedConfig)
	}
	if version == 2 {
		return int64(size), nil
	}
	switch features := binary.BigEndian.Uint64(h[qcow2Incompatible:]); {
	case features&qcow2ExternalData != 0:
		return 0, ErrLinkedDisk
	case features&qcow2Corrupt != 0:
		return 0, fmt.Errorf("%w：虚拟磁盘已标记为损坏", ErrImportedConfig)
	case features&^uint64(qcow2KnownFeatures) != 0:
		return 0, fmt.Errorf("%w：虚拟磁盘使用了不支持的功能", ErrImportedConfig)
	}
	return int64(size), nil
}

func readSmall(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err == nil && int64(len(data)) > limit {
		err = fmt.Errorf("%w：%s 过大", ErrImportedConfig, filepath.Base(path))
	}
	return data, err
}

// replaceFile writes data next to path and renames it there, so a crash leaves
// the old file or the new one.
func replaceFile(path string, data []byte, mode os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err == nil {
		err = f.Chmod(mode)
	}
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
