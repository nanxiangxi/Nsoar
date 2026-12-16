---
title: slices
---

切片辅助函数。

```nsr
impt "slices"
```

| 函数 | 说明 |
|---|---|
| `slices.Contains(arr, v)` | 是否包含 |
| `slices.Index(arr, v) : i64` | 首次下标（未找到 -1） |
| `slices.Min(arr)` / `slices.Max(arr)` | 最小 / 最大 |
| `slices.Sum(arr)` | 求和 |
| `slices.Reverse(arr)` | 反转 |
| `slices.Equal(a, b)` | 相等比较 |
| `slices.Fill(n, v)` | 填充数组 |
| `slices.Range(start, end) : []i64` | 生成 `[start, end)` 的数组 |
