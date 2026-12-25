# Positional arguments are quoted by macCommand, including custom paths.
set -eu
umask 077
export PATH=/usr/bin:/bin:/usr/sbin:/sbin
action=$1
bin=$2
config=${3:-${CLAUDE_CAGE_CONFIG:-}}
shift 3
[ "$(uname -s)" = Darwin ] && [ "$(id -u)" != 0 ] || exit 61
os=$(sw_vers -productVersion)
[ "${os%%.*}" -ge 14 ] && [ "$(sysctl -n kern.hv_support)" = 1 ] || exit 61
if [ "$(sysctl -n hw.optional.arm64 2>/dev/null || true)" = 1 ]; then
    arch=arm64
elif [ "$(uname -m)" = x86_64 ]; then
    arch=amd64
else
    exit 61
fi
if [ -n "$config" ]; then
    [ -f "$config" ] && [ -r "$config" ] || exit 62
    export CLAUDE_CAGE_CONFIG="$config"
fi
if [ "$bin" = cage ]; then
    resolve_default
else
    location=custom
fi

if [ "$location" = missing ]; then
    [ -z "$config" ] && [ -d "$HOME" ] && [ -x "$HOME" ] && [ -x /Applications ] || exit 62
    parent=$HOME
    if [ -e "$apps" ] || [ -L "$apps" ]; then
        [ -d "$apps" ] && [ ! -L "$apps" ] || exit 62
        parent=$apps
    fi
    [ -x "$parent" ] && [ -w "$parent" ] || exit 62
    free=$(df -Pk "$parent" | awk 'END {print $4}')
    [ "$free" -ge 2097152 ] || exit 63
    version=-
else
    [ -f "$bin" ] && [ -x "$bin" ] || exit 62
    version=$("$bin" version) || exit 62
fi

case "$action" in
    probe) printf '%s %s %s\n' "$location" "$arch" "$version" ;;
    start)
        [ "$location" = "$1" ] && [ "$arch" = "$2" ] && [ "$version" = "$3" ] || exit 64
        "$bin" agent service.start >/dev/null || exit 66
        "$bin" server-entry --json || exit 66
        ;;
    install)
        [ "$location" = missing ] && [ "$arch" = "$1" ] || exit 64
        mkdir -p "$apps" || exit 62
        [ ! -L "$apps/.cage-install.lock" ] || exit 64
        exec lockf -t 0 "$apps/.cage-install.lock" /bin/sh -c "$5" mac-install "$apps" "$1" "$2" "$3" "$4"
        ;;
    *) exit 62 ;;
esac
