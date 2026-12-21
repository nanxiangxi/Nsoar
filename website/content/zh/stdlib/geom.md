---
title: geom
---

几何库（标准库顶层包，**不依赖 GUI**）。

```nsr
impt "geom"
```

| 类型 | 字段 | 方法 |
|---|---|---|
| `Point` | `x` / `y`（`f64`） | — |
| `Size` | `w` / `h` | — |
| `Rect` | `x` / `y` / `w` / `h` | `Right()` / `Bottom()` / `CenterX()` / `CenterY()` / `Contains(px, py)` / `Offset(dx, dy)` / `Inset(ins)` |
| `Insets` | `left` / `top` / `right` / `bottom` | — |

| 函数 | 说明 |
|---|---|
| `geom.RectOf(x, y, w, h)` | 构造矩形 |
| `geom.Intersect(a, b)` | 两矩形交集（无交集时宽高为 0） |

```nsr
val r := geom.Rect { x: 0.0, y: 0.0, w: 10.0, h: 5.0 }
fmt.Println(fmt.ToString(i64(r.Right())))        // 10
if r.Contains(5.0, 2.5)
{
    fmt.Println("in")
}
```

- `soar`（GUI 库）重新导出为 `soar.Rect` / `soar.Size` / `soar.Point` / `soar.Insets`（同一类型）。
- 坐标单位为逻辑像素（`f64`）。
