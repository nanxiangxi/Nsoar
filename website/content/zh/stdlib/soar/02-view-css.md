---
title: view! 与 CSS
---

## view! 语法

`view! { … }` 只能出现在返回 `soar.View<M>` 或 `soar.Node<M>` 的函数体里；编译器在解析期
展开为普通的 `soar.View<M> { nodes: [ soar.Node<M> { … } ] }` 表达式（无运行时开销、无 JS）。

| 写法 | 说明 |
|---|---|
| `<tag a="s" b={expr}>children</tag>` | 元素；`tag` 为内置标签（小写） |
| `<tag … />` | 自闭合 |
| 文本 | 标签内直接写文本 |
| `{expr}` | 字符串插值（与相邻文本拼成一个 `#text` 节点） |
| `<Window …>`（首字母大写） | 组件：`Component<M>(ComponentProps{…}, children)` |
| `on_click={Msg.Inc}` | 点击 → 产生 `Msg`（`Frame` 返回数组） |
| `on_input={Msg.SetName}` | 输入变化 → `Msg.SetName(text)`（等价闭包 `fn(s string) : M { r> Msg.SetName(s) }`） |

通用属性：`id`、`class`、`style`、`title`、`name`、`value`、`placeholder`、
`width`、`height`、`checked`、`disabled`、`hidden`、`on_click`、`on_input`。
`<window>` 额外窗口属性见 [窗口](01_窗口/00-窗口选项.md)。

## CSS 子集

```css
:root { --bg: #12161e; --text: #e2e8f0; }

window {
    background-color: var(--bg);
    padding: 24px;
}

.card {
    background-color: #1e2530;
    border-radius: 12px;
    border: 1px solid #334155;
    padding: 20px;
    gap: 16px;
}
```

- 选择器：`tag`、`.class`、`#id`、复合（`tag.class#id`）、后代 `A B`、`*`
- 优先级：id(100) > class(10) > tag(1)，同优先级按源码顺序；内联 `style` 最高
- 变量：`:root { --name: value }` + `var(--name[, fallback])`
- 属性：`background-color` / `background`、`color`、`font-size`、`padding`（1–4 值）、
  `gap`、`flex-direction`（`row` / 默认 column）、`justify-content`（`start/center/end/space-between`）、
  `align-items`（`start/center/end`）、`width`、`height`、`border-radius`、`border` / `border-width` / `border-color`、
  `flex-grow`、`display`（`none`）、`text-align`
- 继承：`color`、`font-size`
- 布局：简化 flex（不换行、无 margin；`gap`、`flex-grow`、`justify`/`align` 可用）
- 解析器是 Nsoar 自己写的（`soar/css.nsr`），不是浏览器

## 内联样式与文件组织

- **内联样式**：节点可用 `style="..."` 直接写 CSS 声明（优先级最高，等价于浏览器 `style` 属性）：
  `<label style="color: #ff0000; font-size: 16px">hot</label>`。
- **整张样式表**：`soar.AppOptions{ style: appCss }` 的 `style` 本来就是普通字符串——
  小项目可直接写字面量，或用 `embed("app.css")` 在编译期把文件嵌成字符串（不额外引入运行时文件依赖）。
- **视图文件组织**：`view!` 写在普通 `.nsr` 文件里的 `view` 函数即可（如 `view.nsr`、`components/*.nsr`），
  不需要单独模板文件；`view` 就是返回 `soar.View<M>` / `soar.Node<M>` 的普通函数，可跨文件/跨包拆分与复用。

## 当前限制

文本换行、margin、`%`/`fr`、`:hover`/`:focus` 等伪类、`@media`、`{ if }` / `{ for }`
控制流、文本输入编辑尚未实现（后续文档在此继续补充）。
