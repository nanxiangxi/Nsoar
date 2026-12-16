# 贡献指南

感谢关注 Nsoar。本文说明如何报告问题、提交改动，以及本仓库的开发与测试约定。

参与本项目即表示同意遵守 [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md)。

## 报告问题

- 使用仓库的 Issue 提出 bug 报告或功能建议；请附上最小可复现的 `.nsr` 片段、完整诊断信息与运行环境（`nsoar version`、`nsoar env`）。
- 安全问题请不要公开开 issue，按 [SECURITY.md](SECURITY.md) 私下报告。

## 开发环境

- Go 1.21+（构建编译器）
- Clang + lld（编译/链接用户程序；发布包随附 LLVM 工具链，源码树内开发可用系统 clang）
- 可选：Rust（运行三语言基准）

## 构建与测试

在仓库根目录：

```bash
cd src
go build -o ../Nsoar/bin/nsoar .          # Windows 上用 nsoar.exe

go test ./...                             # 编译器自身的单元测试
./Nsoar/bin/nsoar test examples/test/conformance   # 语法符合性用例（约 1591 条）
./Nsoar/bin/nsoar test --asan examples/test/conformance   # 地址消毒器（内存安全回归）

go run examples/bench/run_bench.go        # Nsoar / Go / Rust 基准（写 examples/bench/性能报告.md）
bash website/build.sh                     # 重建官网
```

- 改动编译器时请跑全量 regression（`go test ./...` + conformance 普通与 `--asan` 两轮）。
- 运行有内存风险的命令时建议加内存上限并设置超时；不要在空中断网/负载高的机器上对比性能数字。
- 性能相关改动请附 `go run examples/bench/run_bench.go -only <用例> -rounds 9` 的前后对比。

## 提交约定

- 改动尽量小、单一目的：一个 commit 做一件事。
- 提交前确认 `go vet ./...`、`go test ./...` 与相关用例通过。
- commit message 用 `<type>: <说明>` 格式，`type` 可取 `feat` / `fix` / `perf` / `docs` / `test` / `refactor`。
- 修 bug 请同时加一条符合性用例：`examples/test/conformance/<类别>/<编号_名称>/main.nsr`，并配同名 `main.expected`（期望输出）或 `main.expect_error`（应当编译失败并匹配诊断片段）。
- 语言语义以 `website/content/zh/` 的文档为准；如文档与实现冲突，请先按语言设计规范判断，不要仅凭实现改文档。

## 文档

- 站点文档全部在 `website/content/zh/`（`guide/01_基础`、`guide/02_语法`、`guide/03_进阶`、`guide/04_工具链`、`stdlib/`），不要提交 `website/dist/`（构建产物）。
- 修改文档后运行 `bash website/build.sh` 确认生成正常。
- 站点的设计/目录约定见 `website/README.md`。

## 许可

向本仓库提交的贡献视为在 [MIT License](LICENSE) 下发布。
