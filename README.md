# Nsoar

<img src="website/logo.svg" width="96" align="right" alt="Nsoar logo">

Nsoar 是一门静态类型、编译期内存安全的编程语言。语言的抽象层建立在物理内存之上：地址、指针、手动释放这些概念被整体消除，只留下值、数组、Map、结构体、字符串与它们的复制、移动；越界、悬垂、双重释放、泄漏与数据竞争在编译期被拒绝。

- 官网与文档：[www.nsaor.cc](https://www.nsaor.cc)
- 编译器：Go 实现（`src/`），后端为 LLVM
- 许可证：[MIT](LICENSE)

## 特性

- **没有指针，没有 `unsafe`**：抽象层不暴露地址和指针，用户语法中不存在 `unsafe`。语言只给值、数组、Map、结构体、字符串。
- **区域内存模型**：对象属于词法作用域的区域（region），离开作用域整段回收（O(1)）；引用用句柄（handle）而不是地址，没有 GC 停顿，也没有手动 `free`。
- **编译期证明内存安全**：越界（S5）、区域安全（S7）、泄漏闭合（S8）在编译期检查，证不出即拒绝编译；运行时不做检查。
- **显式错误处理**：`!T` 在签名上声明错误组，`!>` 在调用处强制决定错误去向；没有异常，也没有被静默忽略的失败。
- **结构化并发（ESC）**：`scope` / `try_scope` / `spawn` / `Chan<T>` / `select` / `Shared<T>`，挂起效果用 `!` 显式标记，任务不会活过它的作用域。
- **泛型与接口约束**：`<T: Display>` 约束 + 编译期单态化，零运行时开销。
- **跨平台**：Windows / macOS / Linux 已支持，Android / iOS / HarmonyOS 等目标可交叉编译。
- **C 互操作（FFI）**：`extern fn` / `extern type` / `extern struct` / `cstr` / `[]u8` 缓冲 / C 回调 / `out` 出参；**仍然没有 `unsafe`、没有指针**——`extern` 声明即契约，所有权与生命周期（`take` / 泄漏检查）仍由编译期证明。第三方包可自带绑定（`nsoar.mod [link] libs`）。
- **标准库**：28 个包（`fmt` / `strlib` / `os` / `io` / `json` / `net` / `http` / `tls` / `crypto` / `sync` / `regexp` …）。

## 安装

macOS / Linux：

```bash
curl -fsSL https://github.com/nanxiangxi/Nsoar/releases/latest/download/install.sh | sh
```

Windows（PowerShell）：

```powershell
powershell -c "irm https://github.com/nanxiangxi/Nsoar/releases/latest/download/install.ps1 | iex"
```

也可以从 [Releases](https://github.com/nanxiangxi/Nsoar/releases) 手动下载 `nsoar-v<version>-<platform>.zip`。安装脚本会把编译器解压到 `~/.nsoar` 并把 `bin/` 加入 PATH；重新打开终端后，直接执行 `nsoar` 即可。

发布压缩包含编译器（`bin/`）、标准库源码（`pkg/std/`）与预编译运行时（`lib/runtime/<triple>/`，Rust 风格 sysroot）；运行时源码也内嵌在编译器里作为回退。压缩包**不包含** LLVM 工具链。安装脚本安装完成后会先检查：已有可用的 `clang` / `lld` / `llvm-ar` 就直接用（不重复安装）；没有才尝试自动安装（Linux 用系统包管理器，macOS 用 Xcode 命令行工具 / Homebrew，Windows 用 winget 安装 llvm-mingw）；自动安装失败再给出手动安装提示。安装后用 `nsoar doctor` 检查环境。详见[下载与安装](https://www.nsaor.cc/zh/download.html)。

## 第一个程序

`hello.nsr`：

```nsr
package main
impt "fmt"

fn main()
{
    fmt.Println("Hello, Nsoar!")
}
```

```bash
nsoar run hello.nsr
```

```
Hello, Nsoar!
```

## 从源码构建

需要 Go 1.21+ 与 Clang（构建/链接用户程序用）。

```bash
cd src
go build -o ../Nsoar/bin/nsoar .
```

Windows 上产物为 `nsoar.exe`（`go build -o ../Nsoar/bin/nsoar.exe .`）。然后：

```bash
nsoar test examples/test/conformance     # 全量语法符合性用例
go test ./src/...                        # 编译器自身的 Go 单元测试
go run examples/bench/run_bench.go       # Nsoar / Go / Rust 基准
bash website/build.sh                    # 重建官网（输出 website/dist/）
```

## 文档

- 站点文档源码在 `website/content/`（语法、标准库、进阶、工具链等），由 `website/gen/` 的自举生成器构建；
- 基准结果见 `examples/bench/性能报告.md` 与官网「性能基准」页。

## 仓库结构

| 目录 | 内容 |
|---|---|
| `src/` | 编译器源码（Go）：lexer / parser / semantic / NIR / codegen / CLI |
| `Nsoar/pkg/std/` | 标准库（28 个包） |
| `website/` | 官网与文档站（`website/content/` + 自举生成器 `website/gen/`） |
| `examples/` | 测试与基准：`test/conformance`（语法符合性用例）、`bench/`（Nsoar / Go / Rust 基准）、`demo/`、`tools/` |
| `packaging/` | 发布打包：`package.sh`（六平台 zip）、`install.sh` / `install.ps1`（一键安装脚本） |

## 参与贡献

欢迎提交 issue 和 pull request：

- 贡献流程与开发约定见 [CONTRIBUTING.md](CONTRIBUTING.md)
- 社区行为准则见 [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md)
- 报告安全问题见 [SECURITY.md](SECURITY.md)

## 相关仓库

- IntelliJ IDEA 插件：[nanxiangxi/Nsoar-idea-plugin](https://github.com/nanxiangxi/Nsoar-idea-plugin)

## 许可证

Nsoar 使用 [MIT License](LICENSE) 开源。
