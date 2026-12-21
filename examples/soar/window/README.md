# soar window demo（view! + CSS + 组件）

`soar` GUI 标准库的最小可用示例：`view!` 声明视图树、`app.css` 决定外观、
`soar.Frame(app, view)` 布局/绘制/命中。

```bash
nsoar run                        # 在 examples/soar/window 目录下
nsoar run examples/soar/window/main.nsr
```

- 一个 480×520 的窗口（`frameless: false` → 有系统边框；框架不画任何装饰）；
- 视图里三个按钮：`+1` / `-1` / `关闭`（`on_click={Msg.…}` → `Frame` 返回 `[]Msg`）；
- 第二张卡片演示**表单控件**（`checked` / `value` + `on_change`）：
  `checkbox`（同意）、`switch`（开关）、一对 `radio`（红/蓝单选）、
  `slider`（0..100 步进 10）、`progress`（跟随 slider），下方一行实时状态文字；
- 外观完全由 `app.css` 决定（CSS 子集：类选择器、变量、圆角、边框、字号、gap，
  以及交互伪类 `:hover` / `:active` / `:checked` / `:disabled`）；
- 关掉：点「关闭」按钮（置 `m.quit` → 主循环 `break`）；
- **事件驱动循环**：`app.Present()` 之后 `app.WaitEvents(-1)`——阻塞等到有新事件
  才画下一帧（画面静止时进程 0 CPU、不重画）。要 60FPS 动画就用 `WaitEvents(16)`。

窗口后端（按平台分文件）覆盖：

| 平台 | 后端 |
|---|---|
| Windows | `Nsoar/pkg/std/soar/1.0.0/platform_win.nsr`（**纯 Nsoar**，`extern fn` 绑 Win32） |
| Linux | `Nsoar/pkg/std/soar/1.0.0/platform_x11.nsr`（**纯 Nsoar**，dlopen libX11 + `mem.call`） |
| macOS | `rt_soar_macos.inc`（Cocoa via objc runtime） |
| iOS / Android / HarmonyOS | `rt_soar_surface.inc`（宿主注入表面） |

Linux 上跑法同 Windows；WSLg / Xvfb 可用 `DISPLAY=:0`（或 `DISPLAY=:99`）验证。
移动端由宿主 App 粘合层把表面交进来（`nsoar_soar_surface_attach/set_buffer/push`），
详见 `website/content/zh/stdlib/soar/01_窗口/01-窗口选项.md`。
