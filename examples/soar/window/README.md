# soar window demo（M3 可运行）

Win32 窗口 + `soar.Canvas` 软件光栅化自绘的最小可用示例：

```bash
nsoar run examples/soar/window/main.nsr
```

- 打开一个 640×400 窗口（标题 "Soar Window Demo"）；
- 用 `Canvas` 画圆角面板、圆、点阵文字，`win.Present(cv)` 提交到窗口；
- 事件循环：`win.PollEvent()` 返回 `soar.Event`（点击计数，关闭按钮退出）。

涉及 API（M3）：`soar.NewWindow / Window.Valid / IsOpen / PollEvent / Present / Close`、
`soar.Event`、`soar.Canvas`（Clear/FillRect/FillRoundRect/FillCircle/DrawText）、
`soar.Color`、`soar.Font` / `BuiltinFont()`、`soar.SleepMs`。

> 仅 Windows 平台实现了窗口后端（`src/runtime/csrc/data/rt_soar.inc` 的 Win32 部分）；
> Linux/macOS 后端待 M6。
