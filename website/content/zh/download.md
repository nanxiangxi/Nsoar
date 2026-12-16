---
title: 下载与安装
layout: page
---

<p class="dl-lead">v0.0.1 · 2026-12-16 · 编译器 + 标准库 + 运行时</p>

## 一键安装

<div class="install">
<div class="install-tabs">
<button class="itab active" data-os="unix" type="button">macOS / Linux</button>
<button class="itab" data-os="win" type="button">Windows</button>
</div>
<div class="irow" data-os="unix">
<code class="ibody">curl -fsSL https://github.com/nanxiangxi/Nsoar/releases/latest/download/install.sh | sh</code>
<button class="icopy" type="button">复制</button>
</div>
<div class="irow" data-os="win" hidden>
<code class="ibody">powershell -c "irm https://github.com/nanxiangxi/Nsoar/releases/latest/download/install.ps1 | iex"</code>
<button class="icopy" type="button">复制</button>
</div>
</div>

<p class="install-note">脚本会下载对应平台的压缩包，解压到 <code>~/.nsoar</code>，并把 <code>bin</code> 目录加入 PATH（重新打开终端后 <code>nsoar</code> 命令即可直接使用）。随后它会检查 LLVM 工具链：本机已有可用的就什么都不装；没有才尝试自动安装（见下节）。</p>

## 安装后验证

```bash
nsoar version
nsoar doctor
```

`nsoar doctor` 会逐项检查编译器、LLVM 工具链、标准库与缓存。然后按 [快速开始](guide/01_基础/00-quickstart.html) 写第一个程序。

## 前置条件：LLVM 工具链

编译用户程序需要本机的 LLVM 工具链（`clang`、`lld`、`llvm-ar`）。发布压缩包里**不包含** LLVM，含编译器、标准库与预编译运行时（`lib/runtime/<triple>/`）；运行时源码也内嵌在编译器里，作为没有匹配预编译包时的回退。

安装脚本装好编译器后会先运行 `nsoar toolchain verify`：

- **已有可用工具链 → 直接使用，不重复安装**（`NSOAR_TOOLCHAIN`、`CLANG_PATH`、随附目录 `<安装根>/llvm/` 或系统 `PATH` 中任意一处能找到即可）；
- **没有 → 自动安装**：Linux 用系统包管理器（`apt-get` / `dnf` / `yum` / `pacman` / `zypper` / `apk`，需要 root 或免密 sudo）；macOS 用 Xcode 命令行工具（`xcode-select --install`），不行再用 Homebrew 的 `llvm`；Windows 用 `winget` 安装 llvm-mingw（不依赖 Visual Studio）；
- 自动安装失败（例如没有管理员权限）才打印手动安装提示。

手动安装 LLVM 的方式（任选其一）：

| 平台 | 安装方式 |
|---|---|
| macOS | `xcode-select --install`（提供 clang）；或 `brew install llvm` |
| Debian / Ubuntu | `sudo apt install clang lld llvm` |
| Fedora / RHEL | `sudo dnf install clang lld llvm` |
| Windows | 安装 [LLVM 发行版](https://github.com/llvm/llvm-project/releases)（clang / lld / llvm-ar）以及 VS 生成工具；或使用 llvm-mingw，并把它的根目录设为 `NSOAR_TOOLCHAIN` |

也可以把一份 LLVM 工具链复制为随附布局，之后自动优先使用：

```bash
nsoar toolchain bundle --from <LLVM 根目录>   # 复制到 <安装根>/llvm/
```

工具链查找顺序：`NSOAR_TOOLCHAIN` → 随附目录（`<安装根>/llvm/`）→ `CLANG_PATH` → 系统 `PATH`。用 `nsoar toolchain info` 可以查看当前命中的来源与版本。

## 手动下载

| 平台 | 架构 | 下载 |
|---|---|---|
| Windows | x64 | [nsoar-v0.0.1-windows-amd64.zip](https://github.com/nanxiangxi/Nsoar/releases/latest/download/nsoar-v0.0.1-windows-amd64.zip) |
| Windows | ARM64 | [nsoar-v0.0.1-windows-arm64.zip](https://github.com/nanxiangxi/Nsoar/releases/latest/download/nsoar-v0.0.1-windows-arm64.zip) |
| macOS | Apple Silicon | [nsoar-v0.0.1-macos-arm64.zip](https://github.com/nanxiangxi/Nsoar/releases/latest/download/nsoar-v0.0.1-macos-arm64.zip) |
| macOS | Intel | [nsoar-v0.0.1-macos-amd64.zip](https://github.com/nanxiangxi/Nsoar/releases/latest/download/nsoar-v0.0.1-macos-amd64.zip) |
| Linux | x64 | [nsoar-v0.0.1-linux-amd64.zip](https://github.com/nanxiangxi/Nsoar/releases/latest/download/nsoar-v0.0.1-linux-amd64.zip) |
| Linux | ARM64 | [nsoar-v0.0.1-linux-arm64.zip](https://github.com/nanxiangxi/Nsoar/releases/latest/download/nsoar-v0.0.1-linux-arm64.zip) |

每个压缩包的布局：编译器（`bin/`）、标准库源码（`pkg/std/`）、预编译运行时（`lib/runtime/<triple>/`，含 `runtime.o` / `plat.a` / `nsr-runtime.o` / `manifest.txt`）。构建用户程序时直接链接这份预编译运行时，首次构建也是秒级；交叉编译、调试、ASan 或 clang 主版本不匹配时回退到内嵌源码按需编译。解压后把 `bin/` 加入 PATH 即可；LLVM 工具链需另行提供（见上一节）。

## 平台支持

| 平台 | 架构 | 状态 |
|---|---|---|
| Windows | x64 · ARM64 | 已支持 |
| macOS | Apple Silicon · Intel | 已支持 |
| Linux | x64 · ARM64（glibc / musl） | 已支持 |
| Android | ARM64 · ARM · x86_64 | 即将推出 |
| iOS | ARM64 | 即将推出 |
| HarmonyOS | ARM64 | 即将推出 |
| 其他（FreeBSD / NetBSD / OpenBSD / RISC-V / LoongArch 等） | — | 交叉编译已具备，验证中 |

**系统要求**：Windows 10 / 11 · macOS 12+ · Linux glibc 2.31+；外加可用的 LLVM 工具链（`clang`、`lld`、`llvm-ar`）。

## 更新记录

各版本变化见 [更新记录](changelog.html)。
