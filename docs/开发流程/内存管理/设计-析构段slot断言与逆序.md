# 设计：析构段 slot 结构断言与逆序执行（§5.3 / §9.7）

> 状态：**已实现**（2026-11-23）
> 上游：MAL §5.3（显式析构段）、§7.3 不变量 5（按注册逆序、只执行一次）、
> §9.7（编译期生成析构代码）

## 1. 目标

MAL 要求：

- 析构段以**对象 slot**记录（不是引用），同一对象一条 → 天然只执行一次；
- `release` 时按**注册逆序**执行；
- 结构错误必须编译期发现，不能留到运行时。

原实现按 `ScopeEnd.Vars` 的物理排列顺序展开 drop：既不是注册逆序，也没有
结构断言；闭包边界还会把外层变量混进闭包函数的 `Vars`。

## 2. 实现

### 2.1 词法声明序号（`ValDeclInst.DeclOrder`）

- `recordDecl` 为每个词法局部登记单调序号（同函数内唯一，变量重名已被
  shadow 改名）；
- 函数/闭包体翻译结束时 `applyDeclOrders` 回填到对应 `ValDeclInst`
  （ValDecl 可能先于 recordDecl 发射，如 match 载荷绑定、mut 形参槽）。

### 2.2 逆序执行

injector 在每个 `ScopeEnd`：

1. 收集 `se.Vars` 中可析构的 slot（去重）；
2. 按 `DeclOrder` **降序**稳定排序；
3. 依次插入 `DropInst`，再执行 region release / transfer。

因此无论 `ScopeEnd.Vars` 的物理顺序（可能因嵌套作用域交叉）如何，实际
析构顺序都是注册逆序。

### 2.3 闭包边界修正

闭包体在外层词法栈上翻译。`setFnReturn` 对「闭包边界」（`ownMark==""`）
改用 `unionDeclNamesFrom(closureFloor)`，`ScopeEnd.Vars` 只包含闭包体内
声明的 slot，不再混入外层变量（外层变量不归闭包析构）。

### 2.4 编译期断言（`nir/opt/dropslots.go`）

- `VerifyScopeDropPlan`（注入前）：
  - `ScopeEnd.Vars` 每个 slot 必须是本函数声明的局部；
  - 同一 `ScopeEnd` 不重复登记；
  - 每个 slot 必须有 `DeclOrder > 0`。
- `VerifyInjectedDrops`（注入后）：
  - 每个连续 `DropInst` 段按 `DeclOrder` **严格递减**；
  - 同一段内同一 slot 只出现一次（双放拒绝）；
  - 未声明/缺序号的 slot 拒绝。

构建默认强制；`NSOAR_DROP_VERIFY=0` 仅调试回滚。

## 3. 验收

- 单测 `src/nir/opt/dropslots_test.go`：合法表、未声明、重复、缺序号、
  正序析构拒绝、双放拒绝；
- 新增 `memory/126_drop_reverse_order`：内层 c→b、外层 d→a；
- 按规范修正旧用例期望：
  - `memory/14_drop_scope_block`：函数结束 c→a（原为 a→c）；
  - `stdlib/16_drop_interpreter_nsoar`：holder→Map→数组（原为源码正向）。
- 四门禁：普通/ASan conformance **1373/1373**、`nsoar std`、`go test`；
  trees 运行期无变化。
