---
title: Download
layout: page
---

<p class="dl-lead">v0.0.1 · 2026-12-15 · standard library included</p>

## Quick install

<div class="install">
<div class="install-tabs">
<button class="itab active" data-os="unix" type="button">macOS / Linux</button>
<button class="itab" data-os="win" type="button">Windows</button>
</div>
<div class="irow" data-os="unix">
<code class="ibody">curl -fsSL https://github.com/nanxiangxi/Nsoar/releases/latest/download/install.sh | sh</code>
<button class="icopy" type="button">Copy</button>
</div>
<div class="irow" data-os="win" hidden>
<code class="ibody">powershell -c "irm https://github.com/nanxiangxi/Nsoar/releases/latest/download/install.ps1 | iex"</code>
<button class="icopy" type="button">Copy</button>
</div>
</div>

<p class="install-note">The script downloads the archive for your platform, extracts it to <code>~/.nsoar</code>, and adds <code>bin</code> to PATH.</p>

## Verify

```bash
nsoar version
```

Then follow the [Quick start](guide/00-quickstart.html).

## Manual download

| Platform | Arch | Download |
|---|---|---|
| Windows | x64 | [nsoar-v0.0.1-windows-amd64.zip](https://github.com/nanxiangxi/Nsoar/releases/latest/download/nsoar-v0.0.1-windows-amd64.zip) |
| Windows | ARM64 | [nsoar-v0.0.1-windows-arm64.zip](https://github.com/nanxiangxi/Nsoar/releases/latest/download/nsoar-v0.0.1-windows-arm64.zip) |
| macOS | Apple Silicon | [nsoar-v0.0.1-macos-arm64.zip](https://github.com/nanxiangxi/Nsoar/releases/latest/download/nsoar-v0.0.1-macos-arm64.zip) |
| macOS | Intel | [nsoar-v0.0.1-macos-amd64.zip](https://github.com/nanxiangxi/Nsoar/releases/latest/download/nsoar-v0.0.1-macos-amd64.zip) |
| Linux | x64 | [nsoar-v0.0.1-linux-amd64.zip](https://github.com/nanxiangxi/Nsoar/releases/latest/download/nsoar-v0.0.1-linux-amd64.zip) |
| Linux | ARM64 | [nsoar-v0.0.1-linux-arm64.zip](https://github.com/nanxiangxi/Nsoar/releases/latest/download/nsoar-v0.0.1-linux-arm64.zip) |

Each archive contains the compiler (`bin/`), the standard library (`pkg/`), the runtime (`lib/runtime/`) and the bundled toolchain (`llvm/`).

## Platform support

| Platform | Arch | Status |
|---|---|---|
| Windows | x64 · ARM64 | Supported |
| macOS | Apple Silicon · Intel | Supported |
| Linux | x64 · ARM64 (glibc / musl) | Supported |
| Android | ARM64 · ARM · x86_64 | Coming soon |
| iOS | ARM64 | Coming soon |
| HarmonyOS | ARM64 | Coming soon |
| Others (FreeBSD / NetBSD / OpenBSD / RISC-V / LoongArch …) | — | Cross-compilation ready, verification in progress |

**Requirements**: Windows 10 / 11 · macOS 12+ · Linux glibc 2.31+.

## Changelog

See [Changelog](changelog.html).
