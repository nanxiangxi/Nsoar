#!/usr/bin/env bash
# 用户项目单元测试示例：nsoar test --unit
set -u
ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
NSOAR="${NSOAR:-$ROOT/Nsoar/bin/nsoar.exe}"
if [ ! -x "$NSOAR" ]; then NSOAR="$ROOT/Nsoar/bin/nsoar"; fi
if [ ! -x "$NSOAR" ]; then echo "找不到编译器: $NSOAR" >&2; exit 1; fi
"$NSOAR" test --unit "$ROOT/examples/test/unit_demo"
