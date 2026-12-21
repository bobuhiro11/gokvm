#!/bin/bash
set -euo pipefail

if (( $# < 3 )); then
    printf 'Usage: %s IMAGE OUTPUT COMMAND [ARG ...]\n' "$0" >&2
    exit 2
fi

image=$1
output=$2
shift 2

work=$(mktemp -d)
archive=
trap 'rm -f -- "$archive"; chmod -R u+rwX -- "$work" || :; rm -rf -- "$work"' EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

rootfs=$work/rootfs
mkdir "$rootfs"
crane export --platform=linux/amd64 -- "$image" - |
    tar --extract --file=- --directory="$rootfs" --no-same-owner --same-permissions

# Unlink any existing /init before writing, including a symlink or hard link.
rm -f -- "$rootfs/init"
{
    cat <<'INIT'
#!/bin/sh
export PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
cd /
mkdir -p /dev /proc /sys
mount -t devtmpfs devtmpfs /dev
if [ -c /dev/console ]; then
    exec </dev/console >/dev/console 2>&1
fi
mount -t proc proc /proc
mount -t sysfs sysfs /sys
INIT
    # Use POSIX shell quoting so the image's /bin/sh can read every argument.
    printf 'set --'
    for arg; do
        printf " '%s'" "${arg//\'/\'\\\'\'}"
    done
    printf '\n'
    cat <<'INIT'
( "$@" ) || printf 'Command exited with status %s\n' "$?" >&2
poweroff -f
# Keep PID 1 alive if poweroff returns.
while :; do sleep 3600; done
INIT
} > "$rootfs/init"
chmod 755 "$rootfs/init"

archive=$(mktemp -- "${output}.tmp.XXXXXX")
(
    cd "$rootfs"
    find . -print0 | cpio --null --quiet -o -H newc --owner=0:0 | gzip
) > "$archive"
mv -fT -- "$archive" "$output"
