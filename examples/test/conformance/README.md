# 语法符合性测试（Conformance Tests）

`examples/` 下的用例统一由 `nsoar test` 运行。

- `examples/test/conformance/`：**设计符合性**。期望值只来自
  `docs/语言文档/`（面向用户的最终文档）的规范文本。
  用例通过 ≠ 通过测试；用例能暴露「实现与文档不符」才是有效用例。
  `docs/语言设计/` 只作为历史设计记录，不再作为判定依据。

## 目录约定

仓库中所有「非编译器源码」的用例统一放在 `examples/` 下：

```
examples/
  bench/                     # 性能基准（与 Go/Rust 对照）
  test/
    conformance/             # 设计符合性（本目录，手写用例）
      val/                   # 对应 docs/语言文档/01_语法/01_val.md
        01_immutable_default/
          main.nsr
          main.expect_error
        02_mut_allows_assign/
          main.nsr
          main.expected
        ...
      function/  if/  for/  switch/
      block_syntax/  comments/  operators/
      struct/  array/  map/  string/  type_system/
      multi_return/  error_handling/  generics/  enum/
      export/  cross_platform/
      esc/  esc_boundary/    # 对应 docs/语言文档/04_并发/（待重写）
      pending/               # 设计已定但实现尚未支持；不进入通过率统计
```

> 目录已规范化：源码在 `src/`、文档在 `docs/`、最终生产内容在 `Nsoar/`、
> 所有测试与示例在 `examples/`。`nsoar test` 不带参数时默认运行
> `examples/test/conformance`。

**每个用例一个子目录**：源文件固定为 `main.nsr`，伴随文件同前缀（`main.expected`
等）。这样每个用例的构建产物（`main.exe`）互不污染，目录也不会混在一起。

`nsoar test` 在每次编译前会清理该用例的旧产物（`main.exe` / `main.ll` /
`main.pdb`），因此期望编译失败的用例（`.expect_error`）不会残留上一次成功构建的
二进制。

运行：

```bash
nsoar test examples/test/conformance/val     # 单个章节
nsoar test examples/test/conformance         # 递归运行全部（报告名带章节前缀）
```

`nsoar test` 现在会递归扫描：含 `main.nsr` 的子目录是一个用例；其余子目录视为
分类目录继续向下（跳过 `.` 开头与 `build-log-*`）。平铺布局
（`<name>.nsr`）同样支持。

## 用例命名

```
NN_short_name/                # 目录名，NN 对应文档章节序号
  main.nsr                    # 用例源码
  main.expected               # 期望 stdout
  main.expect_error           # 期望编译失败（每行一条必须在诊断中出现）
  main.expect_panic           # 期望编译成功、运行失败
  main.mismatch               # 实现与规范不符的说明（不参与运行）
```

`NN` 对应设计文档的章节序号，便于按文档顺序阅读。

## 文件头（必填）

```nsoar
// 设计来源: docs/语言文档/01_语法/01_val.md §2
// 设计要求: 块声明单行用逗号分隔、多行用换行分隔，两者不能混用
// 判定点: 单行漏写逗号 / 多行写逗号都必须编译失败
```

## 审查流程（重要）

1. **先读设计**，把该章节拆成可判定的条目（不是照抄示例）。
2. **手写用例**，期望值从设计推导，不从当前编译器输出复制。
3. 运行 `nsoar test ...`，按结果分类：
   - 编译/运行符合设计 → 记录 ✅
   - 用例失败（实现与设计不符）→ 记录 ❌ 并写「偏差说明」（实际 vs 设计）
   - 设计明确但实现未支持 → 用例移到 `pending/`，记录 ⚠️
   - 设计有歧义 → 记录 ❓，先确认再写
4. 只有确认后的偏差才改实现或改设计文档；**不得改 `.expected` 去迁就实现**。

进度总表：`docs/开发流程/语法符合性测试清单.md`。
