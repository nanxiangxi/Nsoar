---
title: color
---

颜色库（标准库顶层包，**不依赖 GUI**）。

```nsr
impt "color"
```

`Color` 是 sRGB **非预乘**的 4 个 `u8`（`{ r g b a }`），纯值、无堆资源。

## 构造

| 函数 | 说明 |
|---|---|
| `color.Color.RGB(r, g, b)` / `RGBA(r, g, b, a)` | 分量 0–255（越界饱和） |
| `White()` / `Black()` / `Transparent()` / `Gray(v)` | 常用常量 / 灰度 |
| `FromU32(0xRRGGBB)` | 由整数构造（不透明） |
| `FromHSL(h, s, l)` / `FromHSLA(...)` | h 0–360，s/l 0–1（alpha 0–255） |
| `FromHSV(h, s, v)` / `FromHSVA(...)` | h 0–360，s/v 0–1 |
| 命名色 | `Red()` `Green()` `Blue()` `Yellow()` `Cyan()` `Magenta()` `Orange()` `Purple()` `Pink()` `Lime()` `Teal()` `Navy()` `Olive()` `Maroon()` `Silver()` `Gold()` |

## 查询 / 改分量

| 方法 | 说明 |
|---|---|
| `c.R()` / `G()` / `B()` / `A()` | 分量（`i64`） |
| `c.IsOpaque()` / `IsTransparent()` / `Equals(o)` | 判定 |
| `c.Distance(o)` | RGB 平方距离（最近色匹配） |
| `c.WithAlpha(a)` / `WithR(v)` / `WithG(v)` / `WithB(v)` | 改单个分量 |

## 混合

| 方法 | 说明 |
|---|---|
| `c.Blend(dst)` | source-over，目标可带 alpha（返回带 alpha） |
| `c.Over(dst)` | source-over 到不透明目标 |
| `c.Mix(other, t)` | 线性插值（t 0–1，含 alpha） |
| `c.Screen(dst)` / `Multiply(dst)` / `Overlay(dst)` | 混合模式（对不透明目标） |

## HSL / HSV

| 方法 | 说明 |
|---|---|
| `c.ToHSL()` | `(h 0–360, s 0–1, l 0–1)`（多返回值） |
| `c.ToHSV()` | `(h 0–360, s 0–1, v 0–1)` |
| `c.Lighten(a)` / `Darken(a)` | HSL 亮度 ±a |
| `c.Saturate(a)` / `Desaturate(a)` | HSL 饱和度 ±a |
| `c.Rotate(deg)` | 色相旋转（绕回 0–360） |

## 亮度 / 对比度（WCAG 2.x）

| 方法 | 说明 |
|---|---|
| `c.Luminance()` | 相对亮度 0.0–1.0 |
| `c.Contrast(other)` | 对比度 1.0–21.0 |

## 编码与解析

| 方法 | 说明 |
|---|---|
| `c.ToHex()` | `"#rrggbb"`（小写） |
| `c.ToRGBAHex()` | `"#rrggbbaa"` |
| `c.ToU32()` | `0xRRGGBBAA`（与 Canvas 的 RGBA8888 打包一致） |
| `color.ParseColor(s)` | `#rgb` / `#rrggbb` / `#rrggbbaa` / `rgb(r g b / a)` / `rgba(r,g,b,a)` / 命名色；无法解析 → 黑色 |

```nsr
impt "color"

val c := color.Color.RGB(255, 128, 0)
fmt.Println(c.ToHex())                              // #ff8000
fmt.Println(c.Lighten(0.2).ToHex())                 // #ffb366
val h, s, l := c.ToHSL()                            // 30, 1.0, 0.5
fmt.Println(c.Contrast(color.Color.White()))        // 2.52
fmt.Println(color.ParseColor("rgb(255 0 0 / 50%)").ToRGBAHex())  // #ff000080
```

## 与 soar 的关系

`soar`（GUI 库）把 `Color` 重新导出为 `soar.Color`（同一类型的别名）：
`impt "soar"` 后可直接写 `soar.Color.RGB(...)`。只做颜色计算的话 `impt "color"`
即可，不必引入 GUI 库。
