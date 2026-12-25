package remotehost

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Lee-xeo/Claude-Cage/internal/appupdate"
	"golang.org/x/crypto/ssh"
	"golang.org/x/mod/semver"
)

//go:embed mac_workbench.sh
var macWorkbench string

//go:embed mac_install.sh
var macInstall string

// Use the same search order for a live controller and an offline installation.
// An unreadable or incomplete user bundle must not silently select another app.
const macDefaultExecutable = `
apps="$HOME/Applications"
target="$apps/Cage.app"
[ ! -d "$apps" ] || [ -x "$apps" ] || exit 62
if [ -e "$target" ] || [ -L "$target" ]; then
    location=user
    bin="$target/Contents/Resources/cage"
elif [ -e /Applications/Cage.app ] || [ -L /Applications/Cage.app ]; then
    location=system
    bin=/Applications/Cage.app/Contents/Resources/cage
else
    location=missing
    bin="$target/Contents/Resources/cage"
fi
`

// MacAction is a confirmation of a single probe result, not permission to
// install if a previously installed app vanishes between two connections.
type MacAction struct {
	Install      bool   `json:"install"`
	Arch         string `json:"arch"`
	Version      string `json:"version"`
	Target       string `json:"target"`
	Bytes        int64  `json:"bytes,omitempty"`
	Confirmation string `json:"confirmation"`
}

func (a *MacAction) bind(p HostProfile, digest string) {
	data, _ := json.Marshal([]any{p, a, digest})
	sum := sha256.Sum256(data)
	a.Confirmation = hex.EncodeToString(sum[:])
}

func macCommand(p HostProfile, action string, args ...string) string {
	exe := p.Executable
	if exe == "" {
		exe = "cage"
	}
	script := "resolve_default() {" + macDefaultExecutable + "}\n" + macWorkbench
	if action == "install" {
		args = append(args, macInstall)
	}
	config := p.ConfigPath
	if config != "" {
		config = path.Clean(config)
	}
	words := append([]string{"/bin/sh", "-c", script, "mac-workbench", action, exe, config}, args...)
	for i := range words {
		words[i] = shellQuote(words[i])
	}
	return strings.Join(words, " ")
}

func macFailure(err error) error {
	var exit *ssh.ExitError
	if errors.As(err, &exit) {
		switch exit.ExitStatus() {
		case 61:
			return failure("mac_unsupported", "需要支持虚拟化的 macOS 14 或更高版本，请使用普通账户连接。")
		case 62:
			return failure("mac_path", "请检查远程 Mac 上的 Cage 程序、配置文件路径和访问权限。")
		case 63:
			return failure("mac_space", "远程 Mac 的应用程序目录需要至少 2 GiB 可用空间。")
		case 64, 75: // lockf returns EX_TEMPFAIL on contention.
			return failure("mac_conflict", "安装位置已变化或正在安装，请重新连接。")
		case 65:
			return failure("mac_unverified", "Mac 安装包校验失败，请重新下载官方版本。")
		case 66:
			return failure("mac_start_failed", "Cage 已安装，但后台启动失败。请检查远程 Mac 的配置和程序版本。")
		}
	}
	return failure("mac_setup_failed", "无法准备远程 Mac 工作台，请检查 SSH 连接和安装权限。")
}

func macEntry(ctx context.Context, client *ssh.Client, p HostProfile, confirmation string, phase func(string)) ([]byte, error) {
	phase("cloud_detect")
	out, err := runSSH(client, macCommand(p, "probe"), nil)
	if err != nil {
		return nil, macFailure(err)
	}
	fields := strings.Fields(string(out))
	if len(fields) != 3 || fields[1] != "arm64" && fields[1] != "amd64" {
		return nil, macFailure(nil)
	}
	location := fields[0]
	action := MacAction{Arch: fields[1], Version: fields[2]}
	var installer appupdate.MacInstaller
	switch location {
	case "system":
		action.Target = "/Applications/Cage.app"
	case "user":
		action.Target = "~/Applications/Cage.app"
	case "custom":
		action.Target = p.Executable
	case "missing":
		if (p.Executable != "" && p.Executable != "cage") || p.ConfigPath != "" {
			return nil, macFailure(nil)
		}
		phase("mac_release")
		installer, err = appupdate.LatestMacInstaller(ctx, action.Arch)
		if err != nil {
			return nil, failure("mac_release", "无法获取 Mac 正式版，请检查本机到 GitHub 的连接。")
		}
		action.Install = true
		action.Version = installer.Version
		action.Bytes = installer.Size
		action.Target = "~/Applications/Cage.app"
	default:
		return nil, macFailure(nil)
	}
	if !semver.IsValid("v" + action.Version) {
		return nil, macFailure(nil)
	}
	action.bind(p, installer.SHA256)
	if confirmation != action.Confirmation {
		if action.Install {
			return nil, &Error{Code: "mac_install_required", Message: "这台 Mac 尚未安装 Cage。", Mac: &action}
		}
		return nil, &Error{Code: "mac_start_required", Message: "远程 Mac 上的 Cage 后台尚未就绪。", Mac: &action}
	}
	if action.Install {
		if err = uploadMac(ctx, client, p, installer, action.Arch, phase); err != nil {
			return nil, err
		}
		location = "user"
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	phase("cloud_start")
	out, err = runSSH(client, macCommand(p, "start", location, action.Arch, action.Version), nil)
	if err != nil {
		return nil, macFailure(err)
	}
	phase("server_handshake")
	return out, nil
}

func uploadMac(ctx context.Context, client *ssh.Client, p HostProfile, installer appupdate.MacInstaller, arch string, phase func(string)) error {
	dir, err := os.MkdirTemp("", "mac-install-")
	if err != nil {
		return failure("mac_download", "无法下载或校验 Mac 安装包，请检查本机网络和磁盘空间。")
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "Cage.dmg")
	phase("mac_download_0")
	last := 0
	err = installer.Download(ctx, path, func(n int64) {
		if percent := int(100 * n / installer.Size); percent != last {
			last = percent
			phase("mac_download_" + strconv.Itoa(percent))
		}
	})
	if err != nil {
		return failure("mac_download", "无法下载或校验 Mac 安装包，请检查本机网络和磁盘空间。")
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	if err = ctx.Err(); err != nil {
		return err
	}
	phase("cloud_upload_0")
	input := io.TeeReader(file, &uploadProgress{size: installer.Size, phase: phase})
	cmd := macCommand(p, "install", arch, installer.Version, installer.SHA256, strconv.FormatInt(installer.Size, 10))
	if err = transferMac(ctx, client, cmd, input); err != nil {
		return macFailure(err)
	}
	return nil
}

// Keep stdin open after the image. The installer waits for a final go-ahead
// after system verification, so a cancelled connection cannot publish it.
func transferMac(ctx context.Context, client *ssh.Client, command string, input io.Reader) error {
	session, err := client.NewSession()
	if err != nil {
		return err
	}
	defer session.Close()
	in, err := session.StdinPipe()
	if err != nil {
		return err
	}
	out, err := session.StdoutPipe()
	if err != nil {
		return err
	}
	if err = session.Start(command); err != nil {
		return err
	}
	var reply [6]byte
	if _, err = io.Copy(in, input); err == nil {
		_, err = io.ReadFull(out, reply[:])
	}
	if err == nil {
		if string(reply[:]) != "ready\n" {
			return errors.New("unexpected installer response")
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		_, err = io.WriteString(in, "commit\n")
	}
	in.Close()
	if result := session.Wait(); result != nil {
		return result
	}
	return err
}
