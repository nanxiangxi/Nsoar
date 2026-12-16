---
title: io
---

标准输入输出。

```nsr
impt "io"
```

| 函数 | 说明 |
|---|---|
| `io.ReadLine() : string` | 读一行 |
| `io.ReadInt() : i64` | 读一个整数 |
| `io.ReadFloat() : f64` | 读一个浮点数 |
| `io.ReadAll() : string` | 读到 EOF |
| `io.ReadFull(f, n) : (string, bool)` | 从文件读 n 字节 |
| `io.WriteAll(f, data) : bool` | 写文件 |
| `io.Copy(dst, src) : i64` | 复制 |

`File` 表示已打开的文件句柄。
