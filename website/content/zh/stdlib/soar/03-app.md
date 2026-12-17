---
title: App 驱动
---

## AppOptions 与 NewApp

```nsr
val mut app := soar.NewApp(soar.AppOptions { style: appCss })
```

| 字段 | 说明 |
|---|---|
| `style` | CSS 样式表文本（常用 `embed("app.css")`） |
| `title` / `width` / `height` | 窗口缺省值（`view!` 的 `<window>` 声明优先） |

`NewApp` 此时**不创建窗口**；窗口在第一次 `Frame` 读取 `<window>` 声明后创建。

## 事件循环

```nsr
for app.IsOpen()
{
    app.BeginFrame()                       // 清瞬时输入 + 把窗口事件喂进 Input
    val msgs := soar.Frame(app, m.view())  // 声明/创建窗口 → CSS 计算 → 布局 → 绘制 → 命中 → []Msg
    for msg in msgs { m.update(msg) }
    app.Present()                          // 提交位图到窗口
    soar.SleepMs(16)                       // ~60FPS
}
app.Close()
```

## App 方法

| 方法 | 说明 |
|---|---|
| `IsOpen()` | 窗口未创建前返回 true；创建后看窗口是否关闭 |
| `BeginFrame()` | 每帧开始：`inp.BeginFrame()` + `inp.Pump(win)` |
| `Present()` | 把画布呈现到窗口 |
| `Close()` | 关闭窗口（之后 `IsOpen()` 为 false；`Frame` 不再重建窗口） |
| `WindowName()` | 窗口名（`<window name="main">` 声明） |
| `GetWindow() : Window` | 取低层窗口对象 |
| `SetTitle(t)` / `SetPos(x,y)` / `SetSize(w,h)` | 标题 / 位置 / 客户区尺寸（`SetSize` 同步 `Canvas.Resize`） |
| `SetTopmost(on)` / `SetResizable(on)` | 置顶 / 可缩放 |
| `Minimize()` / `Maximize()` / `Restore()` | 窗口状态 |
| `Focus()` / `Show()` / `Hide()` | 聚焦 / 显示 / 隐藏 |

## Frame<M>(app, view) : []M

1. 首帧：读 view 根 `<window>` 的声明 → `WindowSpec` → 创建窗口/画布（`framed`/`frameless` 决定是否自绘标题栏）
2. 清屏 →（无头时自绘标题栏）+ 每节点 `ResolveStyle`（CSS 级联）→ 布局/绘制 → 收集命中 `on_click` 的 `Msg`
3. 返回本帧 `[]Msg`（由调用方 `update`）

低层类型：`soar.Node<M>`（`tag/text/id/cls/style/value/placeholder/width/height/checked/disabled/hidden/…/children`）、
`soar.View<M> { nodes []Node<M> }`、`soar.Input`、`soar.Canvas`、`soar.Theme`。
