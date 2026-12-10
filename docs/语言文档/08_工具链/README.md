# 工具链

## 1. 命令总览

```text
nsoar new <directory>        创建项目
nsoar build [options] [file|dir]
nsoar run [build options] [file|dir] [-- args...]
nsoar test [options] [directory]
nsoar std                    构建标准库
nsoar mod <subcommand>       模块/依赖/锁管理
nsoar toolchain <info|verify|path|bundle>  查看/校验/打包 LLVM 工具链
nsoar env                    显示路径/工具链/缓存（对标 zig env）
nsoar lsp                    启动语言服务器（stdio，LSP 诊断）
nsoar fmt [--check] [--stdout] [path...]  安全格式化 .nsr
nsoar doctor                 自检编译/LLVM/标准库/缓存
nsoar version | help
```

## 1.1 nsoar lsp

最小 LSP 3.17 服务器（stdio JSON-RPC，无第三方依赖）：

- `initialize` → 能力：`textDocumentSync: Full`（1）、UTF-16 位置、
  `definitionProvider`、`completionProvider`、`referencesProvider`、`renameProvider`、
  `signatureHelpProvider`、`hoverProvider`、`documentSymbolProvider`
- `textDocument/didOpen` / `didSave` → 词法/语法诊断 + **项目语义诊断**
  （调用 `build.DiagnoseProject`，不进入代码生成）
- 诊断**异步 + 150ms 防抖**：序号过期结果丢弃，不阻塞编辑器
- `textDocument/didChange` → 只跑词法/语法诊断（保持编辑低延迟）
- `textDocument/completion` → 当前文档标识符 + 项目声明 + 关键字；
  `qual.` 后补全导入包成员；**局部变量类型已知时补全结构体字段与 impl 方法**
- `textDocument/definition` → 同文件/项目内声明、导入包成员、结构体字段/方法
- `textDocument/references` → **作用域感知**：局部 `val` 只返回同一绑定，
  全局名排除被局部遮蔽的出现
- `textDocument/rename` → 返回 WorkspaceEdit；局部 `val`/参数/for/match 绑定
  按块作用域遮蔽，顶层/函数/类型名跨项目重命名
- `textDocument/signatureHelp` → 项目/导入包函数的参数标签与活动参数
- `textDocument/hover` → 光标下符号的声明行（优先当前未保存缓冲区；同包内解析，
  裸名不会误落到其它包的同名符号）
- `textDocument/documentSymbol` → 当前文件符号树（含函数、类型、变量）
- `textDocument/didClose` → 清空诊断
- `shutdown` / `exit`

编辑器配置示例（VS Code 自定义客户端）：

```json
{
  "command": "nsoar",
  "args": ["lsp"],
  "filetypes": ["nsoar"]
}
```

局部作用域已覆盖：`val` 声明、函数/闭包参数、`for`/`for-in` 变量、
`match` 载荷绑定与遮蔽。类型信息来源：LSP 打开/保存时调用语义分析器（仅诊断模式），由
`Analyzer.RecordTypes` 导出两类事实：**表达式源码位置 → 真实语义类型**、
**声明 → 解析后的字段/方法/函数签名**；编辑器据此补全字段/方法与签名帮助。
LSP 的类型索引以语义声明事实为准，AST 扫描仅用于声明位置与事实未覆盖
（如语法错误）时的回退；token 级推断（`val p Point`、`Point{...}` 等）
用于首帧。语义事实也用于初始化表达式（跨包返回、字段链）的类型推断。
语义事实覆盖泛型实例（`Box<i64>` 的字段/方法签名）与接口约束
（`T: Display` 解析到 `Display` 方法）；接口无运行时动态派发是语言设计取舍，
不是 LSP 类型推断缺口。
简写 `match` 分支的绑定作用域到本行结尾；跨行表达式回退到块级近似。
新增标准库 API（`tls.ConnectInsecure` / `tls.ListenPFX`、`http.DoInsecure` /
`ReadRequestTLS` / `WriteResponseTLS`、`os.StartProcessArgv` / `FileMode` /
`os.Argv`、`time.UnixMs`、`log` / `rand` / `flag` 包）
由 `go test ./cmd/lsp`（`TestStdNewAPIsVisibleToCompletion`）断言出现在
`qual.` 补全候选中。关键字补全使用 `impt`（旧 `import` 不再出现），由
`TestCompletionUsesImptKeyword` 固化。大项目延迟实测：200 文件/2 万符号索引约 23ms，
100 文件/5000 函数完整语义事实约 40ms；事实按项目缓存，保存后失效重算。

## 1.2 nsoar fmt

安全格式化，只改**行首缩进（4 空格）、行尾空白、CRLF→LF、文件末尾换行**：

```text
nsoar fmt path...           原地写入
nsoar fmt --check path...   只检查（有改动退出码 1）
nsoar fmt --stdout path...  输出到 stdout
```

- 不重排 token、不增删空行、不改字符串/块注释内容
- 多行字符串与块注释的续行原样保留
- 目录递归 `.nsr`，跳过 `.git`、`pkg`、`llvm`、`node_modules`
- 回归：`go test ./cmd/fmt` 遍历全仓 ~1900 个 `.nsr` 断言幂等；
  `examples/test/fmt_semantics.sh` 复制代表性用例→格式化→`fmt --check`→`nsoar test`，
  验证「格式化不改语义」。

## 2. nsoar new

```text
nsoar new myapp
```

创建 `myapp/`（必须不存在或为空），写入：

- `nsoar.mod`：`name = "myapp"`、`version = "0.1.0"`、`nsoar = "0.0.1"`
- `main.nsr`：可直接运行的 `Hello` 程序
- `.gitignore`：忽略 `.exe`、`.ll`、`*_runtime.o`、`build-log-*/`

模块名取自目录名，必须全小写且符合命名规范；非空目录拒绝覆盖。

## 3. nsoar build

### 3.1 单文件

```text
nsoar build main.nsr
```

产物与源文件同名：`main.exe`（Windows）/ `main`（类 Unix），
LLVM IR 为 `main.ll`（默认构建成功后删除，`--log llvm` 时保留）。

单文件编译仍会向上查找最近的 `nsoar.mod`，因此可以直接编译项目中的某个
源文件，内部包与依赖解析规则与项目模式一致。

### 3.2 项目

```text
nsoar build                 # 从当前目录向上查找 nsoar.mod
nsoar build path/to/project # 指定项目目录
```

流程：

1. 从起始目录向上发现 `nsoar.mod`，校验清单。
2. 确定入口目录：起始目录（若含 `package main`）→ 项目根 → 递归查找第一个
   含主包文件的目录。
3. 收集入口目录全部 `.nsr`，应用 `[excludes]` 与 `//build:`，合并为一个
   `main` 包；非 `main` 文件报错。
4. 语义分析 → NIR → LLVM → 链接运行时。
5. 成功后将实际使用的标准库/外部包写入 `nsoar.lock`。

输出命名：入口目录有 `main.nsr` 时为 `main.exe`；否则取首个主包文件名；
最后回退模块名。

### 3.3 选项

| 选项 | 说明 |
|---|---|
| `--locked` | 语义分析后严格校验 `nsoar.lock`（版本/来源/校验和），不通过退出码 4，不改写锁 |
| `-o <path>` | 指定输出位置（对齐 `go build -o`）。支持三种写法：`out/app.exe` 精确文件、`out/app` 自动补 `.exe`、`out/` 目录（保留入口名）。父目录不存在时自动创建 |
| `--verbose` / `-v` | 输出编译各阶段的耗时与统计（默认**安静**：成功时不打印任何东西，与 `go build` / `rustc` 一致）。警告与错误始终可见 |
| `--log <stages>` | 把阶段产物（token/ast/nir/llvm）写到 `build-log-<入口名>/`；只在显式指定时才创建该目录 |
| `--target <platform>` | 目标平台（见下表）；省略时默认当前主机平台 |
| `--sysroot <dir>` | 交叉编译 sysroot |
| `--debug` | `-O0 -g`，生成完整 DWARF：绝对路径 DIFile、精确行号、局部变量（D315） |
| `--backend states\|fibers` | 默认 `states`（无栈状态机）；`fibers` 为有栈回退 |
| `--asan` | 地址消毒器构建（等价 `--sanitize=address`）：运行时与链接都用 `-fsanitize=address -g -O1`，用于内存安全回归 |
| `--deny-unsafe` | **已废弃**：用户语法中已不存在 `unsafe`（见 `01_语法/19_unsafe.md` §1），该选项被接受但不再产生任何效果。详见 3.3.1 |
| `--link-lib <name>` | 追加 `-l<name>`，供 `extern fn` 链接外部库；可重复，详见 3.3.2 |
| `--sanitize <name>` | 指定消毒器（`address` / 其他 LLVM sanitizer 名）；`none`/`off` 关闭 |
| `--platforms` | 列出支持的目标平台 |

**支持的目标平台**（`--platforms` 输出版）：

| 平台标识 | 说明 |
|---|---|
| `windows-amd64` | Windows x86-64（MSVC ABI；需 MSVC/Windows SDK 或具备 msvc 系统根的工具链） |
| `windows-arm64` | Windows on ARM64（MSVC ABI） |
| `windows-gnu-amd64` | Windows x86-64（mingw-w64/UCRT ABI；随附工具链默认，零外部依赖） |
| `windows-gnu-arm64` | Windows on ARM64（mingw-w64 ABI） |
| `linux-amd64` | Linux x86-64（系统 glibc） |
| `linux-arm64` | Linux AArch64 |
| `linux-arm` | Linux 32 位 ARM（armv7） |
| `linux-386` / `linux-riscv64` / `linux-loong64` | Linux 其他架构（系统 glibc） |
| `linux-mips` / `linux-mipsle` / `linux-mips64` / `linux-mips64le` | Linux MIPS 各变体 |
| `linux-ppc64` / `linux-ppc64le` / `linux-s390x` | Linux PPC64 / s390x |
| `linux-musl-*` | 同上一组架构，但用随附 musl 系统根**静态链接** |
| `macos-amd64` | macOS x86-64 |
| `macos-arm64` | macOS Apple Silicon |
| `android-arm64` / `android-arm` | Android |
| `ios-arm64` | iOS AArch64 |
| `harmonyos-arm64` | HarmonyOS AArch64 |
| `freebsd-*` / `netbsd-amd64` / `openbsd-amd64` / `dragonfly-amd64` / `solaris-amd64` / `aix-ppc64` | 其他 Unix（通用 POSIX 桩） |

默认 `--target` 为当前主机平台（由编译器根据自身运行平台推断）；在 Windows 上，
若随附工具链带有 mingw-w64 系统根（默认发行版即如此），默认目标自动取
`windows-gnu-amd64`，**无需安装 MSVC/Visual Studio 或 Windows SDK**。

**当前实际可出产物的目标（D317 实测）**：

> 注意：「可出产物」只表示交叉编译/链接成功，**不等于**该平台已跑过全量
> conformance、std、泄漏套件与真实设备验证。当前只有 Windows
> `windows-gnu-amd64` 与 Ubuntu 主机跑过完整门禁；Android/iOS/HarmonyOS/
> macOS 仍属于「可构建、待系统性验证」阶段，详见
> `docs/开发流程/平台支持验证矩阵.md` 与
> `docs/开发流程/标准库可移植性审计.md`。

| 目标 | 状态 | 说明 |
|---|---|---|
| `windows-gnu-amd64` | ✅ 完整可用 | 随附 llvm-mingw + mingw 系统根 + C 平台桩 |
| `linux-musl-amd64` | ✅ 完整可用 | 随附 musl 系统根，完全静态 ELF |
| `linux-musl-arm64` | ✅ 完整可用 | 同上 |
| `linux-musl-arm` | ✅ 完整可用 | 同上（armv7hf） |
| `linux-musl-386` | ✅ 完整可用 | 同上，需 libatomic |
| `linux-musl-riscv64` | ✅ 完整可用 | 官方 LLVM 单元 + musl 系统根 |
| `android-arm64` | ✅ 完整可用 | 需 Android NDK（`NSOAR_NDK`），产出 `.so`/可执行 ELF |
| `android-arm` | ✅ 完整可用 | 同上（armv7a，API 级别取 NDK 内最高） |
| `linux-musl-mips*` / `mips64*` | ⚠️ 明确报错 | 随附 clang 未编 MIPS 后端 |
| `linux-musl-ppc64*` / `s390x` | ⚠️ 明确报错 | 同上（无 PPC/s390x 后端） |
| `linux-musl-loong64` | ⚠️ 无系统根 | musl.cc 未提供 loongarch64 交叉包 |

**需要外部 SDK 的平台（D318）**：macOS / iOS / Android / HarmonyOS 的头文件
与运行库来自各自平台的 SDK，**不随编译器分发**（Apple 受许可限制，NDK 约 1GB）。
编译器负责**自动找到**它们：

| 目标 | 自动查找的环境变量（按优先级） | 也接受 |
|---|---|---|
| `android-*` | `NSOAR_NDK` → `ANDROID_NDK_HOME` → `ANDROID_NDK_ROOT` → `ANDROID_NDK` | `--sysroot` |
| `harmonyos-arm64` | `NSOAR_OHOS_SDK` → `OHOS_NDK_HOME` → `HARMONYOS_SDK_HOME` | `--sysroot` |
| `macos-*` | `NSOAR_MACOS_SDK` → `SDKROOT` | `--sysroot` |
| `ios-arm64` | `NSOAR_IOS_SDK` → `SDKROOT` | `--sysroot` |

环境变量可以指向**三种形态**中的任意一种，编译器会自己理清布局：

```
# 1. NDK 版本目录（最常见）
NSOAR_NDK=C:\Android\Sdk\ndk\27.2.12479018
  → 自动取 .../toolchains/llvm/prebuilt/windows-x86_64/sysroot

# 2. ndk/ 的父目录（多个版本共存时取最高版本）
NSOAR_NDK=C:\Android\Sdk\ndk

# 3. sysroot 本身
NSOAR_NDK=C:\Android\Sdk\ndk\27.2.12479018\toolchains\llvm\prebuilt\windows-x86_64\sysroot
```

没提供 SDK 时在**阶段 5 之前**就报错并给出获取方式，不会编到一半才失败：

```
错误: 目标 android-arm64 需要目标平台 SDK，但未找到：
  需要 Android NDK。装好后设置 NSOAR_NDK 指向 NDK 根目录
  （含 toolchains/llvm/prebuilt/<host>/sysroot），或用 --sysroot 直接指定该 sysroot。
```

**为什么不能随附**：这与 Zig、Rust 的选择一致——Apple SDK 的许可禁止再分发；
Android NDK 体积过大且版本繁多。编译器能做的是"找得到、配得对、报得清"。

#### Android 的 NDK 适配细节（D318 实测 r27c）

NDK 的布局与常规 Linux sysroot 差别很大，`AndroidLinkFlags` 自动处理五处：

| 差异 | 处理方式 |
|---|---|
| 库按 API 级别分目录（`usr/lib/<arch>/21/`、`22/`…） | 扫描并取最高 API 级别，加 `-L` 与 `-B` |
| `crtbegin_dynamic.o` 等启动对象按裸文件名查找 | `-B<api目录>` 让 clang 驱动能找到 |
| compiler-rt 在 NDK 自带的 `lib/clang/<ver>/lib/linux/` | 用 NDK 的 `-resource-dir` 覆盖随附的 |
| `-landroid` / `-llog` 只在 NDK 里 | 链接时追加 |
| 32 位 ARM 的 8 字节原子操作 | `armv7a` 三元组（裸 `arm` 会退化成 armv4t，原子操作无法内联） |

`android-arm` 的目标三元组必须是 `armv7a-linux-androideabi`——写成 `arm-` 会让
clang 按最古老的 armv4t 编译，8 字节原子操作全部退化成 `__sync_*` 函数调用，
而 NDK 用的是 compiler-rt（不提供这些符号），链接期直接失败。

`nsoar build --target linux-amd64` 在非 Linux 主机上同样需要目标系统根
（glibc 的 `libc.so`、`crt1.o`）；报错会提示改用 `linux-musl-amd64`。

### 3.3.0 多工具链单元与平台分层（D317）
Windows 上的 LLVM 发行包**按后端裁剪编译**，不存在一个覆盖全部架构的包：

| 工具链单元 | 位置 | 后端 | 附带运行库 |
|---|---|---|---|
| 随附 llvm-mingw（主单元） | `llvm/bin/` | x86 / ARM | mingw（Windows 目标必需） |
| 官方 LLVM 发行包副本 | `llvm/full/bin/` | x86 / ARM / RISC-V | compiler-rt |
| 用户自备（`NSOAR_CLANG`） | 任意 | 取决于用户的构建 | 取决于用户 |

构建时按**目标三元组**挑选单元：先用 `-c` 空源实测各单元的后端能力（结果按
triple 缓存），再按「系统根归属」选配套的单元与系统根。这与 Zig 的策略一致：
随附常用后端开箱即用，其余后端给出明确指引而不是假装支持。

缺少后端时的报错（不会编译到一半才失败）：

```
错误: 随附工具链不支持目标 linux-musl-mips（clang 23.1.4 未启用该后端）。
请安装带该后端的 LLVM（官方发行包不含 MIPS/PPC/s390x/LoongArch），
然后用 NSOAR_CLANG=<clang 路径> 指向它重试。
```

**平台桩**（`runtime/plat/`）现在**全部是 C**：它们只做必须接触平台 ABI 的
事——睡眠、CPU 计数、线程 id、内核等待队列（futex / WaitOnAddress / condvar）。
调度、通道、select、析构全部在 `runtime/nsr/*.nsr` 里，与平台无关。
没有专用桩的 Unix 平台退回 `posix_common.c`（pthread 条件变量），保证
「能编译、语义正确」；该平台的原生快速路径是后续独立步骤。

**跨架构构建的两个硬约束**（已由编译器自动处理）：

1. **ThinLTO 不能在跨架构时启用**——LTO 后端跑在宿主进程里，只会产出宿主
   架构的代码，表现为链接期一堆莫名缺失的编译器内建函数（`__floatdidf` 等）。
   `hostplat.SupportsLTO` 只对与宿主同架构的目标放行。
2. **musl 的 libgcc/libatomic 需要预处理**——musl.cc 的 GCC 用 zlib 压缩了
   调试段，而随附与官方的 lld 都没编 zlib 支持。安装时用
   `llvm-objcopy --decompress-debug-sections` 解压即可，见安装说明。

`--target` 同时决定 `//build:` 过滤的平台标识（见 [07_包与模块](../07_包与模块/README.md)）。

### 3.3.1 `--deny-unsafe`（已废弃）

用户语法中已不存在 `unsafe` 关键字（见 `01_语法/19_unsafe.md` §1）：
底层能力下沉为编译器内部 IR 原语，由类型系统与 region 依赖树的静态证明
驱动自动生成。因此**所有用户代码天然零 unsafe**，不再需要任何构建开关。

```text
nsoar build --deny-unsafe mylib.nsr   # 接受但无效果
```

- 该选项仍被接受（避免破坏旧构建脚本），但不产生任何行为差异。
- 安全性由始终开启的 `safety verification pass` 保证，对标准库生成的 IR
  同样生效。
- 特权源（运行时内核 / 标准库）内部使用的底层原语不受此选项影响——
  它们由 `isPrivilegedSource()` 授权，与用户可见语法无关。

**如何验证「整份程序零 unsafe」**：不需要门禁——用户代码里写不出 unsafe
（解析期即报错），也写不出 `ptr<T>` / `mem.*`（语义期报错）。

### 3.3.2 外部符号：`--link-lib`

`extern fn`（`01_语法/20_extern.md`）声明的是**外部符号**，默认只能命中
libc（clang 驱动自动链接 C 运行库）。其他库要显式声明：

```text
nsoar build --link-lib m main.nsr      # → clang ... -lm
nsoar build --link-lib m --link-lib z .   # 可重复，按给出顺序追加
```

- 每个 `--link-lib <name>` 追加一个 `-l<name>`，顺序即参数顺序（静态库
  依赖靠顺序解析，与 clang/ld 语义一致）。
- 符号仍然缺失时在链接期报 `undefined reference to 'sym'`——这是链接期
  诊断，不是语义检查。
- 用例侧：用例目录放 `main.link_lib`（空白分隔的库名）即可，见
  `extern/09_link_lib`。

## 4. nsoar test

```text
nsoar test [--keep] [--verbose] [--asan] [directory]
```

默认目录 `examples/test/conformance`。支持两种布局：

- 平铺：`<dir>/<name>.nsr`
- 用例目录：`<dir>/<case>/main.nsr`

伴随文件：

| 文件 | 含义 |
|---|---|
| `<base>.expected` | 期望标准输出（换行归一化后精确比对） |
| `<base>.stdin` | 标准输入 |
| `<base>.expect_error` | 编译必须失败；非空行需出现在诊断中 |
| `<base>.expect_panic` | 编译成功、运行必须非零退出；非空行需出现在输出中 |
| `<base>.args` | 运行参数（空白分隔） |
| `<base>.env` | 运行时环境变量（每行 `NAME=VALUE`） |
| `<base>.backend` | 编译后端列表（逗号/空白分隔） |
| `<base>.deny_unsafe` | 存在即用 `--deny-unsafe` 构建（**已废弃**：用户语法无 `unsafe`，该标志无效果，仅为兼容旧用例保留） |
| `<base>.link_lib` | `extern fn` 需要的库名（空白分隔 → `-l<name>`） |
| `<base>.skip_target` | 该用例在这些目标平台上跳过（每行一个子串，匹配 `--target` 名或宿主 GOOS；跳过如实计数） |

**项目用例**：用例目录含 `nsoar.mod` 时，测试框架调用项目构建
（多文件主包、内部包、锁流程与真实构建一致）。测试自动生成的
`nsoar.lock` 会在用例结束后清理。

**`skip_target` 的边界**：它只用于「断言依赖某个平台后端，而该后端在目标平台
客观上不存在」的用例——例如 `stdlib/76_aes_gcm` 断言 `AesGcmAvailable()==true`，
而 AES-GCM/RSA/ECDSA 的 POSIX 实现是 `dlopen libcrypto`，静态 musl 产物
（Android/HarmonyOS/`linux-musl-*`）根本不能 `dlopen`，此时后端**正确**报告
不可用。跳过会如实计数并在进度行标注 `skip_target=…`，不修改 `.expected`、
不伪装成通过；桌面原生平台仍全量执行这些用例。

运行超时默认 10 秒，`NSOAR_TEST_TIMEOUT`（秒）可调。`--keep` 保留构建产物，
`--verbose` 输出每个用例的编译/运行证据。

### 4.1 内存安全门禁：`--asan`

```text
nsoar test --asan examples/test/conformance
```

用 AddressSanitizer 构建每个用例并运行：运行时与用户程序都带
`-fsanitize=address -g -O1`。悬垂访问、堆/栈越界、双重释放会让进程以
ASan 错误非零退出，从而**把这类静默内存错误变成测试失败**（不依赖输出比对
是否恰好踩中）。

- Windows 下自动把 ASan 动态运行库及其依赖（`libc++`/`libunwind`/
  `libwinpthread`）复制到产物目录，构建产物用完后自动清理。
- 运行期注入 `ASAN_OPTIONS=detect_leaks=0`：Nsoar 有意保留部分泄漏
  （「泄漏优先于悬垂」），LeakSanitizer 会把它们当成失败，掩盖真正关心的
  悬垂/越界/双重释放。用例 `.env` 自己给了 `ASAN_OPTIONS` 时以用例为准。
- 编译期望失败的用例（`.expect_error`）不受影响：语义层报错不会走到运行。

建议把它当作内存相关改动后的第二道回归（快于全量：全套约 3.5 分钟）。

## 1.15 nsoar test --unit

用户项目的单元测试。在任意目录写 `*_test.nsr`：

```nsr
package main

impt "testing"

fn TestAdd() : bool
{
    r> testing.EqInt("1+2", Add(1, 2), 3)
}
```

`nsoar test --unit <目录>` 会：

1. 递归发现所有 `*_test.nsr` 中返回 `bool` 的 `TestXxx()`；
2. 在测试目录生成临时入口（测试结束删除）；
3. 逐目录编译并运行，输出 `=== RUN` / `--- PASS|FAIL` 与汇总；
4. 任一测试失败或编译失败 → 退出码 1。

断言：`testing.True / EqInt / EqStr / NeInt / Contains`，失败会打印期望值与实际值。

注意：测试文件与源码分属不同文件，只能调用**导出**（大写开头）的函数；
小写函数受「主包文件私有」规则限制不可见。

## 5. nsoar std

```text
nsoar std
```

编译 `Nsoar/pkg/std/<pkg>/<version>/` 下的标准库源文件，产物为
`Nsoar/pkg/lib/<pkg>/lib<pkg>.a`（当前构建器通过源码重新编译标准库，
`.a` 不参与最终链接）。

## 6. nsoar mod

所有子命令从当前目录向上发现 `nsoar.mod`，依赖来源只有标准库与本地
`pkg/deps/`，**无网络访问**。

| 子命令 | 行为 |
|---|---|
| `init [name]` | 在当前目录创建 `nsoar.mod`（已存在则拒绝）；`name` 省略时取目录名 |
| `add <path>[@constraint]...` | 添加依赖；先离线校验本地有满足约束的版本，再改清单并更新锁 |
| `remove <path>...` | 移除依赖（同时移除同名替换），更新锁 |
| `update [path...]` | 忽略锁，按约束重新选择本地最高版本，重写锁 |
| `tidy` | 扫描导入：补齐缺失的外部依赖（`latest`）、移除未使用项、重写锁 |
| `verify` | 校验清单、版本约束、排除模式、`[dependencies]` 声明的依赖是否真的可解析（本地存在且版本满足约束）、导入可解析、包名一致、循环依赖、锁与校验和 |
| `list` | 列出依赖、约束、锁定版本、来源与锁状态 |

每个子命令都支持 `--help`，`nsoar mod help` 显示总览。

`verify` 的检查项全部通过时输出「校验通过」；否则列出全部问题并以退出码 5
结束。端到端回归 `examples/test/mod_verify.sh` 覆盖：`tidy` 写锁 → 代理指向
不可达地址时 `verify` 仍通过（离线）→ 篡改依赖源码后 `verify` 与
`build --locked` 都以「校验和不符」拒绝。

## 7. 退出码

| 码 | 含义 |
|---|---|
| 0 | 成功 |
| 1 | 通用错误 / 编译失败 |
| 2 | 用法错误 |
| 3 | 依赖未找到 / 无法解析 |
| 4 | 锁文件校验失败（`--locked` / 写锁失败） |
| 5 | `mod verify` 检查未通过 |
| 6 | 编译器内部错误（ICE：未预期的 panic；打印触发输入说明与堆栈，`NSOAR_ICE_STACK=0` 可精简） |

## 8. 离线依赖模型

```text
myproject/
├── nsoar.mod
├── nsoar.lock
├── main.nsr
├── utils/
│   └── utils.nsr
└── pkg/
    └── deps/
        └── github.com/user/pkg/1.2.0/
            ├── nsoar.mod
            └── pkg.nsr
```

- 项目根 `pkg/deps/` 优先于编译器安装目录的 `pkg/deps/`；
  `NSOAR_PATH` 可指向另一套安装根（`pkg/std`、`pkg/deps`）。
- 标准库根优先取 `pkg/std`，其次兼容 `pkg/stdlib`。
- 依赖目录可以带版本子目录（推荐），也可以扁平存放。
- 外部依赖必须在 `[dependencies]` 声明；`[replacements]` 的目标无需重复声明。

## 9. LLVM 工具链管理（随附、零依赖）

Nsoar 以 LLVM 为后端（clang 把 IR 编译/链接为可执行文件，`llvm-ar` 归档标准库）。
若依赖用户自行安装的 LLVM，版本漂移、路径混乱、甚至根本没装，都会让构建结果不可复现。
因此采用与 Zig 相同的思路：**随附一套版本确定的 LLVM 工具链**，按固定顺序解析，
并在 Windows 上随附 mingw-w64（UCRT）系统根与 lld —— 安装 Nsoar 后**不需要再装
LLVM、也不需要 Visual Studio / Windows SDK**。

### 9.1 解析顺序（先命中先用）

| 优先级 | 来源 | 说明 |
|---|---|---|
| 1 | `NSOAR_TOOLCHAIN` | 指向工具链根目录（其下有 `bin/clang[.exe]`，或根目录本身含 `clang`） |
| 2 | 随附目录 | 依次查找 `../llvm/`（安装根 `llvm/`）、`llvm/`（`bin/llvm/`，若把工具链放进 bin）、`Nsoar/llvm/`、`Nsoar/bin/llvm/`（源码树）、旧名 `toolchain/` 各变体 |
| 3 | `CLANG_PATH` | 直接指向 clang 可执行文件（向后兼容旧配置） |
| 4 | 系统 `PATH` | 兜底；版本不受控，仅建议本机开发时使用 |

同一 `bin/` 下的 `llvm-ar`、`ld.lld`（存在时）会被自动采用。构建开始时会打印
实际使用的 clang 版本与来源；若回退到系统 PATH 且没有随附工具链，会给出警告。

**版本硬约束**：使用随附目录（来源 `bundled`）且存在 `VERSION` 时，`nsoar build`
会先校验 `clang --version` 与 `VERSION` 一致，不一致直接失败——避免随附工具链被
替换后产生不可复现的构建。`NSOAR_TOOLCHAIN` 指定的工具链不做此硬校验（便于开发）。

### 9.2 随附目录布局（llvm-mingw 形态）

```text
<安装根>/
├── bin/
│   └── nsoar.exe
├── llvm/                           # ← LLVM 工具链的最终位置（整个目录一起分发/搬动）
│   ├── VERSION                     # 一行版本号，如 23.1.4
│   ├── bin/                        # clang.exe、clang-23.exe、ld.lld.exe、llvm-ar.exe、
│   │                               # *.cfg（*-w64-windows-gnu.cfg / mingw32-common.cfg）、
│   │                               # 必需 DLL（libLLVM-*.dll、libclang-cpp.dll、libc++.dll …）
│   ├── include/                    # mingw-w64 头文件（Windows 上的 <stdlib.h> 等）
│   ├── x86_64-w64-mingw32/         # 目标 sysroot：crt2.o、导入库（kernel32/ucrtbase…）、libwinpthread
│   └── lib/clang/23/               # clang 资源目录：include + lib/windows（compiler-rt builtins）
├── lib/
│   └── runtime/                    # 运行时 C 源码（runtime.c + rt_*.inc，构建时随程序编译）
└── pkg/
    ├── std/                        # 标准库源码
    └── deps/                       # 本地依赖
```

源码树内开发时同构：`<repo>/nsoar.exe` 会用 `<repo>/Nsoar/llvm/`、`<repo>/Nsoar/pkg/std/`、
`<repo>/src/runtime/`；`nsoar env` 会打印实际命中的路径。

**为什么默认放安装根 `llvm/` 而不是 `bin/llvm/`**：`bin/` 是放「用户可见可执行入口」的
目录（通常会被加进 PATH），把几百 MB、含 `clang.exe`/`lld.exe`/`llvm-ar.exe` 的整套
工具链塞进去，容易出现命令名混淆与 PATH 污染，也不利于整体替换/升级；这与 Zig
（`zig` 可执行文件 + 同级 `lib/`）的做法一致。两者都支持：若你的打包方式要求
「一切都在 bin 下」，把工具链放到 `bin/llvm/` 同样能被识别（`nsoar env` 会显示实际命中）。

要点：

- clang 依据**自身位置**定位 sysroot（`<root>/x86_64-w64-mingw32`）、头文件
  （`<root>/include`）与资源目录（`<root>/lib/clang/<ver>`）；`bin/*.cfg` 让 clang
  默认用 **lld + compiler-rt**（不索要 `-lgcc`）。**不要显式传 `--sysroot`**：
  一旦显式指定，clang 会退回通用 mingw 驱动并索要 libgcc（随附工具链不含）。
- 这些文件是构建/链接 C 运行时与生成可执行文件所必需的，全部随包分发，
  因此目标机器**无需任何外部 LLVM / MSVC / SDK**。
- 调试构建（`--debug`）在 windows-gnu 下产出 DWARF 调试信息（不再有 PDB）。
- `NSOAR_CFLAGS` 追加给 clang；内存安全检查请直接用 `nsoar build --asan` /
  `nsoar test --asan`（见 4.1，已固定 `-O1 -g` 并自动带好运行库）。

### 9.3 nsoar toolchain 子命令

```text
nsoar toolchain info      # 来源、clang/llvm-ar 路径、根目录、版本、清单版本
nsoar toolchain verify    # 校验可用性；随附 VERSION 不一致时退出码 5
nsoar toolchain path      # 仅打印将被使用的 clang 路径（便于脚本引用）
nsoar toolchain bundle --from <工具链根|发行包.zip> [--to <目录>] [--force] [--archive <zip>]
                          # 复制为随附布局；默认目标：bin/ 旁 exe → <根>/llvm/
                          # --from 可直接给 .zip（自动解压并定位工具链根）
                          # llvm-mingw/musl 布局自动按 9.2 的裁剪规则打包
nsoar env                 # 对标 `zig env`：nsoar_exe/version/target/clang/sysroot/stdlib_dir/global_cache_dir
```

`bundle` 行为：

- **llvm-mingw 源**（根下有 `x86_64-w64-mingw32/`）：复制 `bin`（clang/lld/llvm-ar/cfg/
  必需 DLL，跳过 lldb、python、libomp；**保留 ASan 动态运行库**，约 1.4MB，
  供 `nsoar build --asan` 使用）、目标 sysroot、`include/`、
  `lib/clang/<ver>/{include,lib/windows}`，并写 `VERSION`；用 `--archive` 可直接产出 zip。
- **普通 LLVM 源**：仅复制 `clang`、`llvm-ar` 与同目录 `*.dll`。
- 目标目录默认是安装根的 `llvm/`（可执行文件在 `bin/` 时取 `../llvm`，否则同级
  `llvm/`）；非空需 `--force`；源必须含可运行的 clang，否则报错（避免随附一套
  不可用工具链）。

### 9.4 发布打包

```text
# 从一个 llvm-mingw 发行版生成随附工具链，并直接出 zip
nsoar toolchain bundle --from D:/llvm-mingw --archive dist/nsoar-toolchain-windows-amd64.zip
```

把 `nsoar.exe` 放入 `bin/`，生成的 `llvm/` 放到安装根，再带上 `lib/runtime/` 与
`pkg/std/` 即可分发。验证方式：
在**未安装 LLVM / VS 的干净机器**上解压运行 `nsoar env`（`toolchain_source: bundled`、
`target: x86_64-w64-windows-gnu`）、`nsoar toolchain verify`、再 `nsoar build`。

## 10. 跨平台说明（每平台一套随附工具链）

工具链按操作系统分别随附，布局同构（`bin/` + 平台系统根 + `lib/clang/<ver>`）：

| 主机 | 随附内容 | 默认目标 | 状态 |
|---|---|---|---|
| Windows | llvm-mingw（clang+lld+mingw-w64/UCRT：`x86_64-w64-mingw32/`、`include/`） | `windows-gnu-amd64`（静态不依赖 MSVC/SDK） | 已验证：全量 conformance 1035/1035 |
| Linux | 系统 clang+lld+llvm-ar（或可选随附 LLVM + musl 系统根 `x86_64-linux-musl/`） | 宿主 `linux-amd64`（glibc）；可选 `linux-musl-amd64`（静态） | **已验证**：Ubuntu 24.04（WSL）glibc 与静态 musl 均全量 conformance 1035/1035 |
| macOS | LLVM（clang+lld） | `macos-amd64/arm64` | 仍需系统 Xcode CLT/SDK（SDK 不可再分发，与 Zig 相同限制） |

- Linux 原生：装 `clang lld` 与 `llvm-ar`（Ubuntu 的 `llvm-ar` 可能带版本号，
  可 `ln -s /usr/bin/llvm-ar-18 /usr/local/bin/llvm-ar`），直接 `nsoar build` 走
  `linux-amd64`（glibc），`nsoar std` 与全量测试均可用；`nsoar-linux` 由
  `GOOS=linux GOARCH=amd64 go build` 产出。
- Linux 静态 musl（可选）：若随附 musl 系统根，`nsoar build` 自动用
  `linux-musl-<arch>` 并追加 `--sysroot=<随附>/<triple>`、`--rtlib=compiler-rt`、
  `-static`、`-fuse-ld=lld`，产物不依赖系统 libc。
- **交叉编译已验证（Windows 主机 → `linux-musl-amd64`）**：`nsoar build --target
  linux-musl-amd64 --sysroot <含 x86_64-linux-musl 的目录>` 可产出静态 musl ELF。
- **运行期已在 Linux 闭环**：在 Ubuntu 24.04 上 `nsoar std` 成功、全量 conformance
  **1035/1035**（含 spawn/scope/取消/通道/select 等并发用例）；以 `musl-dev` 系统根
  交叉到 `linux-musl-amd64` 静态链接后同样 **1035/1035**。此前为通过编译与运行修正：
  POSIX 分支补 `<netdb.h>`；仅 Windows 的 Fiber 挂起与 IOCP net 钩子用
  `NSOAR_HAS_FIBERS` / `_WIN32` 隔离；**无栈任务在非 Fiber 平台也做时间片抢占**
  （safepoint 置 suspend_flag 协作让出，否则 CPU 密集循环会饿死同 worker 上排队
  清理的父任务，esc/39）。
- 打包 Linux 版：`nsoar toolchain bundle --from <含 x86_64-linux-musl 的工具链根>`；
  musl 系统根可取自 musl.cc 的 `x86_64-linux-musl-cross`，clang/lld/compiler-rt 取自
  LLVM 官方 Linux 发行包，按 `bin/` + `x86_64-linux-musl/` + `lib/clang/<ver>/` 摆好即可。
- macOS 版：把 LLVM 官方 macOS 包放入 `llvm/`，编译链接沿用系统 SDK（Apple 许可限制）。
- 任何平台都可用 `NSOAR_TOOLCHAIN=<任意工具链根>` 覆盖。

### 10.1 平台汇编桩（`src/runtime/plat/`）

运行时的最后一层——必须接触平台 ABI 的原语——以**汇编桩**承载，
而不是 C。文件按 `GOOS_GOARCH.s` 命名（与 Go 一致），`nsoar build` 在
编译 `runtime.c` 之后自动汇编并归档、按需链接：

| 文件 | 目标 |
|---|---|
| `plat/windows_amd64.s` | Windows x64（`CreateThread` / `WaitOnAddress` 等） |
| `plat/linux_amd64.s` | Linux x86-64（`clone` / `futex` / `nanosleep` 系统调用） |

**为什么不是 C**：这里的原语必须精确控制寄存器、栈对齐与调用约定。
C 编译器会插入栈探针、SEH/异常展开表、隐式 alloca 与对齐填充，使
「这几行汇编到底做了什么」不可完全审计；而汇编桩零依赖、逐指令可读，
且天然按平台分文件，不需要任何 `#ifdef`。

**为什么打归档再链接**：桩里的线程入口无条件 `call nsoar_worker_main`。
若把 `.o` 直接放进链接命令行，链接器会要求该符号必须存在——即使程序
完全不用并发也会链接失败。打成静态归档（`llvm-ar rcs`）后，链接器
**只抽取被真正引用的成员**，于是「不用并发 → 不抽取 → 不需要 worker 入口」。
归档进缓存目录（键 = 目标平台 + 桩内容哈希），多次构建复用。

**ABI 契约**（当前提供的符号）：

| 符号 | 含义 |
|---|---|
| `nsoar_plat_thread_spawn(arg) : i64` | 创建线程，入口固定 `nsoar_worker_main(arg)`；返回平台句柄 |
| `nsoar_plat_thread_join(h)` | 等待线程结束并释放句柄 |
| `nsoar_plat_thread_exit()` | 结束当前线程（不返回） |
| `nsoar_plat_sleep(ms)` | 睡眠 ms 毫秒 |
| `nsoar_plat_wait(addr, expect) : i64` | `*(i64*)addr == expect` 时阻塞（内核等待队列） |
| `nsoar_plat_wait_timeout(addr, expect, ms) : i64` | 同上，带超时（Windows） |
| `nsoar_plat_wake(addr, n)` | 唤醒该地址上最多 n 个等待者（n ≤ 0 = 全部） |
| `nsoar_plat_cpu_count() : i64` | 可用处理器数 |

Windows 侧需要 `synchronization` + `kernel32` 导入库，由 `hostplat.PlatformLinkLibs`
在「确实链接了平台桩」时追加。Linux 侧直接发 syscall，无需额外库。

### 9.5 谁需要放 LLVM？只在「发布打包」时做一次

| 角色 | 需要做什么 |
|---|---|
| 终端用户 | **什么都不用做**。下载的压缩包已含 `llvm/`，解压即用 |
| 发布/打包者（每次发版一次） | 一条命令：`nsoar toolchain bundle --from <llvm-mingw.zip 或解压目录>`，它会生成 `<根>/llvm/`，可加 `--archive` 直接出发布 zip |
| 改编译器的开发者 | **不用放**。没有随附工具链时自动回退到系统 clang（会打印警告）；也可 `NSOAR_TOOLCHAIN=<任意 LLVM>` 指过去 |

也就是说：不是每次构建都要拷 LLVM。`nsoar build` 只是**查找**已存在的 `llvm/`，找到就直接用
（`nsoar env` 显示命中路径）。目录只需在发布流程里生成一次，之后随安装包分发。
`VERSION` 让同一次发布固定同一个 LLVM 版本，避免用户机器上版本漂移。

## 3.5 nsoar run

```text
nsoar run main.nsr
nsoar run                      # 编译并运行当前项目
nsoar run main.nsr -- --flag x # `--` 之后的参数传给程序
```

`run` 等价于：用 `build` 编译到系统临时目录 → 执行产物 → 清理临时目录。
编译失败时原样打印编译器诊断并以非零码退出；程序非零退出时 `nsoar run`
透传程序的退出码，不额外加 `错误:` 前缀。`run` 不接受 `-o/--output`
（产物始终在临时目录）。

## 11. CI 三平台矩阵

GitHub Actions（`.github/workflows/ci.yml`）在 Ubuntu 24.04、Windows 2022 与
macOS 13/14（Intel + Apple Silicon）上并行执行：

| Job | 内容 |
|---|---|
| `go-<os>` | `go build ./...` / `go test ./...` / `go vet ./...` |
| `nsoar-<os>` | 从源码构建编译器 → `nsoar std` → 全量 conformance |
| Linux / macOS 额外 | conformance `--asan` |
| 泄漏套件 | Linux 用 mguard；macOS 用 `time -l` 峰值 RSS 等价断言 |
| `bench-linux` / `bench-windows` | 性能门禁：6 个基准与 Go/Rust 交错对照，比值超限即失败 |
| `nsoar-macos` | 性能门禁 + fmt/mod e2e（待 runner 验证后升级为 A 级平台） |
| 工具链 e2e | `fmt_semantics.sh`（幂等性 + 语义保持）与 `mod_verify.sh`（离线校验和）在各平台执行 |
| 文档代码块 | `doc_snippets.sh`：把 `docs/语言文档/` 下**自包含**的 `nsr` 完整程序抽出来真编译（正例必须通过、标注「编译错误」的反例必须被拒绝） |

CI 使用系统 LLVM（Linux apt / Windows 确保 clang / macOS Xcode CLT），以
`NSOAR_NATIVE=0` 关闭 `-march=native`，保持不同 runner 之间的可复现性。
Windows CI 走默认的 `windows-gnu-amd64`（随附 llvm-mingw），MSVC ABI 目标
尚未进入完整 CI。
