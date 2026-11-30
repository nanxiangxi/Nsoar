# 泄漏回归套件（S8）

每个 `.nsr` 是一个**最小泄漏探针**：在 ~1M 次循环里反复构造/传递/使用某类
拥有型值，然后打印一个结果。运行方式见 `run.sh`：在 **小内存上限**（默认
8MB）下运行，要求正常结束且输出非空。

## 为什么需要它

运行时的静态 region、作用域 arena、字符串 ARC、Map/闭包对象都是**自查分配
器**，ASan 无法跟踪。因此 ASan 全绿 ≠ 无泄漏。本套件用内存上限做兜底：
「每次迭代泄漏一份对象」会在几十万次迭代内把 RSS 推到上限，进程失败/无输出。

## 覆盖矩阵（值形态 × 所有权操作）

| 文件 | 覆盖点 |
|---|---|
| `enum_var` | 本地带载荷枚举变量（本体必须被 drop） |
| `enum_match` | `match` 消费枚举 + 字符串载荷 ARC |
| `enum_match_yield` | `match` 载荷绑定作为返回值（借用视图必须物化副本） |
| `struct_container_var` | 含数组字段的结构体变量（本体 + 字段） |
| `struct_string_arg` | 含 string 字段的结构体作为只读实参（栈本体） |
| `generic_struct_var` | 泛型结构体实例（区域所有者）局部变量 |
| `value_struct_arg` | 纯值结构体字面量作为只读实参（栈本体） |
| `value_struct_return` | 值结构体构造/返回/方法调用 |
| `value_struct_i128` | i128 值结构体（堆表示 + 内联描述的匹配） |
| `array_arg` | 数组字面量作为只读实参（调用后释放） |
| `array_string_arg` | 数组字面量含新建字符串（元素 ARC + 本体） |
| `array_temp_len` | 数组字面量作为 `.len()` 接收者 |
| `fixed_array_arg` | 定长数组字面量作为只读实参 |
| `map_var` | 本地 Map 变量 |
| `map_int_key_arg` | 整数键 Map 字面量作为只读实参（键种类不能误判为 string） |
| `forin_literal` | `for x in [..]` 的临时迭代源 |
| `field_move` | 部分字段 `.move()` 后宿主收尾（字段屏蔽 + 本体） |
| `closure_temp` | 闭包字面量作为高阶函数实参（借用后释放） |
| `string_temp_len` | 新建字符串作为 `.len()` 接收者 |

## 失败时怎么查

1. 用 `NSOAR_LEAK_PROOF_DETAIL=1 NSOAR_LEAK_PROOF=report` 构建，看 S8-A
   是否已经报出未闭合令牌；
2. `NSOAR_OWNERSHIP_VERIFY=report NSOAR_OWNERSHIP_DETAIL=1` 看 S7-R1–R4；
3. 用 `--log nir2` / `--log llvm` 看该循环体的分配与释放是否配对；
4. 修复后**先跑四项门禁**（conformance 普通 + ASan、`nsoar std`、go test/vet），
   再跑本套件。

补充（值结构体复制族）：

| 文件 | 覆盖点 |
|---|---|
| `value_struct_copy` | `val q := p`（按值复制到栈槽，不能深克隆堆本体） |
| `value_struct_assign` | `q = p`（赋值复制） |
| `value_struct_param` | `f(p)` 传给会修改参数的被调方（源被 move → 调用点释放堆本体） |
| `value_struct_param_literal` | `f(P{...})` 字面量实参（临时堆本体调用后释放） |
| `value_struct_return_param` | `fn ident(p P):P { r> p }`（返回值堆副本由调用方释放） |
| `value_struct_push` | 有界 push/remove（元素按字段 ARC 复制，不预克隆） |

补充（效果/析构边界）：

| 文件 | 覆盖点 |
|---|---|
| `dropper_move.nsr` | 带用户析构结构体的 move 链（用户 drop 恰好一次 + 本体回收） |
| `match_value_struct.nsr` | match 表达式产出的值结构体（结果槽堆副本） |
| `generic_enum_arg.nsr` | 泛型枚举字面量作为只读实参（临时标签本体） |
