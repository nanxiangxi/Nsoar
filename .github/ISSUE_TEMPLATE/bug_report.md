---
name: Bug report
about: 报告编译器 / 标准库 / 运行时 / 文档的问题
title: ''
labels: bug
assignees: ''
---

## 环境

- `nsoar version` 输出：
- `nsoar env` 的 `target`：
- 操作系统：

## 复现

最小可复现的 `.nsr` 代码：

```nsr
package main
impt "fmt"

fn main()
{
    fmt.Println("...")
}
```

复现命令：

```bash
nsoar run main.nsr
```

## 现象

实际输出 / 诊断信息（完整粘贴）：

```text

```

## 期望

（例如：应当编译失败并给出 S5 越界诊断；或者应当输出……）
