---
title: fmt
---

格式化输出。

```nsr
impt "fmt"
```

## 输出

| 函数 | 说明 |
|---|---|
| `fmt.Println(x)` | 打印并换行（`T: Display`） |
| `fmt.Print(x)` | 打印，不换行 |
| `fmt.ToString(x)` | 值 → 字符串 |
| `fmt.ToStringPrec(f64, prec)` | 按 `prec` 位有效数字格式化浮点（1–17） |

## 模板拼接

`Sprintf` 系列用 `{}` 占位：

```nsr
val s := fmt.Sprintf("n={}", 7)              // "n=7"
val s2 := fmt.Sprintf2("{} + {} = {}", 1, 2, 3)
```

`Sprintf` / `Sprintf2` … `Sprintf6` 支持 1–6 个参数。

## 进制

| 函数 | 说明 |
|---|---|
| `fmt.ToHex(n)` / `fmt.ToHexUpper(n)` | 十六进制 |
| `fmt.ToHexPad(n, width)` | 定宽十六进制 |
| `fmt.ToBin(n)` / `fmt.ToBinPad(n, width)` | 二进制 |
| `fmt.ToOct(n)` | 八进制 |
| `fmt.ToDecPad(n, width)` | 定宽十进制 |
