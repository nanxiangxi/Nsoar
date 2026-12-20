---
title: 窗口 API
---

窗口创建之后的**操作 / 生命周期 / 状态变化**都在这里（选项见 [窗口选项](01-窗口选项.md)）。

## 状态：`WindowState`

```nsr
enum WindowState
{
    Normal
    Minimized
    Maximized
    Fullscreen
}
```

`Window.State()` 返回当前状态。Win32：`WM_SIZE` 记录 max/min，`Fullscreen()` 置 Fullscreen 位。

## 生命周期事件（`Event`）

`Window.PollEvent()` 逐个取事件（或 `soar.Input.Pump(win)` 批量喂进 `Input`）：

| 事件 | 载荷 | 触发 |
|---|---|---|
| `Resized(w, h)` | 新客户区宽高 | 窗口尺寸变化 |
| `Activate` / `Deactivate` | — | 获得 / 失去前台（`Input.activated` 跨帧保留） |
| `Close` | — | 关闭请求（系统关闭按钮 / `WM_CLOSE`） |

## `Window` 方法（低层）

平台列写「全部」= Windows / Linux X11 / macOS 都有实现（移动端走宿主表面，见
[窗口选项](01-窗口选项.md) 的「平台矩阵」与「移动端」两节）。

| 方法 | 说明 | 平台 |
|---|---|---|
| `Valid()` | 句柄有效 | 全部 |
| `IsOpen()` | 未收到 Close | 全部 |
| `Width()` / `Height()` | 客户区尺寸 | 全部 |
| `X()` / `Y()` | 窗口左上角屏幕坐标（左上原点） | 全部 |
| `State() : WindowState` | 当前状态 | 全部 |
| `IsActive()` | 前台激活 | 全部 |
| `IsVisible()` | 当前可见 | 全部 |
| `SetTitle(t)` | 改标题 | 全部 |
| `SetPos(x, y)` / `SetSize(w, h)` | 位置 / 客户区尺寸 | 全部 |
| `SetMinMax(minw, minh, maxw, maxh)` | 尺寸约束 | 全部 |
| `Show()` / `Hide()` | 显示 / 隐藏 | 全部 |
| `Minimize()` / `Maximize()` / `Restore()` | 状态切换（X11 走 EWMH） | 全部 |
| `Fullscreen()` / `UnFullscreen()` | 全屏切换（X11 走 EWMH） | 全部 |
| `Center()` | 屏幕居中 | 全部 |
| `Focus()` | 提到前台并聚焦 | 全部 |
| `SetTopmost(on)` | 置顶（X11 仅 Raise，窗管决定是否真的置顶） | 全部 |
| `SetResizable(on)` | 可缩放 | 全部 |
| `SetTransparent(on)` | 透明窗口开关（Win32 分层窗口 / X11 需 32 位 visual） | 全部 |
| `BeginDrag()` | 自绘标题栏按下 → 系统拖动（X11 走 `_NET_WM_MOVERESIZE`） | 全部 |
| `PollEvent() : Event` | 取一个事件（非阻塞） | 全部 |
| `WaitEvents(ms) : bool` | 阻塞等事件（`-1` 无限 / `0` 探测 / `n` 超时） | 全部 |
| `Present(cv Canvas)` | 提交像素到窗口 | 全部 |
| `Close()` | 销毁窗口（幂等） | 全部 |

## `App` 上的窗口方法

`App` 会同步自身状态与画布尺寸：

| 方法 | 说明 |
|---|---|
| `WindowName()` | 窗口名（`<window name="…">`） |
| `GetWindow() : Window` | 取低层窗口对象 |
| `SetTitle(t)` / `SetPos(x, y)` / `SetSize(w, h)` | 标题 / 位置 / 尺寸（`SetSize` 同步 `Canvas.Resize`） |
| `SetTopmost(on)` / `SetResizable(on)` | 置顶 / 可缩放 |
| `Minimize()` / `Maximize()` / `Restore()` / `Fullscreen()` / `UnFullscreen()` / `Center()` | 窗口状态 |
| `Focus()` / `Show()` / `Hide()` | 聚焦 / 显示 / 隐藏 |
| `Close()` | 关闭（之后 `IsOpen()` 为 false，`Frame` 不再重建窗口） |
| `IsOpen()` | 是否继续主循环 |

## 自绘关闭/拖动（无头窗口）

无头窗口没有系统关闭按钮，开发者自己触发：

```nsr
if app.inp.ClickedIn(w - 28, 0, 28, 28)
{
    app.Close()           // 或：state.quit = true → 主循环 break
}
app.win.BeginDrag()       // 标题栏按下 → 让系统接管拖动（Win32）
```
