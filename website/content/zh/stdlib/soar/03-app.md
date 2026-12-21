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
    app.WaitEvents(-1)                     // 空闲阻塞：有新事件才画下一帧（静止时 0 CPU）
}
app.Close()
```

`WaitEvents(ms)` 是**空闲时的阻塞点**：

| 参数 | 行为 |
|---|---|
| `-1` | 无限等（纯事件驱动：画面静止时进程不占 CPU、不重画） |
| `0` | 立刻返回（纯探测：等价「先轮询一次」） |
| `n > 0` | 最多等 n 毫秒后返回（有动画/定时刷新时用） |

返回值 `bool` = 「等到了事件」。**不要用 `SleepMs(16)` 死循环**当空闲策略：
那样即使画面静止也每 16ms 重画一整帧（实测 0.48ms/帧 ≈ 单核 2.4% 的空闲
CPU）。需要 60FPS 动画时用 `WaitEvents(16)`（带睡眠，直到 16ms 才有下一帧）。

## App 方法

| 方法 | 说明 |
|---|---|
| `IsOpen()` | 窗口未创建前返回 true；创建后看窗口是否关闭 |
| `BeginFrame()` | 每帧开始：`inp.BeginFrame()` + `inp.Pump(win)` |
| `Present()` | 把画布呈现到窗口 |
| `WaitEvents(ms) : bool` | 阻塞等事件（`-1` 无限 / `0` 探测 / `n` 超时）；空闲阻塞点 |
| `Close()` | 关闭窗口（之后 `IsOpen()` 为 false；`Frame` 不再重建窗口） |
| `WindowName()` | 窗口名（`<window name="main">` 声明） |
| `GetWindow() : Window` | 取低层窗口对象 |
| `SetTitle(t)` / `SetPos(x,y)` / `SetSize(w,h)` | 标题 / 位置 / 客户区尺寸（`SetSize` 同步 `Canvas.Resize`） |
| `SetTopmost(on)` / `SetResizable(on)` | 置顶 / 可缩放 |
| `Minimize()` / `Maximize()` / `Restore()` | 窗口状态 |
| `Focus()` / `Show()` / `Hide()` | 聚焦 / 显示 / 隐藏 |

低层 `Window.WaitEvents(ms) : bool` 同签名同语义（`App.WaitEvents` 只是转发）。

## Frame<M>(app, view) : []M

1. 首帧：读 view 根 `<window>` 的声明 → `WindowSpec` → 创建窗口/画布（`frameless` 只决定有无系统边框；框架不画标题栏）
2. 清屏 → 每节点解析样式（CSS 级联 + 交互伪类）→ 布局/绘制 → 收集命中事件属性的 `Msg`
3. 返回本帧 `[]Msg`（由调用方 `update`）

伪类状态跨帧：本帧的命中盒存进 `app.boxes`，下一帧样式解析时用于判 `:hover`
/`:active`（与浏览器一致，鼠标进入后**下一帧**才亮）；`:focus` 来自
`app.ed.focus`，`:checked`/`:disabled` 来自节点属性。

低层类型：`soar.Node<M>`（`tag/text/id/cls/style/value/placeholder/width/height/checked/disabled/hidden/…/children`；
表单控件另有 `num/min/max/step` 与 `on_change` 的三种闭包）、
`soar.View<M> { nodes []Node<M> }`、`soar.Input`、`soar.Canvas`、`soar.Theme`。
