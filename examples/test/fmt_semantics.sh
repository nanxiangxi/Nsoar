#!/usr/bin/env bash
# nsoar fmt 端到端回归：幂等性 + 格式化后语义保持。
#
# 把一组有代表性的 conformance 用例复制到临时目录，原地格式化后：
#   1) `nsoar fmt --check` 必须干净（幂等）；
#   2) `nsoar test` 全部通过（输出与期望一致）。
# 不改动仓库中的用例源文件。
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
MGUARD="${NSOAR_MGUARD:-}"

CASES=(
  block_syntax/53_comprehensive_styles
  block_syntax/58_block_inner_control_flow
  string/02_multiline
  enum/01_enum_define_multiline
  generics/01_fn_infer_identity
  map/01_literal_index
  combo/01_generic_i128_container
  robustness/03_unterminated_string
  robustness/10_long_identifier
  naming/40_multifile_main_entry
)

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
mkdir -p "$TMP/cases"
for c in "${CASES[@]}"; do
  src="$ROOT/examples/test/conformance/$c"
  if [ -d "$src" ]; then
    mkdir -p "$TMP/cases/$c"
    cp -R "$src"/. "$TMP/cases/$c"/
  fi
done

run() {
  if [ -n "$MGUARD" ] && [ -x "$MGUARD" ]; then
    "$MGUARD" 2048 300 "$@"
  else
    "$@"
  fi
}

run "$NSOAR" fmt "$TMP/cases"
if ! run "$NSOAR" fmt --check "$TMP/cases" >"$TMP/check.log" 2>&1; then
  echo "fmt --check 失败（非幂等）:" >&2
  cat "$TMP/check.log" >&2
  exit 1
fi
run "$NSOAR" test "$TMP/cases"
echo "===== fmt 幂等性 + 语义保持: PASS ====="
