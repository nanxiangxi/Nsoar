---
title: soar GUI 标准库
---

`soar` 是 Nsoar 的**自绘跨平台 GUI 标准库**：写法像 HTML + CSS（`view!` 视图语法 + CSS 子集），
渲染是 Nsoar 自己的软件光栅化（`Canvas`）+ 原生窗口位图提交，**不使用 WebView / JS / 浏览器内核**。

- 视图声明：`view! { <window …> <div class="card"> … </div> </window> }`
- 样式：CSS 子集（选择器 / 变量 / 级联 / 继承），`embed("app.css")`
- 事件：`on_click={Msg.Inc}`、`on_input={Msg.SetName}` → `soar.Frame(app, view)` 返回 `[]Msg`
- 窗口：声明式 `WindowSpec`（有头/无头、尺寸、位置、置顶、隐藏、最小/最大尺寸）
- 结构：`src/view.nsr`（Node/View）、`css.nsr`（样式表）、`app.nsr`（App + 布局/绘制/命中）、
  `window.nsr`（窗口）、`canvas.nsr`（光栅）、`font.nsr`（内置点阵字体）、`platform.nsr`（平台 intrinsic）

## 子文档

| 文档 | 内容 |
|---|---|
| [窗口](01-window.md) | `WindowSpec`、`view!` 的 `<window>` 声明、有头/无头、属性表 |
| [view! 与 CSS](02-view-css.md) | 视图语法、事件属性、组件、CSS 子集 |
| [App 驱动](03-app.md) | `NewApp`、`Frame<M>` 流程、事件循环 |

## 快速开始

```nsr
package main

impt "fmt"
impt "soar"

embed("app.css")
val appCss string = ""

enum Msg
{
    Inc
}

struct Model
{
    count i64
}

impl Model
{
    fn self view() : soar.View<Msg>
    {
        r> view! {
            <window title="Demo" width={480} height={320} frameless={true}>
                <div class="root">
                    <label class="title">Count: {fmt.ToString(self.count)}</label>
                    <button on_click={Msg.Inc}>+1</button>
                </div>
            </window>
        }
    }

    fn self mut update(msg Msg)
    {
        match msg
        {
            Msg.Inc => { self.count = self.count + 1 }
        }
    }
}

fn main()
{
    val mut m := Model { count: 0 }
    val mut app := soar.NewApp(soar.AppOptions { style: appCss })
    for app.IsOpen()
    {
        app.BeginFrame()
        val msgs := soar.Frame(app, m.view())
        for msg in msgs
        {
            m.update(msg)
        }
        app.Present()
        soar.SleepMs(16)
    }
    app.Close()
}
```

> 平台边界：只有 `rt_soar.inc`（Win32 / X11 的窗口、事件泵、位图提交）是 C 平台桩，
> 其余全部为 Nsoar 实现，便于后续全量自举。
