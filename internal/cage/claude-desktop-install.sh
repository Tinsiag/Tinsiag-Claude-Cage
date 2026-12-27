#!/usr/bin/env bash
set -euo pipefail
mkdir -p "$HOME/.config/workbench"
exec 9>"$HOME/.config/workbench/desktop-install.lock"
flock -n 9 || { echo 'Claude Desktop installation is already running.' >&2; exit 1; }
if systemctl is-active --quiet desktop-session.service || account_desktop_running; then
  echo '请先保存工作并关闭 Claude Desktop，再更新或修复安装。' >&2
  exit 1
fi
case "$(dpkg --print-architecture)" in arm64|amd64) ;; *) echo 'Unsupported desktop architecture.' >&2; exit 1;; esac
# apt_install_with_progress PREFIX PACKAGE...
# Reports APT's own download and install percentages as steps of the workbench
# job, each whole percent once. All other output passes through unchanged.
apt_install_with_progress() {
  local prefix=$1 line step last=
  shift
  cage_desktop_apt install -y --no-install-recommends "$@" -o APT::Status-Fd=1 |
    while IFS= read -r line || [[ -n $line ]]; do
      if [[ $line =~ ^(dl|pm)status:[^\ ]*:([0-9]+)\.[0-9]+: ]]; then
        if [[ ${BASH_REMATCH[1]} == dl ]]; then step=download; else step=install; fi
        step="$prefix$step ${BASH_REMATCH[2]}"
        if [[ $step != "$last" ]]; then printf 'CAGE_STEP %s\n' "$step"; fi
        last=$step
      else
        printf '%s\n' "$line"
      fi
    done
}
printf '正在准备安装依赖…\n'
cage_desktop_apt update
# Satisfy the vendor's kde-cli-tools | ... | libglib2.0-bin dependency before
# resolving Claude, so apt does not pull in a KDE/Qt desktop toolchain.
apt_install_with_progress dependencies- ca-certificates curl gnupg dbus-x11 xauth x11-utils x11-xserver-utils tigervnc-standalone-server tigervnc-tools openbox gnome-keyring gcr bubblewrap socat openssh-client libglib2.0-bin ibus ibus-gtk3 gir1.2-ibus-1.0 gir1.2-gtk-3.0 python3-gi python3-pil python3-xlib xsettingsd at-spi2-core gir1.2-atspi-2.0
temporary=$(mktemp -d)
trap 'rm -rf "$temporary"' EXIT
printf 'CAGE_STEP source 0\n正在验证 Anthropic 安装源…\n'
cage_curl_download "$temporary/key.asc" --proto '=https' --proto-redir '=https' -fSL --connect-timeout 15 https://downloads.claude.ai/claude-desktop/key.asc -o "$temporary/key.asc"
fingerprint=$(gpg --batch --show-keys --with-colons "$temporary/key.asc" | awk -F: '$1 == "fpr" {print $10; exit}')
test "$fingerprint" = 31DDDE24DDFAB679F42D7BD2BAA929FF1A7ECACE || { echo 'Anthropic signing key did not match; installation stopped.' >&2; exit 1; }
sudo install -m 0644 "$temporary/key.asc" /usr/share/keyrings/claude-desktop-archive-keyring.asc
printf '%s\n' 'deb [arch=amd64,arm64 signed-by=/usr/share/keyrings/claude-desktop-archive-keyring.asc] https://downloads.claude.ai/claude-desktop/apt/stable stable main' | sudo tee /etc/apt/sources.list.d/claude-desktop.list >/dev/null
if declare -F cage_refresh_apt_sources >/dev/null; then cage_refresh_apt_sources claude-desktop.list; fi
cage_desktop_apt update
printf '正在下载并安装 Claude Desktop…\n'
# Cowork's nested VM packages are intentionally optional; Chat and Code share
# the official, unmodified desktop binary. Apt verifies repository signatures.
apt_install_with_progress '' claude-desktop
test "$(dpkg-query -W -f='${Status}' claude-desktop)" = 'install ok installed'
printf 'Claude Desktop 已安装。\n'
