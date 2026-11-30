# NIR 中间表示（nir）

## 1. 职责

NIR（Nsoar Intermediate Representation）连接语义分析与代码生成。
它以**指令列表 + 基本块**的形式表达程序，并承载编译器插入的内存管理动作
（drop、arena 水位、状态机帧槽）。

## 2. 文件结构

### 2.1 核心定义

| 文件 | 职责 |
|---|---|
| `instructions.go` | 指令定义（**80 种**，含核心指令、ESC 状态机指令、取消清理指令） |
| `module.go` | `Module` / `Function` / `BasicBlock` 定义与帧槽字段 |
| `values.go` | Value 系统（`VirtualRegister` / `Const*` / `VarRef` / `FunctionRef`） |
| `builder.go` | 指令构建器（`NewVR` 分配虚拟寄存器 ID） |
| `printer.go` | NIR 打印器（调试用） |
| `framelayout.go` | **状态机帧布局**：VR → 帧槽偏移 |
| `frameliveness.go` | **帧槽活跃性**：计算哪些 VR 必须跨块 spill |
| `vrtypes.go` | **VR 类型表**：从指令静态推导每个 VR 的 LLVM 类型 |

### 2.2 处理阶段

| 目录 | 文件 | 职责 |
|---|---|---|
| `gen/` | 21 个文件 | AST → NIR1 机械翻译（按主题拆分，见下） |
| `inject/` | `injector.go`、`liveness.go` | NIR1 → NIR2 内存注入（drop 插入） |
| `opt/` | `optimizer.go`、`optimizer_fold.go`、`bce.go`、`looplen.go`、`tailcall.go` | NIR2 → NIR3 优化（常量折叠、内联、边界检查消除、循环长度缓存、尾调用标记、DCE） |
| `lower/` | `lowerer.go` | NIR3 → Core NIR 降级 |
| `state/` | `transform.go` | Core NIR → **无栈状态机**（默认后端） |

### 2.3 `gen/` 的拆分

翻译器按职责拆分，避免单文件膨胀：

| 文件 | 职责 |
|---|---|
| `translator.go` | 入口、`Translator` 结构、选项 |
| `translator_fn.go` | 函数定义、函数体、语句分派（`translateStmt`） |
| `translator_expr.go` | 表达式翻译 |
| `translator_call.go` | 调用（含方法、通道、闭包间接调用） |
| `translator_control.go` | 控制流（if/for/switch） |
| `translator_match_select.go` | match / select |
| `translator_closure.go` | 闭包对象与捕获 |
| `translator_memory.go` | arena 晋升、drop 发射 |
| `translator_val.go` | `val` 声明与类型注解 |
| `translator_slice.go` | 切片 |
| `translator_builtins.go` | 内建方法与容器操作 |
| `translator_operator.go` | 运算符 |
| `translator_enum.go` | 枚举构造与匹配 |
| `translator_option.go` | 内建 `Option<T>` |
| `translator_generic.go` | 泛型单态化 |
| `translator_globals.go` | 全局变量 |
| `translator_package.go` | 跨包调用 |
| `translator_types.go` | 类型映射 |
| `translator_unsafe.go` | `unsafe` 与裸指针 |
| `fixed_array.go` / `safepoint_analysis.go` | 定长数组、safepoint 判定 |

## 3. 四阶段流水线

```
AST
 │ gen/        机械翻译（1:1 忠实，不做优化）
 ▼
NIR1
 │ inject/     内存注入：按 MemoryMarkers 插入 drop、arena 水位回滚
 ▼
NIR2
 │ opt/        常量折叠、小函数内联、BCE、长度缓存、尾调用、DCE（保留有副作用的指令）
 ▼
NIR3
 │ lower/      降级到 Core NIR
 ▼
Core NIR
 │ state/      无栈状态机变换（可挂起函数 → 续体）
 ▼
LLVM IR 文本
```

## 4. 关键设计

### 4.1 指令携带类型信息

每条定义值的指令都自带类型字段（`ElemType` / `FieldType` / `RetType` / `Typ`），
`vrtypes.go` 据此**静态推导**每个 VR 的 LLVM 类型，与发射顺序无关。

这是状态机帧槽读写的类型依据：帧槽统一按 `i64` 存值，恢复时按该表还原
（指针 `inttoptr`、浮点 `bitcast`、窄整数 `trunc`）。

### 4.2 帧槽（`framelayout.go` / `frameliveness.go`）

可挂起函数被切成多个续体块，跨块存活的值必须落进**帧槽**：

- `ComputeSpillSet(fn)` 计算哪些 VR 需要 spill（跨块存活 / 被恢复块重复定义）；
- `ComputeFrameLayout(fn)` 分配槽偏移（键为 `v:<VR ID>` 与 `n:<变量名>`）；
- 槽大小统一 8 字节（指针/浮点/窄整数都按机器字存）。

### 4.3 有副作用的指令不得被 DCE 删除

优化器保留：`CallInst` / `CallIndirectInst` / `StateCallInst`（任意副作用）、
`ArrPush/Pop/Remove`（改容器）、`AtomicInst`（写内存）、以及所有无定义值的指令
（store、scope 收尾等）。

## 5. 依赖

```
nir → core (Type, SourcePos, NodeID)
nir → parser (AST，仅 gen/ 使用)
```

`nir` 不依赖 `codegen`；类型映射（`mapTypeToLLVM`）在两侧各有一份纯函数副本。

## 6. 修改本包前必读

1. **新增指令必须实现 `Defs()` / `Uses()` / `String()`**，否则优化器与帧槽
   分析会漏掉它。
2. **新增定义值的指令要能被 `vrtypes.go` 推导出类型**，否则状态机帧槽会
   退化成 `i64`，生成非法 IR。
3. **有副作用的指令要在优化器中豁免 DCE**，否则会被静默删除。
4. **帧槽布局依赖键唯一性**：同一函数内不同 VR 不得共用槽偏移。
