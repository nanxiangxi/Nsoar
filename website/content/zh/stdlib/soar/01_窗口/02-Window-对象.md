---
title: Window 对象
---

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
