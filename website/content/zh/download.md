---
title: 下载与安装
layout: page
---

<p class="dl-lead">v0.0.1 · 2026-12-15 · 解压即用，无需编译标准库</p>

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

<p class="install-note">脚本会下载对应平台的压缩包，解压到 <code>~/.nsoar</code>，并把 <code>bin</code> 目录加入 PATH。</p>

## 安装后验证

```bash
nsoar version
```

然后按 [快速开始](guide/01_基础/00-quickstart.html) 写第一个程序。

## 手动下载

| 平台 | 架构 | 下载 |
|---|---|---|
| Windows | x64 | [nsoar-v0.0.1-windows-amd64.zip](https://github.com/nanxiangxi/Nsoar/releases/latest/download/nsoar-v0.0.1-windows-amd64.zip) |
| Windows | ARM64 | [nsoar-v0.0.1-windows-arm64.zip](https://github.com/nanxiangxi/Nsoar/releases/latest/download/nsoar-v0.0.1-windows-arm64.zip) |
| macOS | Apple Silicon | [nsoar-v0.0.1-macos-arm64.zip](https://github.com/nanxiangxi/Nsoar/releases/latest/download/nsoar-v0.0.1-macos-arm64.zip) |
| macOS | Intel | [nsoar-v0.0.1-macos-amd64.zip](https://github.com/nanxiangxi/Nsoar/releases/latest/download/nsoar-v0.0.1-macos-amd64.zip) |
| Linux | x64 | [nsoar-v0.0.1-linux-amd64.zip](https://github.com/nanxiangxi/Nsoar/releases/latest/download/nsoar-v0.0.1-linux-amd64.zip) |
| Linux | ARM64 | [nsoar-v0.0.1-linux-arm64.zip](https://github.com/nanxiangxi/Nsoar/releases/latest/download/nsoar-v0.0.1-linux-arm64.zip) |

每个压缩包含编译器（`bin/`）、标准库（`pkg/`）、运行时（`lib/runtime/`）与随附工具链（`llvm/`）；解压后把 `bin/` 加入 PATH 即可。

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

**系统要求**：Windows 10 / 11 · macOS 12+ · Linux glibc 2.31+。

## 更新记录

各版本变化见 [更新记录](changelog.html)。
