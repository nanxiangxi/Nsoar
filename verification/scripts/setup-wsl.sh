#!/usr/bin/env bash
# Nsoar 机械化验证工具链（WSL Ubuntu）。
# 只安装 Lean 4/elan（用户目录，无需 sudo），不修改系统包。
set -euo pipefail

export PATH="$HOME/.elan/bin:$PATH"

if ! command -v elan >/dev/null 2>&1; then
  echo "[setup] installing elan..."
  curl -sSfL https://raw.githubusercontent.com/leanprover/elan/master/elan-init.sh -o /tmp/elan-init.sh
  sh /tmp/elan-init.sh -y --default-toolchain stable
else
  echo "[setup] elan already installed: $(elan --version)"
fi

export PATH="$HOME/.elan/bin:$PATH"
elan default stable >/dev/null 2>&1 || true

echo "[setup] lean: $(lean --version)"
echo "[setup] lake: $(lake --version)"
