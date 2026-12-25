# Run under an exclusive lock in the SSH user's Applications directory.
set -eu
umask 077
apps=$1
arch=$2
version=$3
digest=$4
bytes=$5
target="$apps/Cage.app"
stage="$apps/.cage-install"
mount="$stage/volume"
archive="$stage/Cage.dmg"
candidate="$stage/Cage.app"

available() {
    [ ! -e "$target" ] && [ ! -L "$target" ] &&
    [ ! -e /Applications/Cage.app ] && [ ! -L /Applications/Cage.app ]
}
cleanup() {
    if [ -d "$mount" ] && [ "$(stat -f %d "$mount")" != "$(stat -f %d "$stage")" ]; then
        hdiutil detach "$mount" >/dev/null || return 1
    fi
    # Never recursively remove a mount point, or anything outside our staging area.
    [ ! -d "$mount" ] || rmdir "$mount" || return 1
    rm -f "$archive"
    rm -rf "$candidate"
    rm -f "$stage/.owner"
    rmdir "$stage"
}

available || exit 64
if [ -e "$stage" ] || [ -L "$stage" ]; then
    # A killed uploader may have left a partially written image. Only reclaim
    # our own transaction after obtaining the same lock.
    [ -d "$stage" ] && [ ! -L "$stage" ] && [ -O "$stage" ] &&
    [ ! -L "$mount" ] && [ ! -L "$stage/.owner" ] &&
    [ "$(cat "$stage/.owner")" = "io.github.lee-xeo.claude-cage.install-v1" ] || exit 64
    cleanup || exit 64
fi
mkdir "$stage" || exit 64
trap cleanup EXIT
trap 'exit 1' HUP INT TERM
printf '%s\n' io.github.lee-xeo.claude-cage.install-v1 > "$stage/.owner"
head -c "$bytes" > "$archive" || exit 63
[ "$(stat -f %z "$archive")" = "$bytes" ] || exit 65
[ "$(shasum -a 256 < "$archive" | awk '{print $1}')" = "$digest" ] || exit 65
codesign --verify --strict "$archive" || exit 65
spctl --assess --type open --context context:primary-signature "$archive" || exit 65
mkdir "$mount"
hdiutil attach -readonly -nobrowse -noautoopen -mountpoint "$mount" "$archive" >/dev/null || exit 65
[ -d "$mount/Cage.app" ] && [ ! -L "$mount/Cage.app" ] || exit 65
ditto "$mount/Cage.app" "$candidate" || exit 63
hdiutil detach "$mount" >/dev/null
codesign --verify --deep --strict -R='anchor apple generic and identifier "io.github.lee-xeo.claude-cage" and certificate 1[field.1.2.840.113635.100.6.2.6] exists and certificate leaf[field.1.2.840.113635.100.6.1.13] exists and certificate leaf[subject.OU] = "WBR2J2NFHN"' "$candidate" || exit 65
spctl --assess --type execute "$candidate" || exit 65
[ "$(/usr/libexec/PlistBuddy -c 'Print :CageVersion' "$candidate/Contents/Info.plist")" = "$version" ] || exit 65
[ -x "$candidate/Contents/Resources/cage" ] && [ -x "$candidate/Contents/MacOS/Cage" ] || exit 65
case "$arch" in
    arm64) expected=arm64 ;;
    amd64) expected=x86_64 ;;
    *) exit 65 ;;
esac
# file is a system utility, unlike lipo it does not require developer tools.
for executable in MacOS/Cage Resources/cage; do
    file -b "$candidate/Contents/$executable" | grep -qw "$expected" || exit 65
done
# Disconnects during verification must leave no installed copy.
printf 'ready\n'
IFS= read -r reply && [ "$reply" = commit ] || exit 64
available || exit 64
mv -n "$candidate" "$apps/" || exit 64
[ ! -e "$candidate" ] || exit 64
