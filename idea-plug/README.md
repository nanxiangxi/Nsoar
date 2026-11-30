# Nsoar IDEA 插件

为 [Nsoar 编程语言](../../README.md) 提供 IntelliJ IDEA 支持：`.nsr` 源文件、
`nsoar.mod` 模块清单、`nsoar.lock` 锁文件与 `.nir` 中间表示。

## 功能

### Nsoar 源文件（`.nsr`）

| 能力 | 说明 |
|---|---|
| 文件类型 | `.nsr` 识别为 Nsoar，带独立图标 |
| 语法高亮 | 关键字、内置类型（`i8…i128` / `u8…u128` / `f32` / `f64`）、布尔/`nil` 字面量、数字、字符串、注释、操作符、括号 |
| 标识符语义着色 | 声明名、类型名、函数调用、方法调用、字段访问、包名、普通变量分别着色 |
| 类型迁移提示 | 旧别名 `int` / `byte` / `float64` 等提示「已移除（D358）：请改用 `i64` / `u8` / `f64`」 |
| 颜色设置页 | 设置 → 编辑器 → 颜色方案 → **Nsoar** |
| 注释 | `//` 行注释、`/* */` 块注释（不支持嵌套） |
| 括号 / 引号 | `()` `[]` `{}` 与 `"` 自动配对 |
| 代码折叠 | 跨行块、跨行块注释 |
| 结构视图 | package / import / fn / struct / enum / interface / type / impl（含方法）/ val / thread_local |
| 语法提示 | 非法字符、未闭合字符串或块注释、括号不配对、分号、`val x: T` 冒号标注、误用 `return` / `var` / `let`、非法 `//build:` 条件 |

### 模块清单与锁文件（`nsoar.mod` / `nsoar.lock`）

| 能力 | 说明 |
|---|---|
| 文件类型 | 按文件名精确识别 `nsoar.mod`、`nsoar.lock`，带清单图标 |
| 语法高亮 | 键名、段名、字符串值、`[excludes]` 裸模式、注释、等号、方括号 |
| 颜色设置页 | 设置 → 编辑器 → 颜色方案 → **Nsoar Manifest** |
| 结构视图 | 顶层字段 → `[dependencies]` 等段 → `[[packages]]` 包 → 字段 |
| 格式检查 | 与编译器 `src/module` 逐条对齐（见下） |

清单校验规则（全部来自编译器实现，不是自行拟定）：

- 顶层字段：`nsoar.mod` 只允许 `name` / `version` / `nsoar`；`nsoar.lock` 只允许 `lock_version`
- 段：`nsoar.mod` 只允许 `[dependencies]` / `[replacements]` / `[excludes]`；
  `nsoar.lock` 只允许 `[[packages]]`
- 模块名：非空、无路径分隔符/空白、仅 `字母数字_- .`、字母或 `_` 开头、**全小写**
- 版本：`v` 前缀、`-pre` 后缀、最多三段
- 版本约束：精确版本 / `^` / `~` / `latest`
- 依赖路径：禁止相对路径、反斜杠、连续 `/`、空段
- 替换目标：`path@version`，缺版本会提示
- `[excludes]`：每行一个模式，禁止 `key = value`、禁止以 `/` 开头、禁止反斜杠、禁止 `..`
- 锁文件：`source` 仅允许 `stdlib` / `local` / `registry`；`checksum` 需以 `sha256:` 开头；
  包名重复、缺少 `name` / `version` 均提示
- 注释：`#` 与 `//`，引号内的不算注释（与编译器 `stripModComment` 一致）

### NIR 中间表示（`.nir`）

`nsoar build --log nir`（或 `--log all`）在 `build-log-<入口名>/` 下产出
`nir1.nir` / `nir2.nir` / `nir3.nir` / `core.nir`。

| 能力 | 说明 |
|---|---|
| 文件类型 | `.nir` 识别为 Nsoar NIR，带独立图标 |
| 语法高亮 | 指令助记符、类型、虚拟寄存器 `%v0`、全局符号 `@f`、基本块标签 `bb0`、数字、`<nil>`、注释 |
| 颜色设置页 | 设置 → 编辑器 → 颜色方案 → **Nsoar NIR** |
| 注释 | `;` 行注释（与 `src/nir/printer.go` 一致） |

指令集覆盖 `src/nir/instructions.go` 的全部助记符（`add` / `icmp` / `arr.push` /
`map.set` / `struct.get` / `str.concat` / `state_dispatch` / `error_raise` …）。

> **不处理 `.ll`**：LLVM IR 属于 LLVM 工具链的职责，本插件不接管该扩展名。

### 词法一致性

词法规则逐条对齐编译器 `src/lexer/lexer.go`：

- 类型按 D358「唯一命名」：只有 `i8/i16/i32/i64/i128`、`u8/u16/u32/u64/u128`、
  `f32/f64`、`bool`、`string`；旧别名已移除
- `r>` / `y>` 语法糖整体识别为关键字（`r > 1` 仍是标识符 + 比较符）
- 只有双引号字符串，没有字符字面量
- 数字支持 `0x` / `0b` / `0o` 前缀与十进制小数
- 标识符允许 Unicode 字母与 `_`
- 块注释不支持嵌套

`self`、`Chan`、`Task`、`Shared`、`Option` 在编译器里都是**普通标识符**
（不是词法关键字），插件保持一致；`isize` / `usize` 作为内置类型名着色。

## 构建

环境要求：JDK 21（可用 IDEA 自带 JBR）、Gradle 8.x、本机已安装 IntelliJ IDEA 2024.3+。

```bash
# 默认读取 build.gradle 中的 IDE 路径；换机器可用 -PidePath 覆盖
gradle test        # 单元测试（64 个）
gradle buildPlugin # 产物：build/distributions/nsoar-idea-plugin-0.2.0.zip
gradle runIde      # 启动带插件的沙箱 IDE
```

本机当前使用的 IDE：`D:/IntelliJ IDEA 2024.3.2.2`（`IU-243.23654.189`）。

### 安装

`Settings → Plugins → ⚙ → Install Plugin from Disk...`，选择以下任一文件：

- `dist/Nsoar-0.2.0.jar`（单文件 jar，推荐）
- `dist/Nsoar-0.2.0.zip`

重启 IDE 后打开任意 `.nsr` / `nsoar.mod` / `nsoar.lock`。

## 目录结构

```
src/main/java/com/nsoar/ide/
├── lang/       语言、文件类型、图标
├── lexer/      .nsr 词法器与 token 类型
├── highlight/  语法高亮与颜色设置页
├── parser/     轻量 ParserDefinition（扁平 AST）
├── psi/        PSI 文件与视图工厂
├── structure/  结构视图（声明扫描）
├── annotator/  .nsr 轻量语法检查
├── module/     nsoar.mod / nsoar.lock（文件类型、词法、高亮、校验、结构视图）
└── nir/        .nir 中间表示（文件类型、词法、高亮）
tools/          关键字 / 类型覆盖统计与编译器词法对照脚本
src/main/resources/META-INF/plugin.xml   插件注册
```

## 测试

`gradle test` 覆盖：

- `.nsr` 词法器分类与边界（`r>`/`y>`、数字进制、注释、字符串、字符字面量、非法字符）
- 每个 token 都有颜色键
- 仓库 `examples/` 下真实 `.nsr` 源码语料回归（token 完整覆盖、无非法字符）
- 结构视图声明识别
- 清单词法器（引号感知注释、段头、`[excludes]` 裸值、未闭合字符串）
- 清单校验（模块名、版本、约束、路径、排除模式、锁字段）
- `//build:` 表达式文法
- NIR 词法（用 `nsoar build --log all` 的真实 `nir1.nir` / `core.nir` 作语料）

`tools/` 下的脚本可重新核对关键字与类型覆盖：

```bash
python -I tools/keyword-diff.py    # 与编译器 token.go 逐项对照
python -I tools/keyword-coverage.py
python -I tools/type-coverage.py
```

## 已知限制

- 语法分析是**扁平 AST**（不构建表达式树），暂不支持重命名、跳转定义、自动补全、
  格式化等依赖结构化语义的功能。
- 语法检查只报告确定违规的写法，不做类型检查（类型检查由 `nsoar build` 负责）。
- 清单结构视图按文本行解析，节点不可跳转。
