# 发布打包

本目录放发布相关的脚本：平台压缩包的打包、以及官网下载页引用的一键安装脚本。

## 内容

| 文件 | 作用 |
|---|---|
| `package.sh` | 构建六个平台的发布 zip：`nsoar-v<version>-<platform>.zip` |
| `install.sh` | macOS / Linux 一键安装脚本（对应下载页的 `curl … \| sh`） |
| `install.ps1` | Windows 一键安装脚本（对应下载页的 PowerShell 命令） |
| `zipdir.ps1` | Windows 下无 `zip` 时的打包辅助（zip 条目统一用 `/` 分隔） |

## 打包

```bash
bash packaging/package.sh 0.0.1 dist/release
```

产物（`dist/release/`）：

```
nsoar-v0.0.1-windows-amd64.zip
nsoar-v0.0.1-windows-arm64.zip
nsoar-v0.0.1-macos-amd64.zip
nsoar-v0.0.1-macos-arm64.zip
nsoar-v0.0.1-linux-amd64.zip
nsoar-v0.0.1-linux-arm64.zip
```

每个 zip 的布局（解压到安装目录即用，例如 `~/.nsoar`）：

```
bin/nsoar(.exe)        编译器（Go 交叉编译）
pkg/std/...            标准库（28 个包）
lib/runtime/...        运行时 C 源码（构建用户程序时随程序编译）
```

默认**不**包含 `llvm/`：发布压缩包只含编译器、标准库与运行时；构建用户程序所需的 LLVM 工具链由用户自备（见官网下载页）。

- 编译器按平台用 Go 交叉编译：`GOOS`/`GOARCH` 与目标平台对应。
- `lib/runtime/` 来自 `src/runtime/`（`runtime.c`、`rt_*.inc`、`plat/`）；编译器会从 `<安装根>/lib/runtime/runtime.c` 找到它。
- 可选随附工具链：设置 `NSOAR_LLVM_DIR=<该平台可用的 LLVM 工具链目录>` 会把该目录打成 zip 内的 `llvm/`（安装后编译器优先使用它）。`NSOAR_SKIP_LLVM=1` 可强制跳过。
- 打包需要 `zip`；Windows 上没有 `zip` 时回退到 `powershell` + `zipdir.ps1`（保证 zip 条目用 `/` 分隔，跨平台可解压）。

## 发布到 GitHub Releases

一次发布要上传：六个 zip + `install.sh` + `install.ps1`。

```bash
gh release create v0.0.1 dist/release/*.zip packaging/install.sh packaging/install.ps1 \
  --title "v0.0.1" --notes-file website/content/zh/changelog.md
```

注意：

- 版本 tag 用 `v<version>`（`install.sh` / `install.ps1` 按 `releases/download/v<version>/` 拼 URL）。
- 官网下载页的手动下载链接用 `releases/latest/download/nsoar-v<version>-<platform>.zip`；
  发布新版本时同步更新 `website/content/*/download.md` 里的版本号与文件名。
- `install.sh` / `install.ps1` 通过 GitHub API 取最新 release 的 `tag_name`，再下载对应平台的 zip。
- **仓库必须公开（public）且 release 已发布并上传了资产**，否则上述 `releases/latest/download/...` 链接对匿名用户是 404。
- 发布后用匿名请求验证（不要带凭证）：

```bash
curl -fsSIL https://github.com/nanxiangxi/Nsoar/releases/latest/download/install.sh | head -n 1
curl -fsSIL https://github.com/nanxiangxi/Nsoar/releases/latest/download/install.ps1 | head -n 1
curl -fsSIL https://github.com/nanxiangxi/Nsoar/releases/latest/download/nsoar-v0.0.1-linux-amd64.zip | head -n 1
```

  三条都应返回 `HTTP/1.1 200 OK`（或 302 跟随后 200）。

## 官网部署

```bash
bash website/build.sh
```

把 `website/dist/` 发布到静态托管（GitHub Pages）。`website/CNAME`（`www.nsaor.cc`）会随构建复制为 `dist/CNAME`。
