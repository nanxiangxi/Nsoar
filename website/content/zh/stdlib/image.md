---
title: image
---

位图库（标准库顶层包，**不依赖 GUI**）：RGBA8888，行优先。

```nsr
impt "image"
impt "color"
```

| 类型 | 字段 | 方法 |
|---|---|---|
| `Image` | `width` / `height`（`i64`）、`pixels []u8` | `New(w, h)` / `Fill(c)` / `Set(x, y, c)` / `Get(x, y) : Color` |

```nsr
val mut img := image.Image.New(64, 64)
img.Fill(color.Color.RGB(18, 22, 30))
img.Set(1, 2, color.Color.White())
fmt.Println(img.Get(1, 2).ToHex())     // #ffffff
```

- `Set` 做 source-over 混合（`color.Color.Over`）；越界坐标被忽略。
- `soar`（GUI 库）重新导出为 `soar.Image`（同一类型）；`soar.Canvas` 也用它（帧缓冲）。
