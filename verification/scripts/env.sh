#!/usr/bin/env bash
# Lean 4.19 (Linux) from the mirrored tarball, no system install.
export LEAN_HOME="/mnt/e/Nsoar/verification/工具链/lean-4.19.0/lean-4.19.0-linux"
export PATH="$LEAN_HOME/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
export LD_LIBRARY_PATH="$LEAN_HOME/lib${LD_LIBRARY_PATH:+:$LD_LIBRARY_PATH}"
