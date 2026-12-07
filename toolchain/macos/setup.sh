#!/bin/bash
# 为 macOS 准备 NSOAR_TOOLCHAIN 目录：
#
#   ./toolchain/macos/setup.sh /path/to/llvm-prefix
#   NSOAR_TOOLCHAIN=$PWD/toolchain/macos NSOAR_MACOS_CLANG=... nsoar build ...
#
# <llvm-prefix> 是含 bin/clang 的 LLVM 安装前缀（实测 LLVM 15.0.7 x86_64
# 可用：它同时提供 ASan 运行库、libLTO 与 ld64 兼容的 full LTO）。Apple
# CLT 14 不能解析 opaque-pointer IR，不适用。
set -eu
here=$(cd "$(dirname "$0")" && pwd)
prefix=${1:?用法: $0 <llvm-prefix>}
[ -x "$prefix/bin/clang" ] || { echo "找不到 $prefix/bin/clang" >&2; exit 1; }
mkdir -p "$here/bin"
cat > "$here/bin/clang" <<EOF
#!/bin/bash
NSOAR_MACOS_CLANG="$prefix/bin/clang" exec bash "$here/clang" "\$@"
EOF
chmod +x "$here/bin/clang"
# Apple 的 Xcode toolchain 只提供 `ar`（没有 llvm-ar）；直接 symlink 会断链，
# 导致 nsoar std 的 resolveAr 找不到归档工具。优先用 prefix 自带的 llvm-ar，
# 否则回退系统 ar（LLVM bitcode 静态库用 ar 亦可，macOS CI 实测可行）。
if [ -x "$prefix/bin/llvm-ar" ]; then
  ln -sf "$prefix/bin/llvm-ar" "$here/bin/llvm-ar"
elif command -v llvm-ar >/dev/null 2>&1; then
  ln -sf "$(command -v llvm-ar)" "$here/bin/llvm-ar"
else
  ln -sf /usr/bin/ar "$here/bin/llvm-ar"
fi
echo "已准备 NSOAR_TOOLCHAIN=${here}（clang -> $prefix/bin/clang）"
