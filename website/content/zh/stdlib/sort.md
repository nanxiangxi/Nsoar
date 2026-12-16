---
title: sort
---

排序。

```nsr
impt "sort"
```

| 函数 | 说明 |
|---|---|
| `sort.Ints(arr) : []i64` | 整数升序 |
| `sort.Floats(arr) : []f64` | 浮点升序 |
| `sort.Strings(arr) : []string` | 字符串升序 |
| `sort.SearchInts(arr, target) : i64` | 二分查找 |

```nsr
val xs := sort.Strings(["b", "a", "c"])
```
