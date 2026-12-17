---
title: soar — 窗口
---

## WindowSpec

创建窗口**之前**先用 `WindowSpec` 声明窗口类型与属性；`App.Frame` 首帧读取视图根的
`<window>` 声明后创建窗口与画布，然后才布局/绘制内容。

```nsr
struct WindowSpec
{
    title string
    width i64
    height i64
    x i64
    y i64
    always_on_top bool
    frameless bool
    resizable bool
    hidden bool
    min_width i64
    min_height i64
    max_width i64
    max_height i64
}
```

| 字段 | 默认 | 说明 |
|---|---|---|
| `title` | `""` | 窗口标题 |
| `width` / `height` | 640 / 420 | 客户区尺寸（px） |
| `x` / `y` | -1（系统默认） | 窗口左上角屏幕坐标 |
| `always_on_top` | false | 置顶（Win32 `WS_EX_TOPMOST`） |
| `frameless` | false | `false` = **有头**（系统默认装饰窗）；`true` = **无头**（无系统边框，标题栏由 soar 自绘） |
| `resizable` | true | 是否允许调整大小 |
| `hidden` | false | 初始隐藏（不显示） |
| `min_width` / `min_height` | 0 | 最小尺寸（0 = 不限；Win32 `WM_GETMINMAXINFO`） |
| `max_width` / `max_height` | 0 | 最大尺寸（0 = 不限） |

函数：`soar.DefaultWindowSpec()`、`soar.NewWindowSpec(spec) : Window`（失败时 `Valid()==false`）、
`soar.NewWindow(title, w, h)`（无头窗口快捷方式）。

## view! 的 `<window>` 声明

```nsr
view! {
    <window title="My Application" width={1200} height={800}
            x={100} y={100} frameless={false} always_on_top={false}
            resizable={true} hidden={false}
            min_width={400} min_height={300} max_width={1920} max_height={1080}>
        ...
    </window>
}
```

- 属性名对应 `WindowSpec` 字段：`title`、`width`、`height`、`x`、`y`、`always_on_top`、
  `frameless`、`resizable`、`hidden`、`min_width`、`min_height`、`max_width`、`max_height`。
- 布尔属性可简写（`hidden` 等价 `hidden={true}`）。
- `AppOptions` 里也可给 `title` / `width` / `height` 作缺省值（view 声明优先）。

## Window 对象（低层 API）

`Window` 也可脱离 `App` 单独使用（`soar.NewWindow` / `soar.NewWindowSpec`）：

| 方法 | 说明 |
|---|---|
| `IsOpen()` / `Valid()` | 窗口是否仍打开 / 句柄有效 |
| `Width()` / `Height()` | 客户区尺寸 |
| `SetTitle(title)` | 改标题 |
| `BeginDrag()` | 自绘标题栏按下时调用（交系统进入拖动，Win32） |
| `PollEvent() : Event` | 取一个事件（非阻塞）；`soar.Input` 的 `Pump(win)` 可批量喂入 |
| `Present(cv)` | 把 `Canvas` 像素提交到窗口 |
| `Close()` | 销毁窗口 |
