# TCB 账本 — Nsoar 机械化验证

本文件列出所有**未被 Lean 证明**、但被当前定理依赖的组件/假设。
没有列入账本的隐式信任视为缺陷。

## M0 当前

| ID | 假设 | 影响 | 证据/状态 | 移除里程碑 |
|---|---|---|---|---|
| TCB-KERNEL | Lean 4.19 kernel 正确检查证明项 | 所有定理 | 官方 release；未使用 `native_decide` | 不可移除（基础） |
| TCB-AXIOM-PROPEXT | `propext` | `check_sound` 等 | Lean 标准公理；`#print axioms` 可审计 | 可选：改用构造性证明 |
| TCB-AXIOM-QUOT | `Quot.sound` | `check_sound` 等 | Lean 标准公理；`#print axioms` 可审计 | 可选 |
| TCB-TOOLCHAIN | 下载的 Lean 4.19 二进制未被篡改 | 整个证明 | 通过镜像下载；版本固定在 `工具链/` | 签名/校验和 |
| TCB-SCRIPT | `check.sh` 的 grep/审计逻辑 | 门禁 | 人工审阅 | 用已验证脚本/CI |

**当前不使用**：`native_decide`、`sorry`、`admit`、自定义 axiom、外部
SMT/求解器。M0 的定理不依赖运行时、LLVM、汇编器、OS。

## 后续里程碑必须补入的假设

| ID | 假设 | 计划 |
|---|---|---|
| TCB-ASM | 目标汇编器/链接器把 Asm AST 正确编码为机器码 | CompCert 同样信任；M0.5 固定工具版本 |
| TCB-ISA | 目标 ISA 语义与 Lean 形式化一致 | M0.5 形式化 x86-64/ARM64 子集；硬件 TCB |
| TCB-OS | 系统调用/线程/内存映射语义 | 运行时契约；M4 |
| TCB-LIBC | malloc/free 等 libc 行为 | M4 用验证分配器替换或契约化 |
| TCB-RUNTIME-C | `runtime.c/rt_*.inc`/平台桩 | M2-M4 逐步迁入 CoreNIR/验证 |
| TCB-FRONTEND | Go 前端 → CoreNIR 的 elaboration | M3 要求 Lean 证书或 Lean 前端 |
| TCB-CERT-PARSE | 证书/目标文件解析器 | 若采用 sidecar 证书；最小化并 fuzz |
| TCB-BUILD | 发布构建未被篡改 | 可复现构建/签名 |

## 规则

1. 任何新定理若依赖账本外假设，CI 必须失败。
2. `#print axioms` 输出是定理级审计：M0 只允许 `propext`、`Quot.sound`。
3. TCB 项的移除必须伴随新定理/证据，而不是降低审计标准。

## B3 说明（不是新增公理）

B2/B3 的 `runFL_sim`、`runFX_sim`、`compileFL_correct`/`compileFL_safe`
等定理的 `#print axioms` 仍仅 `propext, Quot.sound`，未引入新 TCB 假设。
但 B3 的 x86 子集采用**统一栈传参**的简化 ABI：`call` 从操作数栈取参、
`ret` 经操作数栈返回，**没有**形式化真实寄存器调用约定（rdi/rsi/rdx/rcx/
r8/r9/rax）与寄存器分配。该差异属于“未覆盖范围”而非被信任的假设；
在补齐真实 ABI 之前，不得把 B3 定理解释为真实机器调用约定的认证。
