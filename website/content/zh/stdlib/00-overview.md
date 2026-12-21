---
title: 标准库
---

Nsoar 标准库随编译器分发，共 34 个包（含 `soar/css` 子包），用 `impt` 导入：

```nsr
impt "fmt"
impt "os"
impt "json"
```

## 常用包

| 包 | 说明 |
|---|---|
| [fmt](fmt.html) | 格式化输出：`Println` / `Print` / `ToString` / `Sprintf` |
| [strlib](strlib.html) | 字符串：`Split` / `Trim` / `SubStr` / `Index` / `Replace` / `Contains` |
| [os](os.html) | 文件、目录、环境变量、进程 |
| [io](io.html) | 标准输入输出与文件读写辅助 |
| [json](json.html) | JSON 解析与序列化 |
| [sort](sort.html) | 排序 |
| [slices](slices.html) | 切片辅助：`Contains` / `Index` / `Min` / `Max` / `Reverse` |
| [soar](soar/00_快速开始/00-概述.html) | **自绘 GUI 框架**（view! + CSS 子集 + WindowSpec）→ [子文档](soar/00-overview.html) |
| [math](math.html) | 数学函数 |
| [time](time.html) | 时间与日期 |
| [net](net.html) | TCP / UDP |
| [http](http.html) | HTTP 客户端与服务端 |
| [sync](sync.html) | 并发同步：`Mutex` / `Atomic` / `WaitGroup` / `Semaphore` |
| [color](color.html) | 颜色：RGB/RGBA、HSL/HSV、hex 解析、亮度对比度、混合 |
| [geom](geom.html) | 几何：`Point` / `Size` / `Rect` / `Insets`、`RectOf` / `Intersect` |
| [font](font.html) | 字体：内置 8×8 点阵 + CJK 字形表、度量（`TextCells` / `GlyphRow`） |
| [image](image.html) | 位图：`Image`（RGBA8888）`New` / `Fill` / `Set` / `Get` |

## 其他包

| 包 | 说明 |
|---|---|
| `base64` | Base64 编解码 |
| `big` | 任意精度整数 |
| `builtins` | 内建辅助 |
| `collections` | 集合辅助 |
| `compress` | 压缩 |
| `crypto` | 加密原语 |
| `flag` | 命令行参数 |
| `hash` | 摘要 |
| `hex` | 十六进制 |
| `log` | 日志 |
| `mime` | MIME |
| `rand` | 随机数 |
| `regexp` | 正则 |
| `testing` | 测试辅助 |
| `tls` | TLS |
| `url` | URL |

## 导入与位置

- 标准库导入无需在 `nsoar.mod` 声明；
- 包位于 `Nsoar/pkg/std/<包>/<版本>/`；
- `nsoar std` 重新编译标准库与运行时（见 [工具链](../guide/04_工具链/01-tooling.html)）。
