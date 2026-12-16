---
title: math
---

数学函数。

```nsr
impt "math"
```

| 函数 | 说明 |
|---|---|
| `math.Abs(x : i64)` / `math.Min(a, b)` / `math.Max(a, b)` | 整数绝对值 / 最小 / 最大 |
| `math.Pow(base, exp)` / `math.Sqrt(x)` | 幂 / 平方根 |
| `math.Floor` / `math.Ceil` / `math.Round` / `math.Trunc` | 取整 |
| `math.Clamp(x, lo, hi)` | 区间夹取 |
| `math.NaN()` / `math.Inf(sign)` / `math.IsNaN(x)` / `math.IsInf(x)` | 特殊浮点值 |
| `math.Float64bits(x)` / `math.Float64frombits(bits)` | 位级转换 |
