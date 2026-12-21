# 发布打包

本目录放发布相关的脚本：平台压缩包的打包、以及官网下载页引用的一键安装脚本。

## 内容

| 文件 | 作用 |
|---|---|
| `package.sh` | 构建六个平台的发布 zip：`nsoar-v<version>-<platform>.zip` |
| `install.sh` | macOS / Linux 一键安装脚本（对应下载页的 `curl … \| sh`） |
| `install.ps1` | Windows 一键安装脚本（对应下载页的 PowerShell 命令） |
| `zipdir.go` | 打包用的小工具（Go 标准库）：zip 条目用 `/` 分隔并保留 Unix 权限位 |

## 打包

```bash
bash packaging/package.sh 0.1.0 dist/release
```

产物（`dist/release/`）：

```
nsoar-v0.1.0-windows-amd64.zip
nsoar-v0.1.0-windows-arm64.zip
nsoar-v0.1.0-macos-amd64.zip
nsoar-v0.1.0-macos-arm64.zip
nsoar-v0.1.0-linux-amd64.zip
nsoar-v0.1.0-linux-arm64.zip
```

每个 zip 的布局（解压到安装目录即用，例如 `~/.nsoar`）：

```
bin/nsoar(.exe)        编译器（Go 交叉编译）
pkg/std/...            标准库（28 个包）
lib/runtime/<triple>/  预编译运行时（Rust 风格 sysroot：runtime.o / plat.a /
                       nsr-runtime.o / manifest.txt）——随包分发，构建直接链接
```

默认**不**包含 `llvm/`：发布压缩包含编译器、标准库与预编译运行时（`lib/runtime/<triple>/`）；构建用户程序所需的 LLVM 工具链由用户自备（见官网下载页）。

- 编译器按平台用 Go 交叉编译：`GOOS`/`GOARCH` 与目标平台对应。
- 预编译运行时：用 `nsoar runtime bundle --out <dir>/<triple>` 生成；设置 `NSOAR_RUNTIME_BUNDLES=<dir>` 后 `package.sh` 按 triple 拷进对应平台 zip 的 `lib/runtime/<triple>/`。编译器构建用户程序时命中就直接链接（首次构建秒级）；不匹配（交叉编译 / 调试 / ASan / clang 主版本不同）时回退到内嵌源码按需编译。
- 运行时源码（`src/runtime/csrc/data/`、`src/runtime/nsr/`）经 `go:embed` 内嵌在编译器里（`Nsoar/runtime/csrc`、`Nsoar/runtime/nsr`），作为回退路径；`lib/runtime/` 里不放源码。
- 可选随附工具链：设置 `NSOAR_LLVM_DIR=<该平台可用的 LLVM 工具链目录>` 会把该目录打成 zip 内的 `llvm/`（安装后编译器优先使用它）。`NSOAR_SKIP_LLVM=1` 可强制跳过。
- 打包用 `packaging/zipdir.go`（Go 标准库）：条目用 `/` 分隔，`bin/` 下文件带 0755 权限位（手动解压后 `nsoar` 直接可执行）。

## 发布到 GitHub Releases

一次发布要上传：六个 zip + `install.sh` + `install.ps1`。

```bash
gh release create v0.1.0 dist/release/*.zip packaging/install.sh packaging/install.ps1 \
  --title "v0.1.0" --notes-file website/content/zh/changelog.md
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
curl -fsSIL https://github.com/nanxiangxi/Nsoar/releases/latest/download/nsoar-v0.1.0-linux-amd64.zip | head -n 1
```

  三条都应返回 `HTTP/1.1 200 OK`（或 302 跟随后 200）。

## 官网部署

```bash
bash website/build.sh
```

把 `website/dist/` 发布到静态托管（GitHub Pages）。`website/CNAME`（`www.nsoar.cc`）会随构建复制为 `dist/CNAME`。
