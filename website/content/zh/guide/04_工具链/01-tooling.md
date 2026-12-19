---
title: 工具链
---

`nsoar` 是一个单一可执行文件，包含编译、运行、测试、格式化、模块管理、语言服务器等全部子命令。

## 1. 命令总览

```text
nsoar build [options] [file|dir]
nsoar run [build options] [file|dir] [-- args...]
nsoar test [--keep] [--verbose] [--asan] [directory]
nsoar std                        编译标准库
nsoar mod <subcommand>           模块 / 依赖 / 锁管理
nsoar toolchain <subcommand>     查看 / 校验 / 打包 LLVM 工具链
nsoar env                        显示编译器路径、目标平台、工具链、缓存与标准库目录
nsoar lsp                        语言服务器（stdio）
nsoar fmt [--check] [--stdout] [path...]   安全格式化 .nsr
nsoar doctor                     检查编译器 / LLVM / 标准库 / 缓存
nsoar version | help
```

## 2. `nsoar build`

### 2.1 单文件

```bash
nsoar build main.nsr
```

- 产物与源文件同名：Windows 为 `main.exe`，类 Unix 为 `main`。
- LLVM IR 写作 `main.ll`，默认构建成功后删除；`--log llvm` 时保留。
- 单文件编译仍会向上查找最近的 `nsoar.mod`：项目内任意源文件都可以单独编译，内部包与依赖解析规则与项目模式一致。

### 2.2 项目模式

```bash
nsoar build                    # 从当前目录向上查找 nsoar.mod
nsoar build path/to/project    # 指定项目目录
```

流程：

1. 从起始目录向上发现 `nsoar.mod` 并校验清单；
2. 确定入口目录（起始目录若含 `package main` → 项目根 → 递归查找第一个含主包文件的目录）；
3. 收集入口目录的全部 `.nsr`（应用 `[excludes]` 与 `//build:` 条件），合并为 `main` 包；非 `main` 文件会报错；
4. 语义分析 → NIR → LLVM → 链接运行时；
5. 成功后把实际使用的标准库 / 外部包写入 `nsoar.lock`。

输出命名：入口目录有 `main.nsr` 时为 `main.exe`；否则取首个主包文件名；最后回退模块名。`-o <path>` 可以指定输出位置（支持三种写法：`out/app.exe` 精确文件、`out/app` 自动补 `.exe`、`out/` 目录保留入口名；父目录自动创建）。

### 2.3 常用选项

| 选项 | 说明 |
|---|---|
| `--locked` | 严格校验 `nsoar.lock`（版本 / 来源 / 校验和）；不通过退出码 4，且不改写锁 |
| `-o <path>` | 指定输出位置 |
| `--verbose` / `-v` | 输出各阶段的耗时与统计（默认安静：成功时不打印内容） |
| `--log <stages>` | 把阶段产物写到 `build-log-<入口名>/`（如 `--log all` / `--log llvm`） |
| `--target <platform>` | 目标平台；省略时为当前主机平台 |
| `--sysroot <dir>` | 交叉编译 sysroot |
| `--debug` | 调试构建：`-O0 -g`，生成 DWARF 调试信息 |
| `--backend states\|fibers` | 调度后端：默认 `states`（无栈状态机），`fibers` 为有栈回退 |
| `--asan` | 地址消毒器构建（等价 `--sanitize=address`） |
| `--sanitize <name>` | 指定消毒器（`address` / 其他 LLVM sanitizer 名）；`none` 关闭 |
| `--link-lib <name>` | 追加 `-l<name>`，供 `extern fn` 链接外部库；可重复（也可在 `nsoar.mod` 的 `[link]` 段声明——见 [C 互操作（FFI）](../02_语法/17-ffi.html)）|
| `--platforms` | 列出支持的目标平台 |
| `--deny-unsafe` | 已废弃（用户语法已无 `unsafe`），接受但无效果 |

### 2.4 目标平台

`nsoar build --platforms` 列出全部目标标识。默认 `--target` 是当前主机平台；在 Windows 上默认目标为 `windows-gnu-amd64`（随附 mingw-w64 系统根，无需 MSVC / Windows SDK）。

| 类别 | 目标 |
|---|---|
| Windows | `windows-gnu-amd64`、`windows-gnu-arm64`、`windows-amd64`、`windows-arm64`（MSVC ABI） |
| Linux（glibc） | `linux-amd64`、`linux-arm64`、`linux-arm`、`linux-386`、`linux-riscv64`、`linux-loong64`、`linux-mips*`、`linux-ppc64*`、`linux-s390x` 等 |
| Linux（musl 静态） | `linux-musl-*`（随附 musl 系统根，静态链接） |
| 移动平台 | `android-arm64`、`android-arm`、`ios-arm64`、`harmonyos-arm64` |
| macOS | `macos-amd64`、`macos-arm64` |
| 其他 Unix | `freebsd-*`、`netbsd-amd64`、`openbsd-amd64`、`dragonfly-amd64`、`solaris-amd64`、`aix-ppc64` |

**开箱即用**：`windows-gnu-amd64`、`linux-musl-{amd64,arm64,arm,386,riscv64}`、`android-{arm64,arm}`（需 NDK）。

**需要外部 SDK 的平台**（头文件与运行库不随编译器分发，编译器会自动查找）：

| 目标 | 环境变量（优先级从高到低） |
|---|---|
| `android-*` | `NSOAR_NDK` → `ANDROID_NDK_HOME` → `ANDROID_NDK_ROOT` → `ANDROID_NDK` |
| `harmonyos-arm64` | `NSOAR_OHOS_SDK` → `OHOS_NDK_HOME` → `HARMONYOS_SDK_HOME` |
| `macos-*` | `NSOAR_MACOS_SDK` → `SDKROOT` |
| `ios-arm64` | `NSOAR_IOS_SDK` → `SDKROOT` |

也可以用 `--sysroot <dir>` 直接指定系统根。找不到 SDK 时会在编译前给出明确报错。

**glibc 目标**（如 `linux-amd64`）在非 Linux 主机上需要目标系统根（`--sysroot`）；跨平台时通常改用静态的 `linux-musl-amd64`（开箱即用）。

`--target` 同时决定 `//build:` 条件过滤的平台标识（见 [包与模块](../02_语法/16-packages.html)）。

## 3. `nsoar run`

```bash
nsoar run main.nsr
nsoar run                          # 编译并运行当前项目
nsoar run main.nsr -- --flag x     # `--` 之后的参数传给程序
```

`run` 等价于：用 `build` 编译到系统临时目录 → 执行产物 → 清理临时目录。编译失败原样打印诊断并以非零码退出；程序非零退出时透传程序退出码。`run` 不接受 `-o`。

## 3.1 增量编译（构建缓存）

`nsoar build` / `nsoar run` 默认带**内容指纹缓存**：源码没改时直接复用上次产物，跳过前端、语义、NIR、LLVM 与链接。

- **指纹** = 本次构建读到的全部源文件内容（入口 + 项目内 `.nsr` + `pkg/deps` + 标准库 `.nsr`）+ `nsoar.mod` / `nsoar.lock` + 编译选项（`--target` / `--asan` / `--debug` / `--backend` 等）+ 编译器自身（版本 + 可执行文件大小与时间戳）。
- 指纹相同且产物仍在 → 命中（命中信息只在 `--verbose` 下打印）。改动任何参与构建的源文件、清单或换编译器，指纹立即失配并走全量编译。
- 缓存目录：Windows `%LOCALAPPDATA%\nsoar\incremental`，其它 `$XDG_CACHE_HOME/nsoar/incremental` 或 `~/.cache/nsoar/incremental`；可用 `NSOAR_CACHE_DIR` 覆盖。目录内每个键一份 `<key>.json`（记录）与 `<key>.exe`（产物副本）。
- 命中时若 `-o` 指定的输出路径与上次不同（`nsoar run` 每次都是新的临时目录），从未命中时的「重新编译」变为直接复制产物，仍是几十毫秒级。
- 关闭：`NSOAR_NO_CACHE=1`；`--log <stages>` 自动绕过缓存（要看到阶段产物就必须全量编译）。`--verbose` 仍走缓存，只是会把命中信息打印出来。
- 缓存只是加速，不参与正确性：读不到缓存、写缓存失败、目录不可写一律回退到全量编译。

## 4. `nsoar test`

```text
nsoar test [--keep] [--verbose] [--asan] [directory]
```

支持两种布局：平铺 `<dir>/<name>.nsr`，或用例目录 `<dir>/<case>/main.nsr`。默认目录 `examples/test/conformance`。

伴随文件（与 `<base>.nsr` 同目录、同名前缀）：

| 文件 | 含义 |
|---|---|
| `<base>.expected` | 期望标准输出（换行归一化后精确比对） |
| `<base>.stdin` | 标准输入 |
| `<base>.expect_error` | 编译必须失败；非空行需出现在诊断中 |
| `<base>.expect_panic` | 编译成功、运行必须非零退出；非空行需出现在输出中 |
| `<base>.args` | 运行参数（空白分隔） |
| `<base>.env` | 运行时环境变量（每行 `NAME=VALUE`） |
| `<base>.backend` | 编译后端列表 |
| `<base>.link_lib` | `extern fn` 需要的库名（`-l<name>`） |
| `<base>.skip_target` | 在该目标平台上跳过（如实计数） |

- 默认单用例超时 10 秒，`NSOAR_TEST_TIMEOUT`（秒）可调。
- `--keep` 保留构建产物，`--verbose` 输出每用例的编译 / 运行证据。
- 用例目录含 `nsoar.mod` 时走项目构建（多文件主包、内部包、锁流程与真实构建一致）。
- 测试自动生成的 `nsoar.lock` 会在用例结束后清理。

### 4.1 `--asan`

用 AddressSanitizer 构建并运行每个用例（`-fsanitize=address -g -O1`）：悬垂访问、堆 / 栈越界、双重释放会让进程以 ASan 错误非零退出，把静默内存错误变成测试失败。

- 运行期注入 `ASAN_OPTIONS=detect_leaks=0`：语言有意保留部分泄漏（「泄漏优先于悬垂」），LeakSanitizer 会误报；
- `.expect_error` 用例不受影响（语义报错不会走到运行）；
- Windows 下会自动复制 ASan 动态运行库及依赖到产物目录。

### 4.2 `--unit`

用户项目的单元测试：

```nsr
package main

impt "testing"

fn TestAdd() : bool
{
    r> testing.EqInt("1+2", Add(1, 2), 3)
}
```

```bash
nsoar test --unit .
```

- 递归发现 `*_test.nsr` 中返回 `bool` 的 `TestXxx()`；
- 逐目录编译并运行，输出 `=== RUN` / `--- PASS|FAIL` 与汇总；任一失败退出码 1；
- 断言：`testing.True / EqInt / EqStr / NeInt / Contains`；
- 测试文件与被测源码分属不同文件：只能调用**导出**（大写开头）的函数。

## 5. `nsoar std`

```bash
nsoar std
```

编译 `Nsoar/pkg/std/<pkg>/<version>/` 下的标准库源文件（当前构建器通过源码重新编译标准库，产物 `.a` 不参与最终链接）。

## 6. `nsoar mod`

所有子命令从当前目录向上发现 `nsoar.mod`；依赖来源只有标准库与本地 `pkg/deps/`，无网络访问。

| 子命令 | 行为 |
|---|---|
| `init [name]` | 在当前目录创建 `nsoar.mod`（已存在则拒绝）；`name` 省略时取目录名 |
| `add <path>[@constraint]...` | 添加依赖；先离线校验本地有满足约束的版本，再改清单并更新锁 |
| `remove <path>...` | 移除依赖（同时移除同名替换），更新锁 |
| `update [path...]` | 忽略锁，按约束重新选择本地最高版本，重写锁 |
| `tidy` | 扫描导入：补齐缺失的外部依赖（`latest`）、移除未使用项、重写锁 |
| `verify` | 校验清单、版本约束、排除模式、声明的依赖是否可解析、导入可解析、包名一致、循环依赖、锁与校验和 |
| `list` | 列出依赖、约束、锁定版本、来源与锁状态 |

- 每个子命令都支持 `--help`；`nsoar mod help` 显示总览。
- `verify` 全部通过时输出「校验通过」；否则列出全部问题并以退出码 5 结束。

## 7. `nsoar fmt`

```text
nsoar fmt path...           原地写入
nsoar fmt --check path...   只检查（有改动退出码 1）
nsoar fmt --stdout path...  输出到 stdout
```

只改四处：行首缩进（4 空格）、行尾空白、CRLF → LF、文件末尾换行。不重排 token、不增删空行、不改字符串 / 块注释内容；目录递归 `.nsr`（跳过 `.git`、`pkg`、`llvm`、`node_modules`）。

## 8. `nsoar lsp`

最小 LSP 3.17 服务器（stdio JSON-RPC）：`initialize`、`didOpen`/`didSave`/`didChange`/`didClose`、`completion`、`definition`、`references`、`rename`、`signatureHelp`、`hover`、`documentSymbol`、`shutdown`/`exit`。

- 打开 / 保存时给出词法、语法与**项目语义诊断**（异步 + 150ms 防抖）；
- 补全包含标识符 / 项目声明 / 关键字、`qual.` 包成员、已知类型字段与 impl 方法；
- `references` / `rename` 按块作用域处理局部绑定与遮蔽；
- 编辑器配置示例：

```json
{
  "command": "nsoar",
  "args": ["lsp"],
  "filetypes": ["nsoar"]
}
```

## 9. 环境与工具链命令

```bash
nsoar env        # 编译器路径、目标平台、工具链、标准库目录、缓存
nsoar doctor     # 检查编译器 / LLVM / 标准库 / 缓存是否可用
nsoar toolchain info     # 工具链来源、clang / llvm-ar 路径、根目录、版本
nsoar toolchain verify   # 校验可用性（随附 VERSION 不一致时退出码 5）
nsoar toolchain path     # 仅打印将被使用的 clang 路径
nsoar toolchain bundle --from <工具链根|zip> [--to <目录>] [--force] [--archive <zip>]
                         # 复制为随附布局（默认目标 <安装根>/llvm/）；--archive 直接出 zip
nsoar runtime bundle --out <dir> [--target <platform>] [--sysroot <dir>]
                         # 生成预编译运行时包（打包用：runtime.o / plat.a / nsr-runtime.o / manifest.txt）
```

发布包在 `<安装根>/lib/runtime/<triple>/` 里带一份**预编译运行时**（Rust 风格 sysroot：`runtime.o` / `plat.a` / `nsr-runtime.o` / `manifest.txt`）。普通构建命中就直接链接（首次构建也是秒级）；交叉编译、`--debug`、`--asan` 或 clang 主版本与 manifest 不符时回退到编译器内嵌的运行时源码按需编译。

LLVM 工具链解析顺序（先命中先用）：

1. `NSOAR_TOOLCHAIN`（指向工具链根目录）；
2. 随附目录（`<安装根>/llvm/`、`bin/llvm/` 等）；
3. `CLANG_PATH`（直接指向 clang）；
4. 系统 `PATH`（兜底，版本不受控）。

使用随附工具链时，若存在 `VERSION` 文件会校验 `clang --version` 与其一致，不一致直接失败（保证可复现）。如果 `<安装根>/llvm/` 下是一套完整的随附工具链（例如用 `nsoar toolchain bundle` 从 llvm-mingw / musl 工具链复制而来），目标机器**不需要**另外安装 LLVM / Visual Studio / Windows SDK。

发布压缩包默认**不含** `llvm/`：此时使用 `NSOAR_TOOLCHAIN` 指定的工具链、`CLANG_PATH`，或系统 `PATH` 中的 clang（Linux 还需要 `lld` 与 `llvm-ar`）。

## 10. 退出码

| 码 | 含义 |
|---|---|
| 0 | 成功 |
| 1 | 通用错误 / 编译失败 |
| 2 | 用法错误 |
| 3 | 依赖未找到 / 无法解析 |
| 4 | 锁文件校验失败（`--locked` / 写锁失败） |
| 5 | `mod verify` / `toolchain verify` 检查未通过 |
| 6 | 编译器内部错误（ICE；打印触发输入说明与堆栈） |

## 11. 项目文件与依赖布局

```text
myproject/
├── nsoar.mod            # 项目定义（name / version / [dependencies] / [replacements] / [excludes]）
├── nsoar.lock           # 实际使用的依赖版本与校验和（自动生成）
├── main.nsr
├── utils/               # 内部包：目录名 = 包名
└── pkg/
    └── deps/
        └── github.com/user/pkg/1.2.0/
            ├── nsoar.mod
            └── pkg.nsr
```

- 项目根 `pkg/deps/` 优先于编译器安装目录的 `pkg/deps/`；`NSOAR_PATH` 可指向另一套安装根；
- 标准库根为 `pkg/std`；
- 依赖目录可带版本子目录（推荐），也可扁平存放；
- 外部依赖必须在 `[dependencies]` 声明；`[replacements]` 的目标无需重复声明。

相关章节：[包与模块](../02_语法/16-packages.html)、[快速开始](../01_基础/00-quickstart.html)。
