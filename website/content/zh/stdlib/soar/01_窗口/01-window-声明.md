---
title: window 声明
---

```nsr
view! {
    <window name="main" title="My Application" width={1200} height={800}
            x={100} y={100} frameless={false} always_on_top={false}
            resizable={true} hidden={false}
            min_width={400} min_height={300} max_width={1920} max_height={1080}>
        ...
    </window>
}
```

- 属性名对应 `WindowSpec` 字段：`name`、`title`、`width`、`height`、`x`、`y`、
  `always_on_top`、`frameless`、`resizable`、`hidden`、
  `min_width`、`min_height`、`max_width`、`max_height`。
- `name` 是窗口身份（`app.WindowName()`，多窗口/调试寻址用）。
- 布尔属性可简写（`hidden` 等价 `hidden={true}`）。
- `AppOptions` 里也可给 `title` / `width` / `height` 作缺省值（view 声明优先）。

## 生命周期事件

窗口事件（`Event`）：`Resized(w,h)`、`Activate`（获得前台）、`Deactivate`（失去前台）、
`Close`（关闭请求）。`Input` 里的 `activated` 字段跨帧保留（由 Activate/Deactivate 更新）。

无边框（`frameless: true`）时**框架不画任何窗口装饰**：标题栏、关闭/最小化/最大化按钮、
缩放手柄全部由用户在视图/画布里自绘（拖动用 `Window.BeginDrag()`）。

## 运行时窗口操作

`App`（或 `app.GetWindow()` 取到低层 `Window`）：

| 方法 | 说明 |
|---|---|
| `SetTitle(t)` | 改标题 |
| `SetPos(x, y)` | 移动窗口 |
| `SetSize(w, h)` | 改客户区尺寸（同步 Canvas.Resize） |
| `SetTopmost(on)` | 置顶开关 |
| `SetResizable(on)` | 可缩放开关 |
| `Minimize()` / `Maximize()` / `Restore()` | 最小化/最大化/还原 |
| `Focus()` / `Show()` / `Hide()` | 聚焦 / 显示 / 隐藏 |

低层 `Window` 另有：`X()` / `Y()` 屏幕坐标、`State() : WindowState`（Normal/Minimized/Maximized）、
`IsActive()`、`IsVisible()`、`SetMinMax(minw,minh,maxw,maxh)`。
