# 02 — TCB 账本（索引）

权威账本：`E:\Nsoar\verification\TCB-LEDGER.md`。
本文件只记录与设计相关的要点。

## M0

- Lean 4.19 kernel；标准公理 `propext`、`Quot.sound`。
- 工具链二进制来源（镜像）与 `check.sh` 脚本本身。
- **不**依赖 LLVM、汇编器、OS、运行时、Go 编译器。

## 目标端到端时的 TCB 分层（计划）

1. Lean kernel / 提取器。
2. 目标 ISA 语义（形式化）与硬件；汇编器/链接器/加载器。
3. OS/系统调用/线程/内存映射。
4. libc/分配器（M4 起用验证实现替换）。
5. 运行时 C/平台桩（逐步迁入 CoreNIR 或契约化）。
6. 前端 elaboration（M3 证书或 Lean 前端）。
7. 证书/目标文件解析器（如果采用 sidecar 证书）。
8. 发布构建/签名。

## 审计命令

```bash
wsl.exe -d Ubuntu-24.04 -- bash -c 'bash /mnt/e/Nsoar/verification/scripts/check.sh'
```

`check.sh` 的 `#print axioms` 是定理级审计；任何 `sorryAx`、`native_decide`
或账本外公理都会失败。

## 规则

- 新定理依赖账本外假设 ⇒ CI 失败。
- TCB 缩减必须伴随新证明/证据。
- 不得把“LLVM 非认证模式”宣称为认证产物。
