---
title: Map
---

Map 是「键 → 值」的字典，类型写作 `map[K]V`（`K` 键类型，`V` 值类型）。

## 1. 创建 Map

```nsr
val m := {"a": 1, "b": 2}                 // map[string]i64
val mut counts map[string]i64 = {}        // 空 Map
val mut byId map[i64]string = {1: "x"}    // 键是 i64
```

- 键类型可以是整数、浮点、布尔、字符串、枚举；不能是结构体、数组、Map、函数值。
- 同一个 Map 里键类型、值类型各自一致。
- 空字面量 `{}` 推断不了类型时默认 `map[string]i64`，建议写上显式类型。
- 多行字面量：换行分隔、不写逗号（`{` 后换行、`}` 独占一行）。
- 重复的键：后写的覆盖前写的。

## 2. 读写

```nsr
val m := {"a": 1, "b": 2}
val x := m["a"]            // 1
val missing := m["zzz"]    // 0 —— 不存在的键返回零值，不会 panic
```

```nsr
val mut m := {"a": 1}
m["a"] = 9      // 下标写入
m.set("b", 2)   // 写入（等价于下标赋值）
m.del("a")      // 删除
```

- 读取不存在的键返回值类型的零值（`i64` → 0，`string` → `""`，`bool` → `false`）。
- 写操作（下标赋值、`set`、`del`）要求 `val mut`。

Map 的方法：

| 方法 | 说明 |
|---|---|
| `m.len()` | 键值对个数 |
| `m.has(k)` | 键是否存在 |
| `m.get(k)` | 读取（不存在返回零值，同 `m[k]`） |
| `m.set(k, v)` | 写入 / 覆盖 |
| `m.del(k)` | 删除（键不存在则无操作） |
| `m.keys()` | 键的快照数组 |
| `m.values()` | 值的快照数组 |

## 3. 遍历

```nsr
for k, v in m
{
    fmt.Println(k + " = " + fmt.ToString(v))
}

for k in m          // 只要键
{
    fmt.Println(k)
}
```

- 遍历顺序未指定，不要依赖顺序；要有序就先 `m.keys()` 排好序再遍历。
- `keys()` / `values()` 是**快照**：之后再修改 Map 不影响已经取出的数组。

## 4. 移动语义

Map 是移动类型：赋值会把所有权交过去。

```nsr
val a := {"x": 1}
val b := a
val n := a.len()     // 编译错误：a 的所有权已转移
```

从 Map 读到的容器值是借用视图（不复制）；需要独立副本时用切片复制一份。

## 5. Map 不能直接比较

```nsr
if a == b { }    // 编译错误：Map 不支持 == / !=
```

需要比较时先比 `len()`，再按键逐一比较。

下一章：[结构体](11-structs.html)。
