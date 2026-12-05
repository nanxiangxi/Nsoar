#!/usr/bin/env bash
# 在 x86_64 Linux 上组装 aarch64 的 glibc 测试根文件系统（供 qemu-user 使用）。
#
#   bash examples/test/arm64_rootfs.sh /tmp/armroot [--asan]
#
# 下载的是 Ubuntu ports 的 arm64 包（libc、libgcc、openssl、内核头）；
# --asan 额外下载 libclang-rt-<major>-dev，并输出可用于
# `-resource-dir=<dir>` 的路径（最后一行）。
#
# 需要：curl、dpkg-deb、apt-get（无 root，使用临时 lists 目录）。
set -euo pipefail

ROOT=${1:?用法: $0 <rootfs-dir> [--asan]}
WANT_ASAN=0
[ "${2:-}" = "--asan" ] && WANT_ASAN=1

SUITE=${NSOAR_ARM64_SUITE:-noble}
MIRROR=${NSOAR_ARM64_MIRROR:-http://ports.ubuntu.com/ubuntu-ports}
APT=$(mktemp -d)
trap 'rm -rf "$APT"' EXIT
mkdir -p "$APT/lists/partial" "$APT/archives" "$APT/etc"
cat > "$APT/etc/sources.list" <<EOF
deb [arch=arm64] $MIRROR $SUITE main universe
deb [arch=arm64] $MIRROR $SUITE-updates main universe
EOF
AOPT=(-o "Dir::Etc::sourcelist=$APT/etc/sources.list" -o "Dir::Etc::sourceparts=-"
      -o "Dir::State::lists=$APT/lists" -o "Dir::Cache=$APT/archives"
      -o "APT::Architecture=arm64" -o "APT::Architectures::=arm64"
      -o "Acquire::Languages=none")

echo "== apt update (arm64 $SUITE)"
apt-get "${AOPT[@]}" update >/dev/null

PKGS="libc6 libc6-dev libgcc-s1 libgcc-13-dev libssl3t64 openssl zlib1g linux-libc-dev"
if [ "$WANT_ASAN" -eq 1 ]; then
    MAJOR=$(clang --version 2>/dev/null | head -1 | sed -n 's/.*version \([0-9][0-9]*\).*/\1/p')
    [ -z "$MAJOR" ] && MAJOR=18
    PKGS="$PKGS libclang-rt-$MAJOR-dev"
fi
echo "== download: $PKGS"
(cd "$APT/archives" && apt-get "${AOPT[@]}" download $PKGS >/dev/null)

rm -rf "$ROOT"
mkdir -p "$ROOT"
for f in "$APT"/archives/*.deb; do dpkg-deb -x "$f" "$ROOT"; done

# 多架构目录链接：libc 的 linker script 引用 /lib/aarch64-linux-gnu/*。
mkdir -p "$ROOT/lib/aarch64-linux-gnu"
for f in "$ROOT/usr/lib/aarch64-linux-gnu"/*; do
    b=$(basename "$f")
    [ -e "$ROOT/lib/aarch64-linux-gnu/$b" ] || ln -s "../../usr/lib/aarch64-linux-gnu/$b" "$ROOT/lib/aarch64-linux-gnu/$b"
done
ln -sf ../usr/lib/ld-linux-aarch64.so.1 "$ROOT/lib/ld-linux-aarch64.so.1"

if [ "$WANT_ASAN" -eq 1 ]; then
    RT=$(find "$ROOT/usr/lib/llvm-$MAJOR/lib/clang" -maxdepth 1 -mindepth 1 -type d | head -1)
    HOSTRT=$(clang -print-resource-dir 2>/dev/null || true)
    if [ -n "$RT" ] && [ -d "$HOSTRT/include" ]; then
        mkdir -p "$RT/include"
        cp -r "$HOSTRT/include/." "$RT/include/"
    fi
    if [ -z "$RT" ] || [ ! -d "$RT/include" ]; then
        echo "警告: 未找到 clang 资源目录（需 libclang-$MAJOR-dev 的头文件）" >&2
    else
        echo "RESOURCE_DIR=$RT"
    fi
fi
echo "rootfs ready: $ROOT"
