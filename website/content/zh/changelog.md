---
title: 更新记录
layout: page
---

## 开发中（0.1.0-dev）

**soar GUI 标准库（自绘、跨平台）**

- 新增 `soar` 标准库：`view!` 视图语法（解析期展开为 `soar.View<M>`/`soar.Node<M>`）、
  CSS 子集样式引擎（`css.nsr`，Nsoar 自实现）、`App` 驱动（`Frame<M>` 布局/绘制/命中 → `[]Msg`）。
- 窗口声明：`WindowSpec`（`title/width/height/x/y/always_on_top/frameless/resizable/hidden/
  min_width/min_height/max_width/max_height`）+ `view!` 的 `<window>` 属性；有头（系统默认装饰窗）/
  无头（无边框、自绘标题栏与关闭按钮）；先声明窗口、创建后再绘制内容。
- 平台层只保留最小 C（`rt_soar.inc`：Win32/X11 窗口、事件泵、位图提交、窗口拖动原语）。
- 文档：[soar GUI 标准库](stdlib/soar/00-overview.html)（窗口 / view! 与 CSS / App 驱动 子文档）。

**编译器修复**

- 递归泛型结构体特化（`Node<M>` 含 `children []Node<M>`）先登记占位表，避免栈溢出。
- 跨包泛型调用形参短名与实参规范名按末尾段比较（`View<M>` ↔ `soar.View<Msg>`）。
- `[]u8` 等窄标量数组克隆步长（DescScalar1/2/4 宽度）；字段链纯值结构体实参改用栈复制，消除每次调用泄漏。

## v0.0.1 — 2026-12-16

首个公开发布版本。

**语言**

- 值声明 `val` / `val mut`，类型推断与显式标注
- 函数、多返回值、`defer`、函数值
- `if` / `for`（条件、无限、三段式、for-in）/ `switch` / `match`
- 数组 `[]T`、定长数组 `[N]T`、`Map`、结构体、枚举（含带载荷 + 穷尽 `match`）
- 错误处理：`!T` 错误组与 `!>` 强制处理（传播 / 就地处理）
- 泛型与接口约束（`<T: Display>`），编译期单态化
- 并发（ESC）：`scope` / `try_scope` / `spawn` / `Task<T>` / `Chan<T>` / `select`
- 内存：区域（region）+ 句柄模型；编译期安全与泄漏闭合证明；无 `unsafe`

**标准库**

- 28 个包：`fmt` / `strlib` / `os` / `io` / `json` / `net` / `http` / `tls` / `crypto` /
  `hash` / `hex` / `base64` / `compress` / `sort` / `slices` / `collections` / `math` /
  `big` / `time` / `rand` / `url` / `mime` / `regexp` / `flag` / `log` / `sync` /
  `testing` / `builtins`

**工具链**

- `nsoar build / run / test / std / mod / fmt / env / doctor / lsp`
- 交叉编译（`--target`）与多平台目标
- 编译期静态检查：S5 越界证明、S7 区域安全、S8 泄漏闭合
- 发布压缩包含编译器（`bin/`）、标准库源码（`pkg/std/`）与预编译运行时（`lib/runtime/<triple>/`）；运行时源码也内嵌在编译器内作为回退。不包含 LLVM 工具链，构建需本机 clang / lld / llvm-ar

**文档**

- 官网与文档站上线（本站在 Nsoar 自举生成器上生成）
- 语言文档：基础、函数、控制流、数据、错误处理、内存、并发、泛型、标准库、工具链、包与模块
