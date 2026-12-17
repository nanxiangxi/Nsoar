---
title: 概述
---

`soar` 是 Nsoar 的**自绘跨平台 GUI 标准库**：写法像 HTML + CSS（`view!` 视图语法 + CSS 子集），
渲染是 Nsoar 自己的软件光栅化（`Canvas`）+ 原生窗口位图提交，**不使用 WebView / JS / 浏览器内核**。

- 视图声明：`view! { <window …> <div class="card"> … </div> </window> }`
- 样式：CSS 子集（选择器 / 变量 / 级联 / 继承），`embed("app.css")`
- 事件：`on_click={Msg.Inc}`、`on_input={Msg.SetName}` → `soar.Frame(app, view)` 返回 `[]Msg`
- 窗口：声明式 `WindowSpec`（有头/无头、尺寸、位置、置顶、隐藏、最小/最大尺寸）
- 结构：`src/view.nsr`（Node/View）、`css.nsr`（样式表）、`app.nsr`（App + 布局/绘制/命中）、
  `window.nsr`（窗口）、`canvas.nsr`（光栅）、`font.nsr`（内置点阵字体）、`platform.nsr`（平台 intrinsic）

**子文档**

| 文档 | 内容 |
|---|---|
| [快速开始](00_快速开始/00-安装与引入.md) | 安装/引入、三层写法、运行；[最小示例](00_快速开始/01-最小示例.md) |
| [窗口](01_窗口/00-窗口选项.md) | `WindowSpec`、`view!` 的 `<window>` 声明、有头/无头、属性表 |
| [view! 与 CSS](02-view-css.md) | 视图语法、事件属性、组件、CSS 子集 |
| [App 驱动](03-app.md) | `NewApp`、`Frame<M>` 流程、事件循环 |
