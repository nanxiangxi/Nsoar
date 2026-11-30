# todo — Nsoar 命令行待办工具

Nsoar 语言的第一个完整可运行项目：命令行待办管理，文件持久化，全程 UTF-8（含中文参数与输出）。

## 构建与运行

```bash
cd demo/todo
nsoar build          # 项目模式：读取 nsoar.mod，自动发现入口 main.nsr
./main.exe add "买牛奶"
./main.exe add "写周报"
./main.exe list
./main.exe done 1        # 标记第 1 项完成（幂等）
./main.exe done 99       # 越界 → error: no item 99
```

数据文件为当前目录 `todo.txt`（不存在时自动创建），每行 `- [ ] 未完成` / `- [x] 已完成`。
所有命令幂等：重复 add 跳过（`exists: ...`），重复 done 不变。

## 项目结构（Nsoar 项目模式）

```
todo/
├── nsoar.mod        # 模块声明：name = "todo"
├── main.nsr         # 入口（package main）：命令行参数解析 → 调用核心逻辑
└── core/
    └── task.nsr     # 包 core：Run/PrintList/AddItem/MarkDone
```

- 内部包：`import "todo/core"`（模块名/子路径 → 项目根/core/）
- 依赖标准库：`fmt` / `os` / `strlib`（含 Split/Join/Replace/ToInt）

## 用到的语言特性

| 特性 | 位置 |
|------|------|
| 命令行参数（os.ArgCount/Arg，UTF-8） | main.nsr |
| 文件读写（os.ReadFile/WriteFile） | core/task.nsr |
| 泛型格式化（fmt.Sprintf / Sprintf2，`{}` 占位符） | PrintList / MarkDone |
| 字符串处理（Split/Join/Replace/Equal/Contains/ToInt） | 各处 |
| Map 计数、for 循环、if/else-if 链、`||` 短路、`!` 取反 | MarkDone / AddItem |
| 数组 `[]string{}` + push、字符串拼接 | AddItem / MarkDone |
| 内部包 + 标准库混合 import | 两个文件 |
