---
title: Window 对象
---

`Window` 可脱离 `App` 单独使用（`soar.NewWindow` / `soar.NewWindowSpec`），
也是 `App.GetWindow()` 的返回类型（`app.win` / `app.win.handle`）。

## 基本

| 方法 | 说明 |
|---|---|
| `Valid()` | 窗口句柄有效 |
| `IsOpen()` | 窗口是否仍打开（未收到 Close） |
| `Width()` / `Height()` | 客户区尺寸 |
| `X()` / `Y()` | 窗口左上角屏幕坐标 |
| `State() : WindowState` | Normal / Minimized / Maximized |
| `IsActive()` | 是否处于前台激活态 |
| `IsVisible()` | 当前是否可见 |
| `PollEvent() : Event` | 取一个事件（非阻塞）；`soar.Input.Pump(win)` 可批量喂入 |
| `Present(cv Canvas)` | 把 `Canvas` 像素提交到窗口 |
| `Close()` | 销毁窗口（幂等） |

## 修改窗口

| 方法 | 说明 |
|---|---|
| `SetTitle(title)` | 改标题 |
| `SetPos(x, y)` | 移动窗口到屏幕坐标 |
| `SetSize(w, h)` | 改客户区尺寸 |
| `SetMinMax(minw, minh, maxw, maxh)` | 最小/最大尺寸约束（0 = 不限） |
| `SetTopmost(on bool)` | 置顶开关 |
| `SetResizable(on bool)` | 可缩放开关（Win32 改 `WS_THICKFRAME`） |
| `Show()` / `Hide()` | 显示 / 隐藏 |
| `Minimize()` / `Maximize()` / `Restore()` | 最小化 / 最大化 / 还原 |
| `Focus()` | 提到前台并聚焦 |
| `BeginDrag()` | 自绘标题栏按下时调用（交系统进入拖动，Win32） |

## 平台差异

- **Windows**：全部已实现（`GetWindowRect` / `SetWindowPos` / `ShowWindow` / `WM_GETMINMAXINFO` / `WM_ACTIVATE`）。
- **Linux X11**：位置/尺寸/显示/隐藏/最小化/聚焦已实现；尺寸约束（min/max）与可缩放切换暂忽略。
- 其它平台（macOS 等）：空桩（`Valid()` 返回 false）。
