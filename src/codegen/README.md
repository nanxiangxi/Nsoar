# 代码生成器 (Codegen)

## 职责

将 Core NIR 机械映射为 LLVM IR。

## 文件结构

```
codegen/
├── codegen.go    # Core NIR → LLVM IR 生成（指令发射主体）
├── state.go      # 无栈状态机后端：帧槽读写、resume 函数、ABI 包装
├── debug.go      # DWARF 调试信息（DIFile / DILocalVariable / dbg.declare）
└── platform.go   # 跨平台目标定义（三元组、数据布局、ABI）
```

## 核心设计

### 机械映射

代码生成器的职责是纯翻译，不做任何推导：

```
Core NIR 指令 → LLVM IR 指令
```

所有类型信息、内存管理决策都已在语义分析和 NIR 阶段完成。

### 类型映射

| NIR 类型 | LLVM IR 类型 |
|----------|-------------|
| `i8` | `i8` |
| `i16` | `i16` |
| `i32` | `i32` |
| `i64` | `i64` |
| `f32` | `float` |
| `f64` | `double` |
| `bool` | `i1` |
| `string` | `i8*` |
| `void` | `void` |
| `ptr` | `i8*` |

### 函数名映射

| NIR 函数名 | LLVM IR 函数名 |
|-----------|---------------|
| `main` | `main` |
| `add` | `add` |
| `fmt.Println` | `fmt_Println` |
| `fmt.__print` | `nsoar_print` |
| `__xxx` | `nsoar_xxx` |

### 运行时函数声明

代码生成器在 LLVM IR 模块头声明所有运行时函数：

```llvm
declare i8* @nsoar_string_new(i8*, i64)
declare i8* @nsoar_string_concat(i8*, i8*)
declare i8* @nsoar_string_copy(i8*)
declare i64 @strlen(i8*)
declare i8* @nsoar_array_new(i64, i64)
declare i8* @nsoar_array_get(i8*, i64, i64)
declare void @nsoar_array_set(i8*, i64, i8*, i64)
declare i64 @nsoar_array_len(i8*)
declare i8* @nsoar_map_new()
declare i8* @nsoar_map_get(i8*, i8*)
declare void @nsoar_map_set(i8*, i8*, i8*)
declare i8* @nsoar_struct_new(i64)
declare void @nsoar_drop(i8*)
declare void @nsoar_print(i8*)
```

### vrTypes 追踪

`vrTypes` 记录每个虚拟寄存器的 LLVM 类型，用于**状态机帧槽的类型还原**
（帧槽统一按 `i64` 存，恢复时按此表 `inttoptr` / `bitcast` / `trunc`）。

```go
vrTypes map[int]string  // VR ID → LLVM 类型
```

**初始化方式（重要）**：每个函数开始时从 `nir.BuildVRTypeMap(fn)` 批量填充——
该函数按指令自带的类型字段（`ElemType` / `FieldType` / `RetType` / `Typ`）
静态推导，与发射顺序无关。

个别 emit 函数会在发射时覆盖（内置函数的实际返回类型可能与 NIR 声明不同），
但**兜底基线来自指令本身**。这样状态机变换后新建/克隆的指令也能拿到正确类型，
不会退化成 `i64` 生成非法 IR。

### 状态机后端（`state.go`）

可挂起函数被改写为 `xxx__resume(frame, status)` 形式：

- 帧槽读写：`loadVRState` / `storeVRState`（经 `frameSlots` 偏移 + `vrTypes` 还原）；
- 挂起 = 保存 `pc` 并返回 `1`；恢复 = 按 `pc` 跳回续块；
- 普通 ABI 包装函数负责分配帧、驱动 resume 直到 DONE。

### 基本块标签

基本块使用 `bb%d` 格式作为标签：

```llvm
bb0:
  ; entry block
  br label %bb1

bb1:
  ; loop condition
  br i1 %cond, label %bb2, label %bb3

bb2:
  ; loop body
  br label %bb1

bb3:
  ; exit
  ret i32 0
```

## 公开 API

```go
// Generate 从 NIR 模块生成 LLVM IR 文本
func Generate(module *nir.Module, platform *TargetPlatform) (string, error)

// DetectHostPlatform 检测宿主平台
func DetectHostPlatform() *TargetPlatform
```

## 跨平台支持

支持 **22+ 目标**（Windows / Linux / macOS / Android / iOS / HarmonyOS / BSD / AIX），
每个目标定义三元组、数据布局与 ABI 细节（`platform.go`）。示例：

| 平台 | Target Triple |
|---|---|
| Windows x86_64 | `x86_64-w64-windows-gnu` / `x86_64-pc-windows-msvc` |
| Linux x86_64 | `x86_64-unknown-linux-gnu` / `x86_64-unknown-linux-musl` |
| Linux aarch64 | `aarch64-unknown-linux-gnu` / `-musl` |
| macOS arm64 | `aarch64-apple-darwin` |
| Android | `aarch64-linux-android` / `armv7a-linux-androideabi` |
| HarmonyOS | `aarch64-unknown-linux-ohos` |
| iOS | `aarch64-apple-ios` |

**跨语言 ABI 约定**：64 位宽必须用 `long long`（不能用 `long`——ILP32 上
只有 4 字节）；窄整数实参在运行时调用点显式 `sext` 到 i64。

**跨架构构建禁用 ThinLTO**（后端跑在宿主上）；按目标选择 clang 单元与
musl sysroot（D316/D317）。

## 依赖

```
codegen → nir (Module, Function, Instruction, Value)
codegen → runtime (runtime.c 提供运行时函数实现)
```
