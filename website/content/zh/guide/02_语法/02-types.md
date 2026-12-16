---
title: 类型
---

Nsoar 的基础类型很少：整数、浮点、布尔、字符串。值的类型多数时候能从字面量直接推断出来。

## 1. 整数

```nsr
val n := 42              // i64
```

整数字面量默认是 `i64`。需要别的宽度时显式标注：`i8` `i16` `i32` `i64` `i128`（有符号）、`u8` `u16` `u32` `u64` `u128`（无符号）。

```nsr
val small i8 = 1
```

## 2. 浮点

```nsr
val pi := 3.14           // f64
val half f32 = 0.5
```

浮点有 `f32` 和 `f64`，字面量默认是 `f64`。

## 3. 布尔

```nsr
val ok := true
```

`bool` 只有两个值：`true`、`false`。

## 4. 字符串

```nsr
val name := "Nsoar"
val greeting := "Hello, " + "Nsoar"   // + 拼接
val n := name.len()                    // 字节长度
```

字符串是 `string`，UTF-8 编码，不可变；`len()` 返回**字节数**。更丰富的操作在标准库 `strlib`。

## 5. 类型标注

类型通常由右侧推断（`:=`）；也可以显式写出来——类型写在名字后面，空格分隔：

```nsr
val n i64 = 1
val ok bool = true
```

规则见 [值](01-values.html)。

下一章：[书写规则](03-layout.html)。
