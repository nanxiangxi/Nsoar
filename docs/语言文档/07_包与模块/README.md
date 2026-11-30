# 包与模块

## 1. 定位

- **包（package）**是编译单元：同一目录下的全部 `.nsr` 文件属于同一个包。
- **模块（module）**是依赖与版本的单位，由项目根目录的 `nsoar.mod` 描述。
- 导入路径是**绝对路径**：相对路径（`./x`、`../x`）一律编译错误。
- 依赖来自标准库、本地 `pkg/deps/`；`nsoar mod add github.com/owner/repo@ver`
  可从 GitHub 下载 zip 到 `pkg/deps/`（无私有源/企业源）。

可见性（哪些名字能跨包使用）由名称大小写决定，见
[../01_语法/05_naming.md](../01_语法/05_naming.md)。

## 2. 包声明

每个源文件第一行（`//build:` 等文件头注释之后）写：

```nsr
package mathx
```

规则：

- 同一目录内所有文件的 `package` 名必须一致。
- 非 `main` 包的包名必须等于目录名（即导入路径的末段）：
  `import "myproject/utils"` 解析到的目录必须声明 `package utils`。
- 入口包固定为 `package main`。
- `main` 包不能作为导入目标。

### 2.1 多文件主包（当前限制）

入口目录内可以放多个 `package main` 文件：

```nsr
package main
import "fmt"

fn main()
{
    fmt.Println(greeting())
}
```

```nsr
// util.nsr，同目录
package main

fn greeting() : string
{
    r> "hello"
}
```

- 入口目录内的所有文件共享一套顶层命名空间：跨文件可直接调用函数、
  使用类型与全局值。
- 因此**跨文件同名**（两个文件都声明 `helper`）是重名错误；
  文件私有（全小写）的语义目前尚未对 `main` 包生效。
- 入口目录中出现非 `main` 包文件是编译错误；其他包应放进子目录。
- 合并后必须**恰好有一个** `fn main`。

## 3. 导入

### 3.1 基本形式

```nsr
import "fmt"
import "myproject/utils"
import "github.com/user/pkg"
```

多行与单行块：

```nsr
import (
    "fmt"
    "myproject/utils"
)
```

```nsr
import ("fmt", "myproject/utils")
```

块语法沿用 [../01_语法/12_block_syntax.md](../01_语法/12_block_syntax.md)：
多行用换行分隔且不写逗号，单行用逗号，两者不能混用。

### 3.2 别名

```nsr
import g "myproject/geometry"

val p g.Point = g.Point.New(3, 4)
```

别名会替换默认可见名（导入路径末段）。别名可以用于：

- 包限定函数：`g.Name(...)`
- 结构体类型注解：`val p g.Point`
- 静态方法 / 实例方法：`g.Point.New(...)`、`p.sum()`
- 枚举：`g.Color.Green`
- 全局常量 / 变量：`g.MAX_POINTS`

同一文件内两个导入的可见名不能相同；需要时用别名区分。

### 3.3 路径解析

设项目根的 `nsoar.mod` 中 `name = "myproject"`：

| 导入写法 | 解析位置 |
|---|---|
| `import "fmt"` | 标准库 `pkg/std/fmt/<version>/` |
| `import "myproject/utils"` | 项目根 `utils/` |
| `import "github.com/user/pkg"` | 本地依赖 `pkg/deps/github.com/user/pkg/` |

- 标准库导入无需在 `nsoar.mod` 中声明。
- 外部导入必须先在 `[dependencies]` 中声明，否则编译错误并提示
  `nsoar mod add`。
- 依赖目录优先使用项目根 `pkg/deps/`，其次使用编译器安装目录
  `pkg/deps/`（或 `NSOAR_PATH/pkg/deps`）。
- 包内嵌套导入以当前文件为导入方解析，因此内部包可以继续导入同一模块的
  其他包；循环导入在语义分析阶段报错。

## 4. nsoar.mod

```ini
name = "myproject"
version = "1.0.0"
nsoar = "0.0.1"

[dependencies]
"myproject/utils" = "1.0"          # 也可以声明标准库/内部包（不强制）
"github.com/user/pkg" = "^1.2.0"

[replacements]
"github.com/user/pkg" = "local/fork/pkg@2.0.0"

[excludes]
"testdata/**"
"*.tmp"
```

字段：

| 字段 | 必需 | 说明 |
|---|---|---|
| `name` | 是 | 模块名，全小写；同时作为内部包导入前缀 |
| `version` | 否 | 模块版本，语义化版本 |
| `nsoar` | 否 | 要求的编译器版本。**会做兼容性检查**：主版本必须相同；主版本为 0 时（不稳定期）还要求次版本相同。不匹配时构建报错。`nsoar mod init` / `nsoar new` 自动写入当前编译器版本 |
| `[dependencies]` | 否 | 导入路径 → 版本约束。**内部包可不声明**（同一模块内的包自动可见）；外部包必须声明 |
| `[replacements]` | 否 | 导入路径 → `目标路径[@版本]`，替换本身即声明 |
| `[excludes]` | 否 | 相对于项目根的 glob，每行一个，不写 `=` |

解析规则：

- 键与值都可以写引号；行尾 `#` / `//` 注释会被忽略。
- 引号内的 `=`、`#`、`//` 不参与结构判定。
- 重复字段/段、未知字段/段、非法模块名、非法版本约束都是清单错误。
- `nsoar mod add/remove/tidy/update` 会以**规范化格式**重写清单
  （依赖按名称排序；手写注释不保留）。

### 4.1 校验（`nsoar mod verify`）

`verify` 除了比对锁文件与校验和，还会**逐条解析 `[dependencies]` 里的声明**，
确认它在本地真的可解析：

- 内部包：项目根下目录必须存在；
- 标准库 / 外部包：包目录必须存在，且选中的版本满足声明的约束；
- `[replacements]`：按**原始导入路径**解析（替换表生效），目标不可达即报错。

这条检查的意义是：声明了却无法解析的依赖**在 `verify` 阶段就暴露**，
不必等到编译。`verify` 不检查「声明了但没被任何代码导入」——那是 `tidy` 的职责。

### 4.2 版本约束

| 约束 | 含义 |
|---|---|
| `1.0` / `1.0.0` | 精确版本（规范化后相等） |
| `^1.2.0` | 兼容：主版本相同且不低于 1.2.0；`^0.y.z` 要求 minor、patch 相同 |
| `~1.5.0` | 补丁：主次版本相同且不低于 1.5.0 |
| `latest` | 任意可用的最高版本 |

版本来源是目录结构：

```text
pkg/std/fmt/1.0.0/
pkg/deps/github.com/user/pkg/1.2.0/
pkg/deps/github.com/user/pkg/1.2.1/
```

没有版本子目录时按**扁平布局**处理（版本记为未知）。约束没有可用版本是
错误，不会静默降级。

### 4.3 排除与平台条件

`[excludes]` 在收集源文件时生效（构建、`tidy`、`verify` 一致）：

```ini
[excludes]
"testdata/**"
"*.tmp"
```

文件头部的 `//build:` 条件（`package` 之前）决定文件是否参与本次构建：

```nsr
//build: linux && amd64
package utils
```

支持 `&&`、`||`、`!`、括号，以及平台/架构标识
（`linux`、`windows`、`darwin`、`amd64`、`arm64` 等；`unix`、`macos` 为别名）。
多条 `//build:` 按「与」处理。平台来自 `--target`，未指定时取宿主平台。

## 5. nsoar.lock

`nsoar.lock` 记录本次构建实际使用的标准库/外部包：

```ini
# nsoar.lock - 自动生成，请勿手动编辑
lock_version = 1

[[packages]]
name = "fmt"
version = "1.0.0"
source = "stdlib"
checksum = "sha256:..."

[[packages]]
name = "github.com/user/pkg"
version = "1.2.0"
source = "local"
checksum = "sha256:..."
```

- 项目内部包不进入锁文件。
- `source`：`stdlib` / `local`（兼容读取设计文档中的 `registry`）。
- 校验和 = 包内参与编译的源文件（含包自身 `nsoar.mod`）按相对路径排序后
  计算 SHA-256；内容变化会被 `--locked` 与 `mod verify` 检出。
- 普通 `nsoar build` 成功后会原子写入锁文件；`nsoar build --locked`
  严格比对，不通过则退出码 4，且不改写锁。

## 6. 导入诊断

| 场景 | 诊断 |
|---|---|
| 相对路径 | `禁止相对路径导入 './util'` |
| 外部包未声明 | `外部包 'x/y' 未在 nsoar.mod 的 [dependencies] 中声明` |
| 包不存在 | `项目内部包 'x/y' 不存在（查找路径: ...）` |
| 循环导入 | `包循环依赖: a → b → a` |
| 包名不一致 | `包名 'other' 与导入路径 "pkgdemo/wrongname" 的末段 'wrongname' 不一致` |
| 同一目录包名不一致 | `包 "x" 内包名不一致: ...` |
| 同名可见导入 | `导入名 'dup' 冲突（a/dup 与 b/dup）；请使用别名` |
| 跨包泛型结构体具体化 impl | `V1 不支持具体化泛型 impl：必须写全参数形式（如 'impl<T> Box<T>'）` |

## 7. 限制（当前版本）

- 主包文件私有（全小写）语义未生效：主包内小写名字跨文件共享。
- 跨包泛型结构体与泛型 impl 已支持（实例身份按「规范包名.短名」隔离，
  别名导入归一化到规范包名）；仍不支持泛型 impl 的接口一致性校验与
  跨包泛型结构体上的类型参数约束校验。
- 远程依赖仅支持 `github.com/owner/repo`（codeload zip，tag 或 main/master）；
  会递归读取依赖自身的 `nsoar.mod` 拉取传递依赖，同一路径出现不同版本时
  报冲突（不做 SAT 求解）。无通用 registry、私有源或校验签名。
- 标准库目录为 `pkg/std`（安装布局：`bin/` 编译器 + `pkg/` 包）。
