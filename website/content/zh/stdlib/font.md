---
title: font
---

字体库（标准库顶层包，**不依赖 GUI**）：内置 8×8 ASCII 点阵字体 + CJK 16×16 字形表。

```nsr
impt "font"
```

| API | 说明 |
|---|---|
| `font.Font { pixelSize }` / `font.BuiltinFont()` | 字体句柄（内置 8px）；`f.LineHeight()` |
| `font.TextCells(text) : i64` | 文本占多少个 8px 格（全角 2 格） |
| `font.TextHasWide(text) : bool` | 文本里是否含全角（影响行高 8 → 16） |
| `font.GlyphRow(cp, row) : i64` | 8×8 位图第 `row` 行（`bit0` = 最左列） |
| `font.GlyphWide(cp) : bool` / `font.CodepointWide(cp)` | 该码点是否全角 |
| `font.CjkIndex(cp) : i64` | CJK 字形表二分查找（未找到 −1） |
| `font.CjkRow(cp, row) : i64` | CJK 16×16 字形行（低字节左半 8 列，高字节右半） |

```nsr
fmt.Println(fmt.ToString(font.TextCells("abc")))   // 3
fmt.Println(fmt.ToString(font.TextCells("中")))    // 2
fmt.Println(fmt.ToString(font.GlyphRow(65, 0)))    // 'A' 的第一行位图
```

- `soar`（GUI 库）重新导出同一批名字（`soar.Font` / `soar.TextCells` / `soar.GlyphRow` …）。
- CJK 字形数据以 `embed("font_cjk.bin")` 编进二进制（`.rodata`）。
- 未知码点返回占位「豆腐块」字形（保证布局宽度正确、肉眼可见）。
