---
title: os
---

文件、目录、环境变量与进程。

```nsr
impt "os"
```

## 文件

| 函数 | 说明 |
|---|---|
| `os.ReadFile(path) : string` | 读取整个文件 |
| `os.WriteFile(path, content) : bool` | 覆盖写 |
| `os.AppendFile(path, content) : bool` | 追加写 |
| `os.FileExists(path)` / `os.IsFile(path)` / `os.IsDir(path)` | 存在性判断 |
| `os.FileSize(path)` / `os.FileMode(path)` / `os.FileModTimeMs(path)` | 文件属性 |
| `os.RemoveFile(path)` / `os.RenameFile(from, to)` / `os.CopyFile(from, to)` | 删除 / 重命名 / 复制 |

## 目录

| 函数 | 说明 |
|---|---|
| `os.ListDir(path) : []string` | 列出目录条目 |
| `os.Mkdir(path)` / `os.MkdirAll(path)` | 建目录（递归） |
| `os.RemoveDir(path)` / `os.RemoveAll(path)` | 删目录 |

## 路径

`os.PathJoin` / `PathBase` / `PathDir` / `PathExt` / `Clean` / `Abs` / `IsAbs`

## 进程与环境

| 函数 | 说明 |
|---|---|
| `os.ArgCount() : i64` / `os.Arg(i) : string` / `os.Argv() : []string` | 命令行参数 |
| `os.Exit(code)` | 退出 |
| `os.Getenv(name)` / `os.Setenv(name, value)` | 环境变量 |
| `os.CurrentDir()` / `os.TempDir()` / `os.UserCacheDir()` | 目录 |
| `os.Exec(cmd)` / `os.ExecCapture(cmd)` / `os.ExecTimeout(cmd, ms)` | 子进程 |
| `os.StartProcess(argv)` / `os.StartProcessArgv(argv)` | 启动子进程 |
| `os.Getpid()` / `os.Executable()` | 进程信息 |

## 其他

`os.Stat`（属性结构）、`os.CreateTemp`、`os.LocalToUtf8(s)`（本地编码 → UTF-8）。
