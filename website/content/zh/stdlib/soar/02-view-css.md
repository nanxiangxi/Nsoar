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
| `{ if cond { … } else { … } }` | **条件子节点**（else 可省；支持 `else if` 链） |
| `{ for x in xs { … } }` | **循环子节点**（逐元素产出一组节点；也支持 `for i, x in xs`） |
| `<Window …>`（首字母大写） | 组件：`Component<M>(ComponentProps{…}, children)` |
| `on_click={Msg.Inc}` | 点击 → 产生 `Msg`（`Frame` 返回数组） |
| `on_input={Msg.SetName}` | 输入变化 → `Msg.SetName(text)`（等价闭包 `fn(s string) : M { r> Msg.SetName(s) }`） |

通用属性：`id`、`class`、`style`、`title`、`name`、`value`、`placeholder`、
`width`、`height`、`checked`、`disabled`、`hidden`、`on_click`、`on_input`。
`<window>` 额外窗口属性见 [窗口选项](01_窗口/01-窗口选项.md)。

### 控制流：`{ if }` / `{ for }`

```nsr
view! {
    <div class="list">
        { if self.show_empty {
            <label class="empty">Nothing here</label>
        } }
        { if self.count > 5 {
            <label class="many">many</label>
        } else if self.count > 0 {
            <label class="some">some</label>
        } else {
            <label class="none">none</label>
        } }
        { for item in self.items {
            <row class="item">
                <label>{item.name}</label>
            </row>
        } }
    </div>
}
```

规则（都是**解析期展开**，生成的仍是 `soar.Node<M>` 数组，无额外运行时开销）：

- 可作为**子节点**，也能直接放在 `view!` 顶层（顶层就是 `View<M>.nodes`，条件/循环给出若干根节点）。
- `{ if cond { … } }` 不带 `else` 等价 `else {}`（条件假时产出 0 个子节点）。
- 条件/遍历源是**普通 Nsoar 表达式**（可调用函数、方法、`self.field`）。
- `for` 只支持 for-in（`for x in xs` 或 `for i, x in xs`）；遍历源必须是数组/Map/字符串。
- 分支/循环体内写普通 `view!` 子节点（元素、文本、`{expr}`、嵌套 `{ if }` / `{ for }` 都行）。
- 相邻文本/插值仍合并为一个 `#text` 节点（与无控制流时一致）。
- 展开形态（便于读 IR）：整个子节点列表变成一个局部 `[]Node<M>` 收集器 + `push` 语句
  （`if true { val mut __vp []Node<M> = []; __vp.push(…); if cond { … }; for …; y> __vp }`），
  这样 S8 泄漏闭合证明（容器归宿）能过。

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

## 在 UI 里调用 Nsoar 函数

`view!` 里的 `{…}` 和属性 `={…}` 都是**普通 Nsoar 表达式**，可以调用任意函数：

```nsr
<label>Count: {fmt.ToString(self.count)}</label>
<label>{self.summary()}</label>
<button on_click={Msg.Pick(self.count)}>pick</button>
<input on_input={fn(s string) : Msg { r> Msg.SetName(s) }}/>
```

- `{expr}`：字符串插值（调用函数 / 方法 / 运算）
- `on_click={expr}`：任意 `M` 类型的表达式（可为带载荷构造 `Msg.Pick(...)`）
- `on_input={Msg.SetName}`：枚举构造器简写 → 自动展开为闭包；也可直接写 `fn(s string) : M { … }`
- 组件：普通泛型函数 `fn Comp<M>(props CompProps, children []Node<M>) : Node<M>`，内部随意调用 Nsoar 代码

## 内置样式与工具类（无需 CSS 文件）

`App` 启动时自动把 `soar.DefaultCSS()` 放在用户样式**之前**（同优先级用户样式覆盖内置），
所以不写任何 CSS 也能直接用：

| 类 / 标签 | 作用 |
|---|---|
| `window` | 深色背景 + 内边距 + 默认文字色 |
| `.row` / `.col` | 横向 / 纵向 flex |
| `.gap-4/8/12/16`、`.p-4/8/12/16` | 间距 / 内边距 |
| `.card` | 圆角面板 |
| `button` / `button.primary` | 按钮 / 主按钮 |
| `.text-sm/md/lg`、`.muted` | 字号 / 次要文字色 |
| `.items-center`、`.justify-center`、`.center` | 对齐 |

```nsr
view! {
    <window title="Demo" width={480} height={320} frameless={true}>
        <div class="col gap-8 p-16">
            <label class="text-lg">Title</label>
            <row class="gap-8 items-center">
                <button class="primary" on_click={Msg.Inc}>+1</button>
                <label class="muted">hint</label>
            </row>
        </div>
    </window>
}
```

## 隔离与复用

- 用户样式与组件一起打包进标准库/用户模块，`class` 只是当前样式表里的选择器（无全局污染）；
- 推荐组件样式用统一前缀（如 `.soar-card` / `.myapp-title`）避免冲突；
- `style="…"` 内联 > class 规则（按优先级/顺序）> `DefaultCSS()` 内置；
- 视图/组件可拆到独立 `.nsr` 文件或包中复用（`view.nsr` / `components/*.nsr`）。

## 内联样式与文件组织

- **内联样式**：节点可用 `style="..."` 直接写 CSS 声明（优先级最高，等价于浏览器 `style` 属性）：
  `<label style="color: #ff0000; font-size: 16px">hot</label>`。
- **整张样式表**：`soar.AppOptions{ style: appCss }` 的 `style` 本来就是普通字符串——
  小项目可直接写字面量，或用 `embed("app.css")` 在编译期把文件嵌成字符串（不额外引入运行时文件依赖）。
- **视图文件组织**：`view!` 写在普通 `.nsr` 文件里的 `view` 函数即可（如 `view.nsr`、`components/*.nsr`），
  不需要单独模板文件；`view` 就是返回 `soar.View<M>` / `soar.Node<M>` 的普通函数，可跨文件/跨包拆分与复用。

## 视图纯度与事件约定

- **视图是纯函数**：`view!` 里的 `{…}` / 属性表达式只允许纯表达式（可调用纯函数/方法，如 `{fmt.ToString(x)}`）。
  赋值/语句块等会被**编译期拒绝**：`view! 中不允许赋值（请在 update 里修改状态）`。
- **事件只发消息**：`on_click={expr}` 必须是 `M` 类型表达式（枚举构造，可带载荷）；`on_input` 接受构造器简写或单表达式闭包。
  状态变更集中在 `update(mut state, msg)`（Elm 式），UI 不直接改 Model。
- **组件是封装边界**：`fn Comp<M>(props CompProps, children []Node<M>) : Node<M>`；外部传 data props + 回调（`fn(T) : M`），
  内部随意写 Nsoar 逻辑；对外仍只产生 `Msg`。
- **不用字符串事件**：事件/回调全是编译期类型化的 Nsoar 表达式（没有 H5 的 `onclick="foo()"` 运行时解析），
  保留静态检查、IDE 补全与重构能力。

## 当前限制

文本换行、margin、`%`/`fr`、`:hover`/`:focus` 等伪类、`@media`、`{ if }` / `{ for }`
控制流、文本输入编辑尚未实现（后续文档在此继续补充）。
