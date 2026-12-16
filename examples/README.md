# examples — 非编译器源码目录约定

仓库中所有示例、基准、测试用例统一放在 `examples/` 下，编译器源码只保留在
`src/`，运行时在 `src/runtime/`，文档在 `docs/`。

```
examples/
  bench/       # 性能基准（Nsoar / Go / Rust 同题对照）
  demo/        # 可运行示例项目
  soar/        # soar GUI 标准库示例（当前为设计预览）
  test/        # 测试（不参与编译器构建）
    conformance/   # 设计符合性测试（手写，期望值来自 docs/语言文档/）
    fixtures/      # 被用例 impt 的包夹具（非测试，见 fixtures/README.md）
```

约定：

- 每个可独立运行的示例/测试都有自己的子目录，测试入口固定为 `main.nsr`；
- 测试使用 `nsoar test <目录>` 运行；该命令会递归扫描：
  含 `main.nsr` 的子目录是一个用例，其余子目录视为分类目录；
- 符合性用例的期望值只来自 `docs/语言文档/`，不从当前实现反推；
- 构建产物（`.exe` / `.ll` / `.o` / 日志目录）不作为源码提交，除非是
  基准报告明确引用；
- 新用例的目录归属和命名见对应子目录的 README。

当前：

- `bench/`：trees / mandel / net / concurrency 等基准与报告
- `demo/`：todo、echoserver 等示例项目
- `soar/`：soar GUI 标准库示例（设计预览，尚未可编译）
- `test/conformance/`：语法符合性测试（见 `test/conformance/README.md`）
- `test/fixtures/`：包夹具（见 `test/fixtures/README.md`）
