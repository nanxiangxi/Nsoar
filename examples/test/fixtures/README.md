# 测试夹具（fixtures）

这里存放被符合性用例 `import` 的**包夹具**，不是独立测试用例。

## naming/

| 目录 | 用途 |
|---|---|
| `naming/ok/` | `package ok`：`Exported`（全局）、`packageShared`（本包）、`file_private`（文件私有） |
| `naming/fileok/` | 两文件包：`b.nsr` 跨文件调用 `a.nsr` 的 camelCase 共享函数（应通过） |
| `naming/filebad/` | 两文件包：`b.nsr` 故意跨文件调用私有函数（供 `.expect_error` 用例） |

## errors/

| 目录 | 用途 |
|---|---|
| `errors/source/` | `package source`：`Read(ok bool) : int !ReadError`，成功返回 42，失败返回 `ReadError::Missing`（供跨包错误索引用例 `error_handling/24`） |

导入路径以 `examples/nsoar.mod` 的模块名为前缀（模块根在 `examples/`）：

```nsr
import "nsoartest/test/fixtures/naming/ok"
```

注意：

- `filebad` 是故意编译失败的夹具，只能被期望失败的用例 import；
- 夹具包内的命名必须符合 `docs/语言文档/01_语法/05_naming.md`，否则夹具自身无法加载。
