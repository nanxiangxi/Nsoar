# notes — Nsoar 文件持久化笔记工具

演示「用标准库写真实项目」的完整形态：目录/路径/文件 API、字符串处理、
跨包结构体与只读参数、可变数组（push/remove/元素赋值）。数据目录
`__notes_data/`（首次写入自动创建）。

## 构建与运行

```bash
cd examples/demo/notes
nsoar build            # 项目模式：读取 nsoar.mod，发现 main.nsr
./main.exe add "buy milk"
./main.exe add "write docs"
./main.exe list         # [ ] 1 buy milk
./main.exe done 1       # note 1 marked done
./main.exe list         # [x] 1 buy milk
./main.exe stats        # total 1, done 1, open 0
./main.exe path         # __notes_data/notes.txt
./main.exe remove 1
```

## 项目结构

```
notes/
├── nsoar.mod           # name = "notes"
├── main.nsr            # package main：命令分发 + 输出
└── store/
    └── store.nsr       # package store：Note 结构体、Load/Save/Add/MarkDone/Remove
```

- 内部包：`import "notes/store"`，调用写 `store.Add(...)`、类型写 `store.Note`。
- 数据格式：`<dir>/notes.txt`，每行 `id|done|text`。

## 用到的语言特性

| 特性 | 位置 |
|------|------|
| 目录与路径：`os.MkdirAll` / `os.PathJoin` / `os.FileExists` | store.nsr |
| 文件读写：`os.ReadFile` / `os.WriteFile` | store.nsr |
| 字符串：`strlib.Split` / `Join` / `Equal` / `ToInt` / `Len` | 各处 |
| 泛型格式化：`fmt.Sprintf` / `Sprintf2` / `Sprintf3` | 各处 |
| 跨包结构体：`[]store.Note` 作参数/返回值 | store.nsr、main.nsr |
| 只读参数借用：`Count(items)` 后 `items` 仍可用 | store.nsr |
| 可变数组：`push` / `remove` / 元素赋值 | store.nsr |
| 值语义元素赋值：`notes[at] = Note { ... }` | MarkDone |
| 全局常量：`val DataDir := "__notes_data"` | main.nsr |

## 已知限制

- 编号不回收（删除后新笔记继续自增）。
- 文本里不能含 `|` 或换行（格式未转义）。
- 一次性读写整个文件，没有追加/流式写入。
