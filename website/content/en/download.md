---
title: Download
layout: page
---

<p class="dl-lead">v0.0.1 · 2026-12-16 · compiler + standard library + runtime</p>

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

<p class="install-note">The script downloads the archive for your platform, extracts it to <code>~/.nsoar</code>, and adds <code>bin</code> to PATH (open a new terminal and the <code>nsoar</code> command works directly). It then checks the LLVM toolchain: an already usable toolchain is used as-is (nothing is installed again); only when none is found does it try an automatic install (see below).</p>

## Verify

```bash
nsoar version
nsoar doctor
```

`nsoar doctor` checks the compiler, LLVM toolchain, standard library and cache. Then follow the [Quick start](guide/00-quickstart.html).

## Prerequisite: LLVM toolchain

Compiling user programs needs a local LLVM toolchain (`clang`, `lld`, `llvm-ar`). The release archives do **not** include LLVM — they contain the compiler, the standard library and a prebuilt runtime (`lib/runtime/<triple>/`); the runtime sources are also embedded in the compiler as a fallback.

After installing the compiler, the script runs `nsoar toolchain verify`:

- **Usable toolchain present → used as-is, nothing is installed again** (found via `NSOAR_TOOLCHAIN`, `CLANG_PATH`, a bundled `<install root>/llvm/` dir, or system `PATH`);
- **None found → automatic install**: Linux uses the system package manager (`apt-get` / `dnf` / `yum` / `pacman` / `zypper` / `apk`, needs root or passwordless sudo); macOS uses Xcode Command Line Tools (`xcode-select --install`), falling back to Homebrew `llvm`; Windows installs llvm-mingw via `winget` (no Visual Studio needed);
- Only if that fails (e.g. no admin rights) are the manual instructions printed.

Manual LLVM installation (any of):

| Platform | How |
|---|---|
| macOS | `xcode-select --install` (provides clang), or `brew install llvm` |
| Debian / Ubuntu | `sudo apt install clang lld llvm` |
| Fedora / RHEL | `sudo dnf install clang lld llvm` |
| Windows | Install the [LLVM release](https://github.com/llvm/llvm-project/releases) (clang / lld / llvm-ar) plus the VS Build Tools; or use llvm-mingw and point `NSOAR_TOOLCHAIN` at its root |

You can also copy an LLVM toolchain into the bundled layout so it is preferred automatically:

```bash
nsoar toolchain bundle --from <LLVM root>   # copies to <install root>/llvm/
```

Toolchain lookup order: `NSOAR_TOOLCHAIN` → bundled dir (`<install root>/llvm/`) → `CLANG_PATH` → system `PATH`. Use `nsoar toolchain info` to see which source and version is in use.

## Manual download

| Platform | Arch | Download |
|---|---|---|
| Windows | x64 | [nsoar-v0.0.1-windows-amd64.zip](https://github.com/nanxiangxi/Nsoar/releases/latest/download/nsoar-v0.0.1-windows-amd64.zip) |
| Windows | ARM64 | [nsoar-v0.0.1-windows-arm64.zip](https://github.com/nanxiangxi/Nsoar/releases/latest/download/nsoar-v0.0.1-windows-arm64.zip) |
| macOS | Apple Silicon | [nsoar-v0.0.1-macos-arm64.zip](https://github.com/nanxiangxi/Nsoar/releases/latest/download/nsoar-v0.0.1-macos-arm64.zip) |
| macOS | Intel | [nsoar-v0.0.1-macos-amd64.zip](https://github.com/nanxiangxi/Nsoar/releases/latest/download/nsoar-v0.0.1-macos-amd64.zip) |
| Linux | x64 | [nsoar-v0.0.1-linux-amd64.zip](https://github.com/nanxiangxi/Nsoar/releases/latest/download/nsoar-v0.0.1-linux-amd64.zip) |
| Linux | ARM64 | [nsoar-v0.0.1-linux-arm64.zip](https://github.com/nanxiangxi/Nsoar/releases/latest/download/nsoar-v0.0.1-linux-arm64.zip) |

Each archive contains the compiler (`bin/`), standard library sources (`pkg/std/`) and a prebuilt runtime (`lib/runtime/<triple>/`: `runtime.o`, `plat.a`, `nsr-runtime.o`, `manifest.txt`). Builds link that prebuilt runtime directly, so even the first build takes seconds; cross builds, debug, ASan or a different clang major version fall back to compiling the embedded sources. Add `bin/` to PATH after extracting; the LLVM toolchain must be provided separately (see above).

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

**Requirements**: Windows 10 / 11 · macOS 12+ · Linux glibc 2.31+, plus a working LLVM toolchain (`clang`, `lld`, `llvm-ar`).

## Changelog

See [Changelog](changelog.html).
