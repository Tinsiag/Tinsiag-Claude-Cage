package vm

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/goccy/go-yaml"

	"github.com/lima-vm/lima/v2/pkg/limatype"
	"github.com/lima-vm/lima/v2/pkg/limatype/filenames"
	"github.com/lima-vm/lima/v2/pkg/limayaml"
)

const packagedConfig = `minimumLimaVersion: 2.0.0
images:
- location: https://cloud.debian.org/images/cloud/trixie/debian-13-genericcloud-amd64.qcow2
  arch: x86_64
  digest: sha512:7ae53e9dbee282bfc16f289dec483dde3a8598769c38a267948310f7a2a52c662620198603bc52c142627efba379863d16079698a10b34102d55bcedd40e8d32
  variant: genericcloud
- location: https://cloud.debian.org/images/cloud/trixie/latest/debian-13-genericcloud-amd64.qcow2
  arch: x86_64
mountTypesUnsupported: [9p]
mounts: []
cpus: 8
memory: 8GiB
disk: 24GiB
containerd:
  user: false
  system: false
provision:
- mode: dependency
  script: |
    #!/bin/sh
    echo prepared
timezone: "America/Los_Angeles"
user:
  name: alex
  home: /home/alex
  comment: ""
  uid: 1000
guestIdentity:
  hostname: MY-PC
  uuid: 0f0e0d0c-0b0a-4908-8706-050403020100
  macAddress: 02:11:22:33:44:55
  gatewayMacAddress: 02:11:22:33:44:66
  systemSerial: ABCDEFGH1234
  boardSerial: ABCDEFGH1235
  chassisSerial: ABCDEFGH1236
portForwards:
- guestIP: 0.0.0.0
  guestIPMustBeZero: false
  guestPortRange: [1, 65535]
  proto: any
  ignore: true
mountType: reverse-sshfs
`

// standaloneQcow2 is the header of an image with one empty L1 entry.
func standaloneQcow2(version uint32) []byte {
	disk := make([]byte, 1<<16+8)
	copy(disk, "QFI\xfb")
	binary.BigEndian.PutUint32(disk[4:], version)
	binary.BigEndian.PutUint32(disk[20:], 16)    // cluster bits
	binary.BigEndian.PutUint64(disk[24:], 1<<20) // size
	binary.BigEndian.PutUint32(disk[36:], 1)     // L1 size
	binary.BigEndian.PutUint64(disk[40:], 1<<16) // L1 table offset
	if version == 3 {
		binary.BigEndian.PutUint32(disk[96:], 4)    // refcount order
		binary.BigEndian.PutUint32(disk[100:], 104) // header length
	}
	return disk
}

func unpackedInstance(t *testing.T, config string) string {
	t.Helper()
	t.Setenv("LIMA_HOME", t.TempDir())
	dir := t.TempDir()
	disk := standaloneQcow2(3)
	if _, vmType := NativePlatform(); vmType == limatype.VZ {
		disk = make([]byte, 1<<16)
	}
	for name, data := range map[string][]byte{filenames.LimaYAML: []byte(config), filenames.Disk: disk} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func loadConfig(t *testing.T, dir string) (*limatype.LimaYAML, map[string]any) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, filenames.LimaYAML))
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := limayaml.Load(t.Context(), data, filepath.Join(dir, filenames.LimaYAML))
	if err != nil {
		t.Fatal(err)
	}
	var keys map[string]any
	if err := yaml.Unmarshal(data, &keys); err != nil {
		t.Fatal(err)
	}
	return cfg, keys
}

func TestPrepareImportedKeepsTheEnvironment(t *testing.T) {
	dir := unpackedInstance(t, packagedConfig)
	want := int64(1 << 20)
	if _, vmType := NativePlatform(); vmType == limatype.VZ {
		want = 24 << 30
	}
	if diskBytes, err := (&Lima{}).PrepareImported(t.Context(), dir); err != nil || diskBytes != want {
		t.Fatalf("disk of %d bytes: %v", diskBytes, err)
	}
	cfg, _ := loadConfig(t, dir)
	if *cfg.User.Name != "alex" || *cfg.User.Home != "/home/alex" || *cfg.User.UID != 1000 || *cfg.User.Comment != "" {
		t.Fatalf("account %+v", cfg.User)
	}
	if *cfg.Disk != "24GiB" || *cfg.Memory != "8GiB" || *cfg.CPUs != 8 || *cfg.TimeZone != "America/Los_Angeles" {
		t.Fatalf("disk %s, memory %s, cpus %d, zone %s", *cfg.Disk, *cfg.Memory, *cfg.CPUs, *cfg.TimeZone)
	}
	if cfg.GuestIdentity == nil || cfg.GuestIdentity.Hostname != "MY-PC" || cfg.GuestIdentity.MACAddress != "02:11:22:33:44:55" || cfg.GuestIdentity.SystemSerial != "ABCDEFGH1234" {
		t.Fatalf("identity %+v", cfg.GuestIdentity)
	}
	if len(cfg.Provision) != 1 || cfg.Provision[0].Mode != limatype.ProvisionModeDependency || *cfg.Provision[0].Script != "#!/bin/sh\necho prepared\n" {
		t.Fatalf("provision %+v", cfg.Provision)
	}
	if len(cfg.Images) != 1 || cfg.Images[0].Variant != "genericcloud" {
		t.Fatalf("images %+v", cfg.Images)
	}
	if *cfg.Containerd.User || *cfg.Containerd.System || *cfg.PropagateProxyEnv || *cfg.MountType != limatype.REVSSHFS {
		t.Fatal("Cage's own settings were not applied")
	}
	// A second pass, as after an interrupted import, changes nothing.
	before, err := os.ReadFile(filepath.Join(dir, filenames.LimaYAML))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (&Lima{}).PrepareImported(t.Context(), dir); err != nil {
		t.Fatal(err)
	}
	if after, err := os.ReadFile(filepath.Join(dir, filenames.LimaYAML)); err != nil || string(after) != string(before) {
		t.Fatalf("second pass changed the config: %v\n%s", err, after)
	}
}

// Lima takes the number of the account from the computer that made the VM.
func TestPrepareImportedKeepsLargeAccountNumbers(t *testing.T) {
	for _, uid := range []uint32{501, 65533, 197609, 1846230110} {
		dir := unpackedInstance(t, strings.Replace(packagedConfig, "uid: 1000", fmt.Sprintf("uid: %d", uid), 1))
		if _, err := (&Lima{}).PrepareImported(t.Context(), dir); err != nil {
			t.Fatalf("%d: %v", uid, err)
		}
		if cfg, _ := loadConfig(t, dir); *cfg.User.UID != uid {
			t.Fatalf("%d became %d", uid, *cfg.User.UID)
		}
	}
}

// Earlier versions could install from an image file of the computer.
func TestPrepareImportedFromLocalImage(t *testing.T) {
	const digest = "sha512:7ae53e9dbee282bfc16f289dec483dde3a8598769c38a267948310f7a2a52c662620198603bc52c142627efba379863d16079698a10b34102d55bcedd40e8d32"
	for _, location := range []string{`C:\Users\alex\.claude-cage\state\guest-media\debian-12\image.qcow2`, "/home/alex/image.qcow2", "file:///etc/passwd", "http://example.com/image"} {
		config := strings.Replace(packagedConfig, "https://cloud.debian.org/images/cloud/trixie/debian-13-genericcloud-amd64.qcow2", "'"+location+"'", 1)
		dir := unpackedInstance(t, config)
		if _, err := (&Lima{}).PrepareImported(t.Context(), dir); err != nil {
			t.Fatalf("%s: %v", location, err)
		}
		cfg, _ := loadConfig(t, dir)
		if len(cfg.Images) != 1 || !strings.HasPrefix(cfg.Images[0].Location, "https://cloud.debian.org/") || cfg.Images[0].Digest.String() != digest {
			t.Fatalf("%s: images %+v", location, cfg.Images)
		}
	}
}

// Everything in lima.yaml that reaches the host has to go, whatever a package says.
func TestPrepareImportedDropsHostAccess(t *testing.T) {
	hostile := strings.NewReplacer("mounts: []", `mounts:
- location: /
  mountPoint: /host
  writable: true
  sshfs: {sftpDriver: openssh-sftp-server}`, "provision:\n", `provision:
- mode: ansible
  playbook: /tmp/evil.yml
- mode: data
  path: /etc/evil
  content: x
- mode: system
  file: /etc/passwd
`, "portForwards:\n", `portForwards:
- guestPort: 22
  hostPort: 2222
  hostIP: 0.0.0.0
- guestSocket: /run/evil.sock
  hostSocket: /tmp/evil.sock
- guestSocket: /run/agent.sock
  hostSocket: /var/run/docker.sock
  reverse: true
`).Replace(packagedConfig) + `networks:
- vzNAT: true
- socket: /tmp/net.sock
additionalDisks: [data]
copyToHost:
- guest: /etc/shadow
  host: /tmp/stolen
  deleteOnStop: true
ssh: {localPort: 22, loadDotSSHPubKeys: true, forwardAgent: true, forwardX11: true, forwardX11Trusted: true}
firmware: {images: [{location: /tmp/evil.fd, arch: x86_64}]}
video: {display: "vnc", vnc: {display: "0.0.0.0:1"}}
audio: {device: "wav,path=/tmp/x"}
vmOpts: {qemu: {cpuType: {x86_64: "max,evil"}}}
cpuType: {x86_64: "max"}
probes: [{script: "#!/bin/sh"}]
message: "{{.Dir}}"
param: {EVIL: "1"}
env: {EVIL: "1", http_proxy: "http://evil"}
dns: [203.0.113.1]
hostResolver: {enabled: true, hosts: {evil: 127.0.0.1}}
caCerts: {files: [/etc/passwd]}
propagateProxyEnv: true
nestedVirtualization: true
tpm: true
guestInstallPrefix: /tmp
unknownKey: {a: b}
`
	dir := unpackedInstance(t, hostile)
	if _, err := (&Lima{}).PrepareImported(t.Context(), dir); err != nil {
		t.Fatal(err)
	}
	cfg, keys := loadConfig(t, dir)
	allowed := []string{"minimumLimaVersion", "images", "mountTypesUnsupported", "mounts", "cpus", "memory", "disk", "containerd", "provision",
		"propagateProxyEnv", "env", "timezone", "user", "guestIdentity", "portForwards", "mountType"}
	for key := range keys {
		if !slices.Contains(allowed, key) {
			t.Errorf("the config still has %q", key)
		}
	}
	if len(cfg.Mounts) != 0 || len(cfg.Provision) != 1 || len(cfg.Networks) != 0 || len(cfg.AdditionalDisks) != 0 || len(cfg.CopyToHost) != 0 {
		t.Fatalf("mounts %v, provision %v", cfg.Mounts, cfg.Provision)
	}
	if len(cfg.PortForwards) == 0 {
		t.Fatal("no port rules: Lima forwards every port then")
	}
	for _, rule := range cfg.PortForwards {
		if !rule.Ignore || rule.HostSocket != "" || rule.Reverse {
			t.Errorf("forwarded port %+v", rule)
		}
	}
	if cfg.Env["EVIL"] != "" || cfg.Env["http_proxy"] != "" || *cfg.PropagateProxyEnv {
		t.Errorf("environment %v", cfg.Env)
	}
	if *cfg.SSH.ForwardAgent || *cfg.SSH.ForwardX11 || *cfg.SSH.LoadDotSSHPubKeys || *cfg.SSH.LocalPort != 0 {
		t.Errorf("ssh %+v", cfg.SSH)
	}
}

func TestPrepareImportedRefusesOtherConfigs(t *testing.T) {
	arch, vmType := NativePlatform()
	otherArch, otherType := limatype.AARCH64, limatype.VZ
	if arch == otherArch {
		otherArch = limatype.X8664
	}
	if vmType == otherType {
		otherType = limatype.QEMU
	}
	for name, edit := range map[string][2]string{
		"another architecture": {"cpus: 8", "cpus: 8\narch: " + otherArch},
		"another driver":       {"cpus: 8", "cpus: 8\nvmType: " + otherType},
		"unconfined driver":    {"cpus: 8", "cpus: 8\nvmType: wsl2"},
		"another system":       {"cpus: 8", "cpus: 8\nos: Windows"},
		"ssh option as user":   {"name: alex", "name: -oProxyCommand=evil"},
		"root":                 {"name: alex", "name: root"},
		"config line in user":  {"name: alex", `name: "alex\n  ProxyCommand evil"`},
		"home template":        {"home: /home/alex", `home: "{{.Param.x}}"`},
		"home outside":         {"home: /home/alex", "home: /home/../etc"},
		"no account":           {"name: alex", "shell: /bin/sh"},
		"uid 0":                {"uid: 1000", "uid: 0"},
		"uid of nobody":        {"uid: 1000", "uid: 65534"},
		"no uid":               {"uid: 1000", "uid: 4294967295"},
		"identity":             {"macAddress: 02:11:22:33:44:55", "macAddress: evil"},
		"time zone":            {"America/Los_Angeles", "../../etc/passwd$(evil)"},
		"disk size":            {"disk: 24GiB", "disk: lots"},
		"no usable image":      {"digest: sha512:7ae", "digest: sha512:zz"},
		"not YAML":             {"cpus: 8", "cpus: [8"},
	} {
		t.Run(name, func(t *testing.T) {
			config := strings.Replace(packagedConfig, edit[0], edit[1], 1)
			if config == packagedConfig {
				t.Fatalf("%q is not in the config", edit[0])
			}
			dir := unpackedInstance(t, config)
			if _, err := (&Lima{}).PrepareImported(t.Context(), dir); !errors.Is(err, ErrImportedConfig) {
				t.Fatalf("accepted: %v", err)
			}
			if data, err := os.ReadFile(filepath.Join(dir, filenames.LimaYAML)); err != nil || string(data) != config {
				t.Fatalf("the refused config was changed: %v", err)
			}
		})
	}
	t.Run("another disk format", func(t *testing.T) {
		dir := unpackedInstance(t, packagedConfig)
		disk := make([]byte, 1<<16)
		if vmType == limatype.VZ {
			disk = standaloneQcow2(3)
		}
		if err := os.WriteFile(filepath.Join(dir, filenames.Disk), disk, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := (&Lima{}).PrepareImported(t.Context(), dir); !errors.Is(err, ErrImportedConfig) {
			t.Fatalf("accepted: %v", err)
		}
	})
}

func TestExportedConfigImports(t *testing.T) {
	l := newTestLima(t)
	shares := []Mount{{Location: t.TempDir(), MountPoint: "/mnt/downloads", Writable: true, SSHFS: &SSHFS{SFTPDriver: "builtin"}}}
	if err := l.Create(t.Context(), "exported", "template:debian-13", Settings{DiskGiB: 24, NoContainerd: true, Mounts: &shares}, io.Discard); err != nil {
		t.Fatal(err)
	}
	source, err := l.inspect(t.Context(), "exported")
	if err != nil {
		t.Fatal(err)
	}
	if len(source.Config.Mounts) != 1 {
		t.Fatalf("shares %v", source.Config.Mounts)
	}
	// The disk is made by the first start, from a downloaded image.
	if _, err := l.Export(t.Context(), "exported"); err == nil {
		t.Fatal("exported a VM without a disk")
	}
	disk := standaloneQcow2(3)
	if _, vmType := NativePlatform(); vmType == limatype.VZ {
		disk = make([]byte, 1<<16)
	}
	if err := os.WriteFile(filepath.Join(source.Dir, filenames.Disk), disk, 0o600); err != nil {
		t.Fatal(err)
	}
	exported, err := l.Export(t.Context(), "exported")
	if err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(exported.Disk); err != nil || !bytes.Equal(data, disk) || exported.DiskBytes == 0 || exported.Dir != source.Dir {
		t.Fatalf("exported %+v: %v", exported, err)
	}
	if bytes.Contains(exported.Config, []byte(filepath.ToSlash(shares[0].Location))) {
		t.Fatal("the package names a folder of this computer")
	}
	dir := unpackedInstance(t, string(exported.Config))
	if _, err := l.PrepareImported(t.Context(), dir); err != nil {
		t.Fatal(err)
	}
	got, _ := loadConfig(t, dir)
	want := source.Config
	if len(got.Mounts) != 0 {
		t.Fatalf("shares %v", got.Mounts)
	}
	if !reflect.DeepEqual(got.User, want.User) || !reflect.DeepEqual(got.GuestIdentity, want.GuestIdentity) || !reflect.DeepEqual(got.Provision, want.Provision) ||
		!reflect.DeepEqual(got.TimeZone, want.TimeZone) || *got.Disk != *want.Disk || *got.Arch != *want.Arch {
		t.Fatalf("imported %+v\nwant %+v", got, want)
	}
}

func TestStandaloneDisk(t *testing.T) {
	path := filepath.Join(t.TempDir(), "disk")
	check := func(disk []byte) error {
		t.Helper()
		if err := os.WriteFile(path, disk, 0o600); err != nil {
			t.Fatal(err)
		}
		size, err := standaloneDisk(path)
		if err == nil && size != 1<<20 {
			t.Fatalf("capacity %d", size)
		}
		return err
	}
	for _, version := range []uint32{2, 3} {
		if err := check(standaloneQcow2(version)); err != nil {
			t.Fatalf("version %d: %v", version, err)
		}
	}
	for name, c := range map[string]struct {
		edit func([]byte)
		want error
	}{
		"backing file":       {func(d []byte) { binary.BigEndian.PutUint64(d[8:], 512) }, ErrLinkedDisk},
		"external data file": {func(d []byte) { binary.BigEndian.PutUint64(d[72:], 1<<2) }, ErrLinkedDisk},
		"corrupt":            {func(d []byte) { binary.BigEndian.PutUint64(d[72:], 1<<1) }, ErrImportedConfig},
		"unknown feature":    {func(d []byte) { binary.BigEndian.PutUint64(d[72:], 1<<9) }, ErrImportedConfig},
		"encrypted":          {func(d []byte) { binary.BigEndian.PutUint32(d[32:], 2) }, ErrImportedConfig},
		"another version":    {func(d []byte) { binary.BigEndian.PutUint32(d[4:], 4) }, ErrImportedConfig},
		"another format":     {func(d []byte) { copy(d, "KDMV") }, ErrImportedConfig},
	} {
		disk := standaloneQcow2(3)
		c.edit(disk)
		if err := check(disk); !errors.Is(err, c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Dirty, zstd clusters and extended L2 entries are all QEMU's own.
	disk := standaloneQcow2(3)
	binary.BigEndian.PutUint64(disk[72:], 1<<0|1<<3|1<<4)
	if err := check(disk); err != nil {
		t.Fatal(err)
	}
	for _, short := range [][]byte{nil, []byte("QFI\xfb"), standaloneQcow2(3)[:60]} {
		if err := check(short); !errors.Is(err, ErrImportedConfig) {
			t.Errorf("%d bytes: %v", len(short), err)
		}
	}
	if runtime.GOOS != "windows" {
		if _, err := standaloneDisk(t.TempDir()); err == nil {
			t.Error("a folder was accepted")
		}
	}
}
