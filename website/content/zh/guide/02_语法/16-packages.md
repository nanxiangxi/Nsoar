---
title: 包与模块
---

**包**是编译单元：同一目录下的所有 `.nsr` 文件属于同一个包。**模块**是依赖和版本的单位，由项目根目录的 `nsoar.mod` 描述。

## 1. 包声明

每个源文件的第一行写所属包：

```nsr
package mathx
```

- 同一目录内所有文件的 `package` 名必须一致。
- 非 `main` 包的包名必须等于**目录名**（即导入路径的末段）：`impt "myproject/utils"` 对应的目录里写 `package utils`。
- 入口包固定叫 `package main`；`main` 包不能作为导入目标。

## 2. 多文件主包

入口目录里可以放多个 `package main` 文件，它们共享一套顶层命名空间：

```nsr
// main.nsr
package main
impt "fmt"

fn main()
{
    fmt.Println(greeting())
}
```

```nsr
// util.nsr
package main

fn greeting() : string
{
    r> "hello"
}
```

- 合并后必须**恰好有一个** `fn main`。
- 入口目录里的所有文件共享顶层命名空间，跨文件不能重名；其他包应放进子目录。

## 3. 导入

```nsr
impt "fmt"
impt "myproject/utils"
impt "github.com/user/pkg"
```

多个导入可以写成块（单行用逗号；多行用换行、不写逗号，两种不能混用）：

```nsr
impt (
    "fmt"
    "myproject/utils"
)
```

```nsr
impt ("fmt", "myproject/utils")
```

### 别名

```nsr
impt g "myproject/geometry"

val p g.Point = g.Point.New(3, 4)
```

- 别名替换默认可见名（导入路径的末段）。可用于函数、类型、静态/实例方法、枚举、全局量：`g.Name(...)`、`g.Point.New(...)`、`g.Color.Green`、`g.MAX_POINTS`。
- 同一文件里两个导入的可见名不能相同；冲突时用别名区分。

### 路径解析

设 `nsoar.mod` 的 `name = "myproject"`：

| 导入写法 | 解析位置 |
|---|---|
| `impt "fmt"` | 标准库 `pkg/std/fmt/<版本>/` |
| `impt "myproject/utils"` | 项目根 `utils/` |
| `impt "github.com/user/pkg"` | 本地依赖 `pkg/deps/github.com/user/pkg/` |

- 标准库导入不需要在 `nsoar.mod` 中声明。
- 外部依赖必须先在 `[dependencies]` 中声明，否则编译错误（提示用 `nsoar mod add`）。
- 导入路径必须是**绝对路径**：`impt "./util"`、`impt "../x"` 是编译错误。
- 包内还可以继续导入本模块的其他包；循环导入是编译错误。

## 4. 跨包可见性

跨包只能使用**首字母大写**的名字（全局导出）；小写的名字只在本包内可见。规则见 [值 · 导出性](01-values.html)。

```nsr
fn PublicFunc()   // 其他包可以调用
fn helper()       // 包内使用
```

## 5. `nsoar.mod`

放在项目根，描述模块与依赖：

```ini
name = "myproject"
version = "1.0.0"
nsoar = "0.1"

[dependencies]
"github.com/user/pkg" = "^1.2.0"

[replacements]
"github.com/user/pkg" = "local/fork/pkg@2.0.0"

[excludes]
"testdata/**"
"*.tmp"

[link]
libs = ["sqlite3"]
```

| 字段 | 说明 |
|---|---|
| `name` | 模块名（必填），全小写；也是内部包的导入前缀 |
| `version` | 模块版本 |
| `nsoar` | 要求的编译器版本 |
| `[dependencies]` | 导入路径 → 版本约束；内部包可省 |
| `[replacements]` | 导入路径 → 替换目标（`目标路径[@版本]`） |
| `[excludes]` | 排除的 glob |
| `[link]` | `libs = [...]`：`extern fn` 要链接的 C 库（→ `-l<name>`）；见 [C 互操作（FFI）](17-ffi.html) |

版本约束：`1.0`（精确）、`^1.2.0`（兼容）、`~1.5.0`（补丁）、`latest`（最高）。

文件头可以按平台 / 架构过滤文件（写在 `package` 之前）：

```nsr
//build: linux && amd64
package utils
```

支持 `&&`、`||`、`!`、括号以及平台 / 架构名（`linux`、`windows`、`darwin`、`amd64`、`arm64` 等）。

## 6. `nsoar.lock` 与常用命令

`nsoar.lock` 记录本次构建实际使用的标准库 / 外部包及其校验和，构建成功后自动写入；`nsoar build --locked` 会严格比对（不通过时退出码 4）。

```bash
nsoar mod init myproject        # 创建 nsoar.mod
nsoar mod add github.com/user/pkg@^1.2.0
nsoar mod tidy                  # 按导入补齐 / 清理依赖
nsoar mod verify                # 校验清单与锁
nsoar build --locked            # 严格校验 nsoar.lock
```

## 7. 常见错误

| 情况 | 报错 |
|---|---|
| 相对路径导入 | 禁止相对路径导入 |
| 外部包没声明 | 未在 nsoar.mod 的 `[dependencies]` 中声明 |
| 包不存在 | 项目内部包 '...' 不存在 |
| 循环导入 | 包循环依赖: a → b → a |
| 包名与目录名不一致 | 包名与导入路径末段不一致 |

下一章：[C 互操作（FFI）](17-ffi.html)。
