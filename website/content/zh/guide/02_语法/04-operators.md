---
title: 运算符
---

## 1. 算术

```nsr
val sum := 1 + 2          // + - * / %
val neg := -sum           // 取负
```

## 2. 比较

```nsr
val cmp := 1 < 2          // < <= > >= == !=
```

比较的结果是 `bool`。

## 3. 逻辑

```nsr
val both := true && false  // && || !
```

`&&`、`||`、`!` 操作 `bool`。

## 4. 位运算

```nsr
val mask := 1 & 3 | 4 ^ 2  // & | ^ ~ << >>
```

位运算与移位用于整数。

## 5. 字符串拼接

```nsr
val s := "Hello, " + "Nsoar"
val same := "a" == "a"
```

- `+` 拼接两个字符串（两侧都不被消费）；
- 字符串也可以用 `==`、`!=` 比较。

下一章：[函数](05-functions.html)。
