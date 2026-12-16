# Todo —— soar GUI 标准库设计预览（Demo）

> **状态：设计预览（design preview），暂不可编译运行。** `soar` GUI 标准库尚未实现；
> 本目录用于展示「按 v3 架构写项目」时的真实项目结构与代码形态，供设计评审。
> 设计文档：`docs/开发流程/GUI/01-04`。

## 项目结构

```
todo/
  nsoar.mod                 模块清单（name = "todo"）
  main.nsr                  入口：NewApp + 初始 state + app.Run(mut state, view, model.Update)
  view.nsr                  view(state) → View<Msg>（多窗口 + 列表 + 表单）
  app.css                   样式表（CSS 变量 / 选择器 / 伪类 / flex / 暗色媒体查询）
  model/
    model.nsr               Todo / Filter / Msg / State / Update（纯数据逻辑，不依赖 GUI）
  components/
    todo_row.nsr            用户组件 TodoRow（props 结构体 + 泛型 M + children）
    filter_tabs.nsr         用户组件 FilterTabs
```

分层意图：

- **model/** 只做状态与更新（可单测，不依赖 soar）；
- **view.nsr** 是纯函数 `view(state)`，用 `view!` 声明界面结构；布局与外观交给 app.css；
- **components/** 是用户组件（与官方组件同一套规则：props 结构体、`<Tag ...>` 调用、
  泛型消息 `M`）；
- **main.nsr** 只负责组装 `App` 并启动事件循环。

## 用到的能力（对应设计）

| 位置 | 设计点 |
|---|---|
| `view.nsr` 顶层两个 `<window>` | 多窗口：`about` 带 `owner="main"` + `modal={true}`，由 `state.about_open` 控制出现/消失 |
| `on_click={model.Msg.Add}`、`on_input={model.Msg.SetDraft}` | 事件属性 = `Msg` 值；带载荷枚举构造器作为函数简写 |
| `{ for item in visibleItems(state) { ... } }` / `{ if ... }` | 视图内 Nsoar 控制流；`view` 是纯函数，派生值直接算 |
| `class="app"` / `app.css` `:hover/:focus/:disabled` | CSS 子集：flex 布局、变量、伪类、响应式（`prefers-color-scheme`） |
| `<Button>` / `<TextField>` / `<Heading>` / `<Empty>` | 官方组件库（`soar` 内置） |
| `<TodoRow>` / `<FilterTabs>` | 用户组件：props 结构体 + children + `fn(T) : M` 回调 |
| `embed("app.css")` | 编译期嵌入样式表为 `string` |

## 文件速览

- `main.nsr`：`soar.NewApp(soar.AppOptions{...})` → `app.Run(mut state, view, model.Update)`。
- `model/model.nsr`：`Update(mut state, msg)` 用 `match` 改状态；`view` 只读 state。
- `view.nsr`：`<window>` + `<div class="app">` + 输入行 + `FilterTabs` + `scroll` 列表 +
  状态栏；第二个 `<window id="about">` 是模态窗口。
- `components/todo_row.nsr`：`TodoRowProps<M> { todo, on_toggle fn(i64) : M, on_remove fn(i64) : M }`。
- `app.css`：`:root` 变量 + `@media (prefers-color-scheme: dark)`；按钮/输入/标签/列表样式。

## 备注（设计阶段已知待定）

- JSX 风格 `view!` 语法、组件的「属性→props 字段」映射、带载荷枚举构造器作为函数值、
  `app.Run(mut state, view, update)` 的泛型驱动，都依赖编译器支持（M0 验证项）；
  若某项不改会退化写法在 M0 结论里定。
- 官方组件（Heading / Button / TextField / Checkbox / Empty / …）的最终 props 名
  以 `04-组件体系与组件库.md` 为准。
