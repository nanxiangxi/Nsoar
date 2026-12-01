#!/usr/bin/env bash
# nsoar mod 端到端：tidy 写锁 → 离线 verify → 篡改校验和拒绝 → --locked 拒绝。
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
NSOAR="${NSOAR:-$ROOT/Nsoar/bin/nsoar.exe}"
if [ ! -x "$NSOAR" ]; then
  NSOAR="$ROOT/Nsoar/bin/nsoar"
fi
if [ ! -x "$NSOAR" ]; then
  echo "找不到编译器: $NSOAR" >&2
  exit 1
fi

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
cd "$TMP"
mkdir -p pkg/deps/github.com/acme/lib/1.0.0
printf 'name = "demo"\nversion = "0.1.0"\nnsoar = "0.0.1"\n' > nsoar.mod
printf 'package main\nimport "github.com/acme/lib"\nfn main()\n{\n lib.Hello()\n}\n' > main.nsr
printf 'name = "lib"\nversion = "1.0.0"\n' > pkg/deps/github.com/acme/lib/1.0.0/nsoar.mod
printf 'package lib\nfn Hello() : string\n{\n r> "hi"\n}\n' > pkg/deps/github.com/acme/lib/1.0.0/lib.nsr

"$NSOAR" mod tidy
grep -q 'checksum = "sha256:' nsoar.lock || { echo "lock 缺少校验和" >&2; exit 1; }

# 离线：任何网络访问都被指向不可达代理；verify 只读本地文件，必须成功。
HTTP_PROXY=http://127.0.0.1:1 HTTPS_PROXY=http://127.0.0.1:1 \
  ALL_PROXY=http://127.0.0.1:1 "$NSOAR" mod verify

# 篡改依赖源码后，verify 与 build --locked 都必须拒绝。
printf 'package lib\nfn Hello() : string\n{\n r> "tampered"\n}\n' > pkg/deps/github.com/acme/lib/1.0.0/lib.nsr
if "$NSOAR" mod verify >verify.log 2>&1; then
  echo "篡改后 verify 竟然通过" >&2
  exit 1
fi
grep -q "校验和不符" verify.log || { echo "缺少校验和不符诊断" >&2; cat verify.log >&2; exit 1; }
if "$NSOAR" build --locked >locked.log 2>&1; then
  echo "篡改后 build --locked 竟然通过" >&2
  exit 1
fi
grep -q "校验和不符" locked.log || { echo "build --locked 缺少校验和不符诊断" >&2; cat locked.log >&2; exit 1; }

echo "===== mod 校验和 + 离线 verify: PASS ====="
