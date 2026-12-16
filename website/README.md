# Nsoar 网站

Nsoar 官网与文档站。**生成器用 Nsoar 自己写**（`website/gen/`），不是 mdBook/MkDocs。

## 技术选型：自举生成器

- **吃自己的狗粮**：真实程序（Markdown→HTML、目录扫描、i18n、搜索索引）持续
  压测语言本身。D438/D439/D440/D441 就是写它时发现并修复的；
- 零外部依赖：只要有 Nsoar 编译器；
- 完全可控的 HTML/CSS/JS。

## 目录结构

```text
website/
  site.conf         # 站点配置：name / default_lang / langs / lang_label.* / announcement / nav / github
  content/          # 站点内容（每种语言一个子目录；**全部文档都在这里**）
    zh/index.md  download.md  changelog.md  guide/（01_基础/ 02_语法/ 03_进阶/ 04_工具链/）  stdlib/
    en/index.md  download.md  changelog.md  guide/00-quickstart.md
  gen/              # 生成器（Nsoar 源码）
    md.nsr          # Markdown → HTML
    site.nsr        # 配置 / front matter / 多语言扫描 / 路径工具 / i18n 文案
    main.nsr        # 编排：每语言生成 → 页面/导航/搜索/统计 → 根跳转
    nsoar.mod
  style.css         # 站点样式（设计令牌 / 亮暗色）
  search.js         # 客户端搜索
  theme.js          # 暗色切换 + 侧栏当前页高亮
  highlight.js      # 语法高亮（language-nsr）
  dist/             # 构建产物（不提交，.gitignore）
  logo.svg / logo-square.svg / logo-dark.svg
```

## 构建

```bash
bash website/build.sh
```

流水线：

1. `website/content/` → 临时 staging 目录（每语言一个子目录）；
2. `nsoar run website/gen -- <staging> <staging>/_out`；
3. `dist/` ← 生成结果。

> 站点文档**全部**在 `website/content/` 下（首页、下载、指南、标准库）。

**产物结构**：`dist/<lang>/...`（`index.html`、各页）、
`dist/index.html`（跳转到默认语言）、`dist/search-index-<lang>.js`、
共享的 `style.css` 等静态资源。

> 为什么要先复制到 ASCII 临时目录：Windows 下进程参数是 ANSI(GBK)，Nsoar 的
> `os.Arg` 拿中文路径会乱码（`os.IsDir` 失败）。

## 内容写法

### 多语言

`site.conf` 决定语言列表；`content/<lang>/` 即该语言站点根（生成到 `dist/<lang>/`）。
`site.conf` 其他键：`announcement`（顶部公告条）、`nav`（顶栏导航，`标签|路径` 逗号分隔）、
`github`（顶栏 GitHub 图标链接）。
页面顶部可切换语言：同路径页面存在则直达，否则落到该语言首页。

### 文档分区（独立侧栏）

页面的**顶层目录**就是它的文档分区（`PageSections`）：`guide/` 与 `stdlib/` 各自一套侧栏。

- 侧栏只列当前分区的页面；分区内按子目录分组，组标题取子目录名（`01_基础` → 基础）；
  直接放在分区根目录的页面不分一组；
- 上一页 / 下一页只在分区内串联，不跨分区（指南内按 基础 → 语法 → 进阶 → 工具链 顺序串联）；
- 新增分区 = 在 `content/<lang>/` 下新建顶层目录放 `.md`；分区内新增分组 = 建子目录；
- 独立页（`layout: home` / `page`）不进任何侧栏与分页。

### front matter（可选）

```markdown
---
title: 下载与安装
draft: false
---
```

- `title`：侧栏/`<title>` 使用的标题（缺省取正文首个 `# `）
- `draft: true`：不生成、不进导航

### Markdown 支持

标题、段落、代码块（`` ``` ``，含语言标签）、无序/有序列表（含**续行**）、表格、
行内代码、**粗体**、*斜体*、`[链接](url)`、引用块（`>`）、原始 HTML 块（行首 `<` 原样透传）。

### 界面文案 i18n

`site.nsr` 的 `UiText(lang, key)`：搜索框占位、主题按钮、目录标题、上下页、
统计、页脚、<html lang=""> 等。新增语言可在 `site.conf` 加 `lang_label.<code>` 并补 `UiText` 分支。

## 站点文档结构（website/content/zh）

| 路径 | 内容 |
|---|---|
| `index.md` | 首页 |
| `download.md` | 下载与安装 |
| `guide/01_基础/` | 快速开始：一篇以 `wcount`（词频统计工具）贯穿的实战教程（创建项目 → 读文本 → Map 计数 → 函数/结构体/错误 → 并发 → 测试与构建） |
| `guide/02_语法/` | 指南 · 语法：值、类型、书写规则、运算符、函数、if、for、switch、数组、Map、结构体、枚举、错误处理、泛型、接口、包与模块 |
| `guide/03_进阶/` | 指南 · 进阶：内存管理、并发（ESC）、闭包（长文详解） |
| `guide/04_工具链/` | 指南 · 工具链：命令行、测试、构建选项、交叉编译 |
| `stdlib/` | 标准库：总览 + fmt / strlib / os / io / json / sort / slices / math / time / net / http / sync |

> 面向用户的文档是**重写版**（按官网习惯组织）。
> 顶栏只有「指南 / 标准库」两个文档入口：指南 = 入门 + 语法 + 进阶 + 工具链（一个学习路径），
> 标准库单独成区。侧栏的分组来自指南下的子目录（`01_基础` → 基础 …）。

## 生成器里的写法约定（写代码时必读）

1. **函数返回的字符串先绑 `val` 再使用**——直接作实参会被 S7 报临时泄漏。
2. **数组遍历用 `for-in`**；下标访问需要显式守卫（`if i >= 0 { if i < xs.len() { … } }`）。
3. **文件系统路径用本地编码**（`os.ListDir` 返回值），**HTML 里写 UTF-8**
   （`os.LocalToUtf8`）——D440。
4. 空容器要写类型（`val xs []string = []`）；map 声明 `val m map[string]i64 = {}`。
