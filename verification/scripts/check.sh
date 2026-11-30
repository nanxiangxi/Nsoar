#!/usr/bin/env bash
# Nsoar 机械化验证门禁（M0）。
# 需要 WSL Ubuntu；Lean 来自 verification/工具链 或 PATH 中的 lean/lake。
set -euo pipefail

HERE=$(cd "$(dirname "$0")" && pwd)
# shellcheck disable=SC1091
source "$HERE/env.sh"
cd "$HERE/.."

echo "[1/4] 禁止 sorry/admit"
if grep -RInE '\b(sorry|admit)\b' NsoarVer NsoarVer.lean; then
  echo "FAIL: 发现 sorry/admit" >&2
  exit 1
fi

echo "[2/4] lake build"
lake build

echo "[3/4] 公理审计"
AXIOMS=$(lake env lean CheckAxioms.lean 2>&1)
echo "$AXIOMS"
if echo "$AXIOMS" | grep -Eq 'sorryAx|Classical\.choice'; then
  echo "FAIL: 出现未列入 TCB 的公理" >&2
  exit 1
fi
if ! echo "$AXIOMS" | grep -q 'propext, Quot.sound'; then
  echo "FAIL: check_sound 的公理集合与预期不符" >&2
  exit 1
fi

echo "[4/4] 负例/正例测试"
lake build NsoarVer.Tests.CoreTests NsoarVer.Tests.CompilerTests NsoarVer.Tests.X64Tests NsoarVer.Tests.FnTests NsoarVer.Tests.ArrayTests NsoarVer.Tests.ArrFnCallTests NsoarVer.Tests.StrTests NsoarVer.Tests.FnLIRTests NsoarVer.Tests.FnX64Tests NsoarVer.Tests.LoopTests NsoarVer.Tests.WhileBackendTests NsoarVer.Tests.OwnershipTests NsoarVer.Tests.OwnershipBackendTests NsoarVer.Tests.OwnershipX64Tests

echo "OK: M0 Lean 门禁通过"
