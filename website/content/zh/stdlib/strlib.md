---
title: strlib
---

字符串操作。

```nsr
impt "strlib"
```

## 长度与取字符

| 函数 | 说明 |
|---|---|
| `strlib.Len(s)` | 字节长度 |
| `strlib.At(s, i)` | 第 `i` 字节处的字符（单字符串） |
| `strlib.ByteAt(s, i)` | 第 `i` 字节的数值（0–255） |
| `strlib.SubStr(s, start, len)` | 子串 |
| `strlib.RuneCount(s)` / `strlib.RuneAt(s, i)` | 按字符（rune）计数 / 取字符 |

## 查找与判断

`Index` / `LastIndex` / `IndexByte` / `LastIndexByte` / `IndexRune`、`Contains` / `ContainsAny` / `ContainsRune`、`StartsWith` / `EndsWith`、`Equal` / `Compare`、`Count` / `CountRune`

## 切割与拼接

| 函数 | 说明 |
|---|---|
| `strlib.Split(s, sep)` | 按分隔符切分 → `[]string` |
| `strlib.SplitN(s, sep, n)` / `SplitAfter` / `SplitAfterN` | 限制段数 / 保留分隔符 |
| `strlib.Fields(s)` | 按空白切分 |
| `strlib.Join(parts, sep)` | 拼接成字符串 |

## 修改与转换

| 函数 | 说明 |
|---|---|
| `strlib.Trim` / `TrimSpace` / `TrimPrefix` / `TrimSuffix` / `TrimLeft` / `TrimRight` | 去空白 / 去前后缀 |
| `strlib.ToLower` / `ToUpper` / `ToUpperFirst` / `ToLowerFirst` | 大小写 |
| `strlib.Replace` / `ReplaceAll` / `ReplaceFirst` | 替换 |
| `strlib.Repeat(s, n)` | 重复 |
| `strlib.ReverseRunes(s)` | 反转 |
| `strlib.ToInt(s)` / `ToFloat(s)` | 解析数字 |
| `strlib.NewBuilder()` | 字符串构建器 |
