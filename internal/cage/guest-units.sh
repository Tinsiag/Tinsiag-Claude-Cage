# systemd reads every unit again on a reload, which takes seconds while the
# environment's services start. Files are therefore replaced only when their
# text differs: systemd read the current ones when the environment booted. A
# marker in /run records a replacement until it took effect, so an interrupted
# update is completed by the next one, and a reboot needs no marker.
# Usage: cage_replace_text TARGET MARKER < text
cage_replace_text() {
  sudo sh -c '
    set -eu
    replacement=$(mktemp "${1%/*}/.replacement.XXXXXX")
    trap "rm -f \"\$replacement\"" EXIT
    cat > "$replacement"
    if [ -f "$1" ] && [ ! -L "$1" ] && [ "$(cat "$1")" = "$(cat "$replacement")" ]; then exit 0; fi
    : > "$2"
    chmod 0644 "$replacement"
    mv -f "$replacement" "$1"
  ' sh "$1" "$2"
}
cage_unit() {
  cage_replace_text "/etc/systemd/system/$1" /run/workbench-units-changed
}
cage_reload_units() {
  if [ -e /run/workbench-units-changed ]; then
    sudo systemctl daemon-reload
    sudo rm -f /run/workbench-units-changed
  fi
}
cage_enable_unit() {
  systemctl is-enabled --quiet "$1" 2>/dev/null || sudo systemctl enable "$1" >/dev/null
}
