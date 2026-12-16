---
title: json
---

JSON 解析与序列化。

```nsr
impt "json"
```

| 函数 | 说明 |
|---|---|
| `json.Parse(text) : (Value, bool)` | 解析 |
| `json.Stringify(v) : string` | 序列化 |

```nsr
val v, ok := json.Parse("{\"a\": 1}")
if ok
{
    fmt.Println(json.Stringify(v))
}
```

## `Value`

`Value` 是一个递归枚举：`Null` / `Bool` / `Num` / `Int` / `Uint` / `Str` / `Arr` / `Obj`。

| 函数 | 说明 |
|---|---|
| `json.AsInt(v) : (i64, bool)` | 取整数 |
| `json.AsFloat(v) : (f64, bool)` | 取浮点 |
| `json.AsStr(v) : (string, bool)` | 取字符串 |
| `json.IsNumber(v) : bool` | 是否数字 |
