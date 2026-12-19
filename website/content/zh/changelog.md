---
title: 更新记录
layout: page
---

## 开发中（0.1.0-dev）

**C 互操作（FFI）：无 `unsafe`、无指针的 FFI**

- **`extern type NAME`**：不透明外部句柄（`FILE*` / `sqlite3*` …）。移动类型；一个机器字，
  不可解引用/算术/转整数；可持有、`==`/`!=`、传回 extern fn、存字段/容器、赋 `nil`。
  形参默认**借用**，写 `take` 才**消耗**；离开作用域未消耗 → 编译错误（容器/字段里的
  句柄同样检查）。
- **`cstr`**：C `char*` 回程类型（`extern fn getenv(...) : cstr`）→ `.toString()` 复制成
  string、`== nil`、`.isNull()`。
- **`[]u8` 缓冲入参**：密集字节数组，按数据段指针传 C（只允许入参，返回拒绝；实参须 `val mut`）。
- **C 回调**：`extern fn` 形参写函数类型 `fn(...) : T` → 具名顶层函数取代码地址传
  （闭包/挂起函数拒绝；签名限纯标量）。
- **`out` 出参**：`extern fn open_db(out db DB) : i32`（C 侧 `T**`）→ 传实参变量槽地址，
  C 写完变量就有值。
- **`extern struct NAME { ... }`**：C 布局结构体（字段限 8 字节槽标量 / extern type /
  嵌套 extern struct），按指针跨边界；可自引用；不能作返回类型。
- **`nsoar.mod [link] libs = [...]`**：绑定包声明要链的 C 库，用户零配置。
- 第三方/内部包也能写 `extern` 绑定（`extern type`/`extern struct`/`extern fn`/`[link]`）。
- 新增 21 个符合性用例 `extern/21..41`；文档：[C 互操作（FFI）](guide/02_语法/17-ffi.html)、[工具链 §2.3](guide/04_工具链/01-tooling.html)、[包与模块 §5](guide/02_语法/16-packages.html)。
- 修复：`--extra-obj` 的 `.c` 内容未进增量缓存指纹；嵌套值结构体零值 S8 误报；
  `extern fn` 返回函数指针被当闭包调用；第三方包 `extern type` 未登记。

**soar GUI 标准库（自绘、跨平台）**

- 新增 `soar` 标准库：`view!` 视图语法（解析期展开为 `soar.View<M>`/`soar.Node<M>`）、
  CSS 子集样式引擎（`css.nsr`，Nsoar 自实现）、`App` 驱动（`Frame<M>` 布局/绘制/命中 → `[]Msg`）。
- 窗口声明：`WindowSpec`（`title/width/height/x/y/always_on_top/frameless/resizable/hidden/
  min_width/min_height/max_width/max_height`）+ `view!` 的 `<window>` 属性；有头（系统默认装饰窗）/
  无头（无边框、自绘标题栏与关闭按钮）；先声明窗口、创建后再绘制内容。
- 平台层只保留最小 C（`rt_soar.inc`：Win32/X11 窗口、事件泵、位图提交、窗口拖动原语）。
- 窗口选项与 API 补全：`centered` / `start_maximized` / `start_minimized` / `transparent` / 最小最大尺寸；
  `WindowState`、生命周期事件（`Activate` / `Deactivate` / `Resized` / `Close`）、
  `SetPos/SetSize/Fullscreen/UnFullscreen/Center/SetTopmost/SetResizable/Minimize/Maximize/Restore/Focus/Show/Hide/SetTransparent`。
- 文本：按码点驱动 + CJK 16×16 字形表（`font_cjk.bin`，3755 常用汉字）→ 中文可显示；
  文本输入事件（`TextInput` / `Backspace` / `Enter` / `Escape`）。
- CSS 颜色：CSS Color 4 语法（`rgb(r g b / a)`、百分比 alpha）+ alpha 合成（`Color.Blend`、`Canvas.SetPixel` 写回 alpha）。
- **透明窗口**：`transparent: true` → Win32 `WS_EX_LAYERED | WS_EX_TOOLWINDOW` + 预乘 alpha
  `UpdateLayeredWindow`；`rgb(255 255 255 / 0)` 不再显示为纯黑（修 `present` 未把 DIB 选进内存 DC 导致全黑）。
- **原生层跨平台**：平台层按后端拆分 `src/runtime/csrc/data/rt_soar_*.inc`
  （`rt_soar.inc` 只留契约 + 按平台 `#include`）：
  **Windows（Win32）· Linux（X11，dlopen libX11）· macOS（Cocoa via objc runtime，纯 C）·
  iOS / Android / HarmonyOS（宿主注入表面 `nsoar_soar_surface_*`）**。
  X11 后端补齐无头（Motif hints）、透明（32 位 ARGB visual + 预乘 alpha）、
  EWMH 最大化/全屏/拖动、最小最大尺寸、居中、FocusIn/Out → Activate/Deactivate、滚轮。
- **Win32 平台层迁到纯 Nsoar**：`soar/1.0.0/platform_win.nsr`（`//build: windows`）用 `extern fn`
  直接绑 Win32 API（`RegisterClassW` / `CreateWindowExW` / `PeekMessageW` / `UpdateLayeredWindow` /
  `CreateDIBSection` 等），窗口表 / 事件环 / 消息翻译 / 帧提交全用 Nsoar 写；`platform_win_bind.nsr`
  把 `__soar_*` 平台原语以 `linkname` 挂到 `nsoar_soar_*` 符号（`window.nsr` 调用点零改动）。
  `platform.nsr`（C 后端 intrinsic 声明）加 `//build: !windows`；**删除 `rt_soar_win32.inc`（641 行 C）**。
- 文档：[soar GUI 标准库](stdlib/soar/00-overview.html)（窗口 / view! 与 CSS / App 驱动 子文档）。
- **`view!` 控制流**：`{ if cond { … } else { … } }`（含 `else if` 链）与 `{ for x in xs { … } }`
  （含 `for i, x in xs`）——解析期展开为局部 `[]Node<M>` 收集器 + push；与 `{expr}` 插值共存。
- **审计修复**（4 视角代码审计）：`PollEvent` 补事件码 10/11/12（Backspace/Enter/Escape 此前全丢且
  会提前中止 `Input.Pump`）；`App.BeginFrame` 跟进窗口缩放（画布/布局/命中随客户区尺寸变化）；
  CSS `var()` 支持多值/递归/自引用回退（此前只解析第一个、用值串里第一个 `)` 截断）；
  `hidden` = `display:none`；`disabled` 不触发点击；`display:none` 子节点不占 gap；`text-align` 继承；
  `<window>` 的 `resizable` 默认 true 不再被覆盖、补 `centered`/`start_maximized`/`start_minimized`、
  `x={0}`/`y={0}` 可表达；Win32 全屏位不再被 `WM_SIZE` 冲掉（`UnFullscreen` 可用了）。

**工具链**

- **增量编译（内容指纹缓存）**：`nsoar build` / `nsoar run` 按「源文件内容 + nsoar.mod/lock +
  标准库 + 编译选项 + 编译器」指纹缓存产物；命中直接复用（冷构建 ~96s → 0.03s）。
  缓存目录 `%LOCALAPPDATA%\nsoar\incremental`（`NSOAR_CACHE_DIR` 可覆盖），`NSOAR_NO_CACHE=1` 关闭，
  `--log` 自动绕过；任何异常回退全量编译。文档：[工具链 §3.1](guide/04_工具链/01-tooling.html)。

**编译器修复**

- **mut 形参逃逸分析**：`mut` 是借用——被调方只原地读写（不整体存出）时调用点不再插入
  晋升克隆，消除 `soar.Frame(app, …)` 每帧 614KB 泄漏（2000 帧 94MB → 21MB）。
- 内联值结构体字段被**覆盖赋值**时改用 `emitReleaseDesc`（此前 `emitDropDesc` 会把宿主本体当
  独立静态对象释放 → `App.win = win.clone()` 后 App 全变 0）。
- 递归泛型结构体特化（`Node<M>` 含 `children []Node<M>`）先登记占位表，避免栈溢出。
- 跨包泛型调用形参短名与实参规范名按末尾段比较（`View<M>` ↔ `soar.View<Msg>`）。
- `[]u8` 等窄标量数组克隆步长（DescScalar1/2/4 宽度）；字段链纯值结构体实参改用栈复制，消除每次调用泄漏。
- `embed` 相对路径按**声明该 embed 的文件**解析（导入包里的 `embed("font_cjk.bin")` 此前找不到文件）。
- **值位置 `if` 的两处修复**：① 分支 `y>` 产出**分支内局部变量**（如 `val mut out []T = []` 后 `y> out`）
  此前报「y> 的值必须有确定的非 void 类型」——分支 y> 检查现移进分支作用域内做（与 match 同规则），
  并把统一类型回填到 `IfStmt.ValueType` 供翻译层用；② 分支退出时 `region.release` 会把 `y>`
  产出的容器体一起回收（外层拿到悬垂句柄）——值位置 `if` 分支换成 `region.transfer` 移交尾段（同 try_scope）。
- **`[]Box<i64>{}` / `[]soar.Node<Msg>{}` 解析**：空数组字面量的类型提示之前只认简单类型名
  （`peekIs('{')`），泛型/包限定的类型名会被当成普通空数组 → 报「空数组字面量必须提供元素类型」。

## v0.0.1 — 2026-12-16

首个公开发布版本。

**语言**

- 值声明 `val` / `val mut`，类型推断与显式标注
- 函数、多返回值、`defer`、函数值
- `if` / `for`（条件、无限、三段式、for-in）/ `switch` / `match`
- 数组 `[]T`、定长数组 `[N]T`、`Map`、结构体、枚举（含带载荷 + 穷尽 `match`）
- 错误处理：`!T` 错误组与 `!>` 强制处理（传播 / 就地处理）
- 泛型与接口约束（`<T: Display>`），编译期单态化
- 并发（ESC）：`scope` / `try_scope` / `spawn` / `Task<T>` / `Chan<T>` / `select`
- 内存：区域（region）+ 句柄模型；编译期安全与泄漏闭合证明；无 `unsafe`

**标准库**

- 28 个包：`fmt` / `strlib` / `os` / `io` / `json` / `net` / `http` / `tls` / `crypto` /
  `hash` / `hex` / `base64` / `compress` / `sort` / `slices` / `collections` / `math` /
  `big` / `time` / `rand` / `url` / `mime` / `regexp` / `flag` / `log` / `sync` /
  `testing` / `builtins`

**工具链**

- `nsoar build / run / test / std / mod / fmt / env / doctor / lsp`
- 交叉编译（`--target`）与多平台目标
- 编译期静态检查：S5 越界证明、S7 区域安全、S8 泄漏闭合
- 发布压缩包含编译器（`bin/`）、标准库源码（`pkg/std/`）与预编译运行时（`lib/runtime/<triple>/`）；运行时源码也内嵌在编译器内作为回退。不包含 LLVM 工具链，构建需本机 clang / lld / llvm-ar

**文档**

- 官网与文档站上线（本站在 Nsoar 自举生成器上生成）
- 语言文档：基础、函数、控制流、数据、错误处理、内存、并发、泛型、标准库、工具链、包与模块
