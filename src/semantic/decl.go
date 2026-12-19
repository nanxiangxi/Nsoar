package semantic

import (
	"fmt"
	"strconv"
	"strings"

	"Nsoar/core"
	"Nsoar/parser"
)

// ============================================================================
// 变量声明的统一登记入口（D361）
//
// 背景：此前一个 `val x := e` 的声明要在分析器里依次做 6 件事——
//   RegisterVariable / MarkAllocWithName / SetDropKind / MarkHeapBody /
//   DropperFn / LocalAlloc / OwnInCalleeRegion / DropDesc——
// 每一件都直接改 BorrowChecker 或 MemoryMarkers。它们散落在
// analyzer_stmt.go 的 70 多行里，新增一种表达式形态时极容易漏掉其中几项，
// 而漏掉的后果是**静默的内存错误**（漏 OwnInCalleeRegion → free 非 malloc 内存；
// 漏 DropKind → 泄漏或双重释放）。
//
// 本文件把「一个变量声明对所有权/标记系统的全部影响」收敛为**一个函数**：
// declareVar。调用方只需给出「这个变量是什么类型、初始化表达式是什么」，
// 具体要打哪些标记由这里统一推导。
//
// 职责边界（重构后的分工）：
//   - Analyzer       ：只做类型检查、产生诊断
//   - declareVar     ：变量声明 → 所有权状态 + 内存标记（本文件）
//   - BorrowChecker  ：所有权状态机（move/borrow/作用域）
//   - MemoryMarkers  ：内存标记的存储
// ============================================================================

// declareVar 登记一个变量声明对所有权与内存标记系统的全部影响。
//
// 参数：
//
//	name    变量名
//	nodeID  声明节点的 NodeID（标记按它索引）
//	pos     声明位置
//	valType 变量的静态类型（可为 nil）
//	initEx  初始化表达式（可为 nil，如 `val x i64`）
//
// 调用前置条件：符号已 Define 进符号表。
//
// 这个函数是**唯一**允许在「变量声明」场景下调用
// BorrowChecker.RegisterVariable / SetDropKind / MarkHeapBody /
// MemoryMarkers.MarkAllocWithName 的地方。
// LinearViolations 线性核心「恰好一次消费」检查（设计-线性核心与隐式借用）。
//
// 对每个 Linear 变量的声明 marker 验证：所有权 token 在语义分析结束时
// 必须处于以下之一：
//   - 已 move（所有权交给接收方）；
//   - 已登记析构段（NeedDrop / 用户 dropper）；
//   - 借用视图（不拥有对象）；
//   - 被闭包捕获（所有权交给闭包对象）；
//   - 本体归调用方 region（InCalleeRegion，由调用方作用域消费）。
//
// 其余情况说明编译器漏放/漏转移 → 记录违规（strict 模式下构建失败）。
func (a *Analyzer) LinearViolations() []string {
	if a == nil || a.markers == nil {
		return nil
	}
	var out []string
	for _, m := range a.markers.All() {
		if m == nil {
			continue
		}
		// 不透明外部句柄：离开作用域仍未消耗（未 take / 未返回 / 未入容器字段）
		// 即泄漏一份 C 侧资源。这一条与 Linear 核心独立：extern 句柄没有
		// DropType（desc 是标量），下面的「无可释放字段」豁免不能把它放过。
		// 注意：**不能**用 NeedDrop 豁免——数组/结构体的 drop 不释放 extern
		// 句柄（desc 是标量）。唯一合法的「已处理」是全交给用户 `fn drop`
		// （DropperFn，例如带 Close 的资源包装——作者负责）。
		if m.ExternHandle {
			if m.IsMoved || m.Captured || m.InCalleeRegion() || m.Ownership == OwnAsBorrow ||
				m.BorrowView || m.DropperFn != "" {
				continue
			}
			out = append(out, fmt.Sprintf("%s: 外部句柄 %s 未被消耗（extern type 资源泄漏；请把它交给 take 形参、返回、存入字段/容器，或调用其释放函数）",
				m.FuncName, m.VarName))
			continue
		}
		if !m.Linear {
			continue
		}
		if m.BorrowView || m.Captured || m.IsMoved || m.NeedDrop || m.DropperFn != "" || m.PooledFree {
			continue
		}
		if m.InCalleeRegion() || m.Ownership == OwnAsBorrow {
			continue
		}
		// 不持有可释放字段的 Linear 值（如 []i64 字段的结构体）由 region
		// 回滚 / 栈帧回收完成消费，不需要 DropInst，仍是恰好一次。
		if m.DropType != nil && !dropTypeNeedsRelease(m.DropType) {
			continue
		}
		out = append(out, fmt.Sprintf("%s: 线性值 %s 未被消费（kind=%q moved=%v drop=%v own=%d borrow=%v captured=%v）",
			m.FuncName, m.VarName, m.DropKind, m.IsMoved, m.NeedDrop, m.Ownership, m.BorrowView, m.Captured))
	}
	return out
}

// typeIsLinear 类型是否属于内部线性核心。
// 在 core.IsLinearType 基础上补充「用户自定义析构」：即使字段全是标量，
// 带 fn drop 的资源包装也必须有唯一所有者和恰好一次消费。
func (a *Analyzer) typeIsLinear(t *core.Type) bool {
	if t == nil {
		return false
	}
	// 内部运行时布局（Option/错误元组/tagged 枚举/闭包对象）由专用原语
	// 管理，不进入用户层线性核心。
	if t.Kind == core.TypeStruct && t.Name != "" {
		if strings.HasPrefix(t.Name, "Option_") || strings.HasPrefix(t.Name, "__tuple_") ||
			strings.HasSuffix(t.Name, "_tagged") || t.Name == "closure" {
			return false
		}
	}
	if core.IsLinearType(t, nil) {
		return true
	}
	if t.Kind == core.TypeStruct && t.Name != "" {
		if a.structDropper(descKeyOf(t)) != "" {
			return true
		}
	}
	return false
}

// typeContainsExternHandle 判断类型是否（递归）含有不透明外部句柄
// （`extern type`）—— 直接是、或是含它的结构体字段 / 数组元素 / Map 值。
//
// 用于 extern 句柄泄漏检查的「容器」一侧：`val xs []FILE` / `struct S{f FILE}`
// 这些绑定持有的句柄同样必须被消耗（文档 20_extern.md §11.3）。
// 只按**值字段**递归（不跟 Map 键，键是哈希用的值）。
func (a *Analyzer) typeContainsExternHandle(t *core.Type, seen map[*core.Type]bool) bool {
	if t == nil {
		return false
	}
	switch t.Kind {
	case core.TypeExtern:
		return true
	case core.TypeArray:
		return a.typeContainsExternHandle(t.ElemType, seen)
	case core.TypeMap:
		return a.typeContainsExternHandle(t.ValueType, seen)
	case core.TypeStruct:
		if seen == nil {
			seen = make(map[*core.Type]bool)
		}
		if seen[t] {
			return false
		}
		seen[t] = true
		defer delete(seen, t)
		for _, f := range t.Fields {
			if a.typeContainsExternHandle(f.Type, seen) {
				return true
			}
		}
		return false
	case core.TypeEnum:
		if seen == nil {
			seen = make(map[*core.Type]bool)
		}
		if seen[t] {
			return false
		}
		seen[t] = true
		defer delete(seen, t)
		for _, v := range t.Variants {
			for _, f := range v.Fields {
				if a.typeContainsExternHandle(f.Type, seen) {
					return true
				}
			}
		}
		return false
	}
	return false
}

func (a *Analyzer) declareVar(name string, nodeID core.NodeID, pos core.SourcePos,
	valType *core.Type, initEx parser.Expr) {

	// ---- 1. 所有权状态 ----
	//
	// Shared<T> 是**引用计数共享所有权**（05_运行时与并发架构 §4）：
	// 多个变量持有同一个控制块，clone +1 / drop -1。因此它的所有权状态是
	// OwnShared，不是 OwnValid——不能直接 move（会绕过引用计数），
	// 也不能直接 drop（必须走 nsoar_shared_drop）。
	if valType != nil && valType.Kind == core.TypeShared {
		a.bc.RegisterSharedVariable(name, nodeID, pos)
	} else {
		a.bc.RegisterVariable(name, nodeID, pos)
	}
	// 结构体字段数：字段级追踪用它判断「所有字段都移走 → 整体 OwnMoved」
	if valType != nil && valType.Kind == core.TypeStruct {
		if st := a.bc.GetVariableState(name); st != nil {
			st.FieldCount = len(valType.Fields)
		}
	}
	// 本体是**独立堆副本**的结构体绑定 → 变量按堆所有权释放本体：
	//   - 纯值结构体由非继承函数返回（继承函数走区域继承，不在此列）；
	//   - 带用户析构的结构体由非继承函数返回（本体堆/静态，用户 drop 后 free）；
	//   - 从被 move 的源绑定（move 语义：同一本体改由接收方释放；源已堆分配）；
	//   - if/switch/match 表达式产值（y> 路径对值结构体臂值统一物化堆副本）。
	if initEx != nil && valType != nil && valType.Kind == core.TypeStruct {
		isDropper := a.structDropper(descKeyOf(valType)) != ""
		isValueStruct := !isDropper && !a.isMoveType(valType)
		st := a.bc.GetVariableState(name)
		switch ex := initEx.(type) {
		case *parser.CallExpr:
			if (isValueStruct || isDropper) && st != nil {
				if callee := a.extractFuncName(ex); callee != "" && !a.IsFuncInherited(callee) {
					st.ValueHeapBody = true
				}
			}
		case *parser.Identifier:
			// move 语义的结构体（容器/用户析构/泛型实例）：源被 move 后本体
			// 堆分配，接收方必须按堆所有权释放——否则每次 move 泄漏一份本体。
			if !isValueStruct && st != nil {
				if src := a.bc.GetVariableState(ex.Value); src != nil && src.EverMoved {
					st.ValueHeapBody = true
				}
			}
		case *parser.MatchStmt, *parser.IfStmt, *parser.SwitchStmt:
			if isValueStruct && st != nil {
				st.ValueHeapBody = true
			}
		}
	}

	// ---- 2. 内存标记：初始保守为堆（ExitScope 逃逸终判升级为栈/arena）----
	a.markers.MarkAllocWithName(nodeID, name)
	// ---- 2b. 内部线性核心分类（设计-线性核心与隐式借用）----
	// 用户不可见：仅驱动编译器的 move/copy/借用 elaboration 与校验。
	if m := a.markers.GetOrCreate(nodeID); m != nil {
		m.Linear = a.typeIsLinear(valType)
		// 不透明外部句柄（extern type）必须被消耗（take / 返回 / 存字段容器），
		// 否则离开作用域即泄漏 C 侧资源（FILE* / sqlite3* …）。
		// 含句柄的容器/结构体（`[]FILE` / `struct{f FILE}`）也一样——它们持有
		// 的句柄同样必须被取出消耗（文档 20_extern.md §11.3）。
		if valType != nil && a.typeContainsExternHandle(valType, nil) {
			m.ExternHandle = true
		}
	}

	// ---- 3. 释放方式 ----
	//
	// 释放语义由结构化 DropType 表达（§8 D3）；运行时不需要类型标签。
	dropKind := dropKindOfType(valType)

	// 容器/结构体取值是**借用视图**（§9.1 方案 A）：`val x := arr[i]` /
	// `m[k]` / `obj.field` 读取区域所有者对象时绑定**句柄**，不复制、不拥有、
	// 不释放；对象归宿主所有。
	//
	// 生命周期与权限：
	//   - 宿主在词法上必须是同一/外层作用域（语言可见性已保证）；
	//   - 视图不能作为整体值逃逸（语义层在标识符使用点检查）；
	//   - 宿主在借用期间不得被**破坏性**改写（重新绑定、pop/remove/clear、
	//     同键 set/del、字段重赋值）；push/len 等允许。
	//   - 嵌套宿主（m[k][i]）暂按旧行为：仅宿主只读时免克隆。
	// 需要独立副本时由编译器按线性核心自动物化；用户不需要写 `.clone()`。
	if initEx != nil && a.isContainerAccess(initEx) && valType != nil && a.isMoveType(valType) {
		m := a.markers.GetOrCreate(nodeID)
		host := borrowHostName(initEx)
		key := viewKeyOf(initEx)
		if host == "" {
			// 嵌套宿主（m[k][i] / obj.arr[0]）：取最外层根变量作为生命周期
			// 宿主，键按动态处理（同根的任何破坏性改写都拒绝）。
			if root := rootIdentifier(initEx); root != nil {
				host = root.Value
				key = ""
			}
		}
		if host == "" {
			// 无法确定根变量（如 `f()[0]`）：没有可登记生命周期的宿主，
			// 保守按值复制（翻译器默认克隆），不建立借用视图。
		} else if a.destructiveHostMutationAfter(host, key, nodeID) {
			// 线性核心：宿主在视图存活期间会被改写 → 绑定点必须是独立副本
			// （值语义），编译器自动复制，不再要求用户写 .clone() 或报错。
		} else {
			// 借用视图：免克隆（翻译器直接绑定句柄）。
			origDropKind := dropKind
			dropKind = ""
			m.BorrowView = true
			if st := a.bc.GetVariableState(name); st != nil {
				st.BorrowView = true
				st.ViewHost = host
				st.ViewKey = key
				st.ViewDropKind = origDropKind
			}
		}
	} else if initEx != nil && a.isContainerAccess(initEx) && valType != nil &&
		valType.Kind == core.TypeStruct && !valType.HeapBody &&
		a.staticTypeRoot(initEx) == "" &&
		a.valueHostNeverMutated(initEx) &&
		!a.mutatedInBody(name) {
		// **内联值类型结构体**的副本省略：宿主只读 **且视图本身不被写/
		// 不逃逸** 时，共享本体可观察等价；否则必须复制。值类型没有对象
		// 身份，写穿透/逃逸会破坏值语义，因此这两个条件缺一不可。
		//
		// 这不是 §9.1 对象视图：值类型不占句柄、不参与借用登记；这里只是
		// 省掉一次按值深拷贝（典型：`fn total(nodes []Node, ...)` 里
		// `val n := nodes[i]` 只读字段）。
		//
		// 排除内建 Option（HeapBody）：槽里是池化堆本体，没有「内联副本
		// 省略」可言；豁免 drop 会让 `val f Option<bool> = Option.None`
		// 每执行一次泄漏一个池块（esc/109 实测）。也排除 `T.Ctor` 这类
		// 静态构造（宿主是类型名，不是变量）。
		dropKind = ""
		if m := a.markers.Get(nodeID); m != nil {
			m.ValueNoClone = true
		}
	}
	a.bc.SetDropKind(name, dropKind)
	// §8 D3：结构化描述是唯一析构语义来源。
	if valType != nil {
		dt := a.dropTypeOf(valType)
		a.bc.SetDropType(name, dt)
		if m := a.markers.Get(nodeID); m != nil {
			m.DropType = dt
		}
		// 本体分配形态：区域所有者（容器字段结构体 / 带载荷枚举 / 泛型实例）
		// 由翻译层用 struct.new 分配，作用域收尾必须 free 本体（不能按栈本体
		// 只释放字段）。判据与翻译层 isHandleType 同源（core.IsRegionOwner）。
		a.bc.SetValueType(name, valType)
	}

	// ---- 4. 内建 Option<T> 的本体位置 ----
	if valType != nil && valType.HeapBody {
		// chan.recv 的 Option 本体在任务帧内（无分配，D266）→ 不释放；
		// select 的 Option 仍由运行时堆分配 → 走池化释放。
		if isChanRecvExpr(initEx) {
			a.bc.MarkFrameBody(name)
		} else {
			a.bc.MarkHeapBody(name)
		}
	}

	// ---- 5. 用户自定义析构（约定 impl 里的 fn drop）----
	if valType != nil && valType.Kind == core.TypeStruct {
		if dropper := a.structDropper(descKeyOf(valType)); dropper != "" {
			if m := a.markers.GetOrCreate(nodeID); m != nil {
				m.DropperFn = dropper
			}
		}
	}

	// ---- 6. 归属判定（08_并发生命周期模型 §4.1）----
	//
	// 归属函数必须在提前返回之前登记：多值解包（`val a, b := f()`）传
	// initEx=nil，若等到下面才设 FuncName，注入器的 `funcMatches` 拿到空
	// 名字就永不匹配 → 该变量永远不生成 drop（实测 ParseArena 返回的
	// Ast 因多值解包而泄漏全部静态数组）。
	if m := a.markers.Get(nodeID); m != nil {
		m.FuncName = a.currentFunc
	}
	if initEx == nil {
		return
	}
	// 归属由**一个函数**判定，而不是在这里 switch 表达式类型。
	// 判定结果决定 OwnInCalleeRegion（本体是否在别人的 arena 帧里）与描述串；
	// 字面量只置 LocalAlloc（分配点在翻译器，最终落栈/arena/堆由逃逸分析终判）。
	if m := a.markers.Get(nodeID); m != nil {
		// 字面量的分配点在翻译器：置 LocalAlloc，最终落栈/arena/堆由逃逸
		// 分析终判。这一步不属于"归属已确定"，只是标记候选。
		switch initEx.(type) {
		case *parser.ArrayLit, *parser.MapLit, *parser.StructLit:
			m.LocalAlloc = true
		}
		own := a.ownershipOfInit(initEx, valType)
		switch own {
		case OwnInRegion:
			m.setOwnership(OwnInCalleeRegion)
		case OwnOnHeap, OwnOnStack, OwnRefCounted, OwnAsBorrow:
			m.setOwnership(own)
		}
		// 通道端点角色（§5.2.2）：只接收的句柄不计发送端计数（§5.2.1）。
		if isChanNewExpr(initEx) {
			if a.chanRole(name) == ChanRoleReceiver {
				m.ChanReceiverOnly = true
			}
		}
	}

	// 从被调方帧值转移：接收方也在 arena 帧中 → 不 drop。
	// （这条对所有初始化形态生效，放在 switch 之后。）
	if a.sourceIsCalleeRegion(initEx) {
		if m := a.markers.Get(nodeID); m != nil {
			m.Ownership = OwnInCalleeRegion
			m.OwnershipSet = true
		}
	}

	// 标记归属函数（drop 展开时按函数过滤，防止跨函数同名误配）
	if m := a.markers.Get(nodeID); m != nil {
		m.FuncName = a.currentFunc
	}
}

// declareMutParam 登记一个「按所有权转移」的函数形参（D361）。
//
// 只有满足全部条件的形参才需要登记：
//   - 非基本类型（标量/string 不需要借用检查）；
//   - 是「可 drop 的堆类型」（数组/Map/结构体）；
//   - 不是只读参数（只读形参在调用点不转移所有权，函数内也不释放）。
//
// 形参与普通变量声明的区别：形参的本体由**调用方**分配（或按引用传入），
// 所以标记里的 VarName 用 `__mut_param_<name>` 槽名，drop 展开时按函数过滤。
// 这正是以前散落在 analyzeFn 里、与 declareVar 平行的一套逻辑。
func (a *Analyzer) declareMutParam(p *parser.Param, paramType *core.Type, funcName, effectKey string, index int) {
	if a.isPrimitiveType(paramType) {
		return
	}
	a.bc.RegisterVariable(p.Name.Value, p.Name.GetID(), p.Name.GetPos())

	dropKind := dropKindOfType(paramType)
	if !isParamDropKind(dropKind) || a.isReadOnlyParam(effectKey, index) {
		return
	}
	// **带用户自定义析构的结构体参数永远按「拥有」处理**——生成 drop。
	//
	// 规范（05_内存管理 §3.3）：定义了 `drop` 的类型被 move 后由最终持有者
	// 调用一次 drop。值类型判定（isScalarOnlyStruct）不能覆盖带析构的类型：
	// `struct P { x i64 } + impl P { fn drop }` 的赋值/传参是 move（需要析构
	// 收尾），不是标量复制（见 struct/32、memory/35-37 的语义）。
	//
	// 全标量字段但带析构的结构体在语义层的 dropKind 仍是 DropStruct，
	// 若走下方 isScalarOnlyStruct 提前 return，被调方就不会调用用户 drop，
	// 也不释放本体——`memory/16` 里 `val b := a` 之后两个名字共享一个本体，
	// 调用方作用域结束时对同一个本体调用两次 drop。
	if paramType.Kind == core.TypeStruct && a.structDropper(descKeyOf(paramType)) != "" {
		// 不 return：落入下方正常登记（含 DropperFn）
	} else if paramType.Kind == core.TypeStruct && isScalarOnlyStruct(paramType) {
		// 纯标量结构体（所有字段都是确定的标量类型、无析构）：被调方不拥有
		// 本体，**不生成 drop**。
		//
		// 为什么必须在这里拦：`finalizeOwned` 对普通局部变量会按
		// `dropTypeNeedsRelease` 把纯标量结构体定型为
		// `OwnOnStack + NeedDrop=false`（本体在栈上，无内容需要释放），
		// 但形参走的是下面的 `MarkAllocWithName` 快路径，绕过了那段判断。
		//
		// 后果：值类型结构体参数在函数退出时 `nsoar_drop_desc(v, "@N-", ...)`
		// → `ndrop` 对本体 `mem.free` —— 而本体是**调用方栈上的**
		// （`val mut sp := Inst{...}` 由 translateStructLitStack 生成 alloca），
		// 于是 free 一个栈地址，ASan 报
		// 「attempting free on address which was not malloc()-ed」，
		// 进程以 0xC0000374 STATUS_HEAP_CORRUPTION 静默退出（stdout 全缓冲，
		// 崩溃时缓冲随进程丢失，看起来像「完全没有输出」）。
		//
		// 实测：`regexp.insertInstAt(mut p parser, idx i64, inst Inst)` 的
		// `inst` 与 `insertPlus` 里的 `val mut sp := Inst{op: Op.Split, ...}`
		// 组合，让 `regexp.Compile("[0-9]+")` 直接崩掉整个编译器。
		//
		// 判据只认「字段全是确定的标量」——**不递归、不碰泛型参数**。
		// 泛型实例化后的字段类型在语义层可能是未替换的占位类型，把它当成
		// 标量会误判，让 `generics/34_generic_struct_move` 这类用例丢掉必要
		// 的所有权转移。
		return
	}
	slot := "__mut_param_" + p.Name.Value
	a.bc.SetDropKind(p.Name.Value, dropKind)
	a.bc.SetDropType(p.Name.Value, a.dropTypeOf(paramType))
	// 形参本体由**调用方**按区域所有者方式分配（struct.new）；被调方拥有
	// 所有权时必须 free 本体，不能按栈本体只释放字段。
	a.bc.SetValueType(p.Name.Value, paramType)
	a.markers.MarkAllocWithName(p.Name.GetID(), slot)
	if m := a.markers.Get(p.Name.GetID()); m != nil {
		m.FuncName = funcName // drop 展开按函数过滤
	}
	if paramType.Kind == core.TypeStruct {
		if dropper := a.structDropper(descKeyOf(paramType)); dropper != "" {
			if m := a.markers.GetOrCreate(p.Name.GetID()); m != nil {
				m.DropperFn = dropper
			}
		}
	}
}

// ownershipOfInit 判定一个变量初始化表达式的**归属**（唯一入口）。
// 析构/克隆语义统一由 declareVar 的结构化 DropType 承载（§8 D3）。
//
// 判定规则（08_并发生命周期模型 §4.1）：
//
//	字面量                → Region（分配点在翻译器，可进作用域 arena）
//	区域继承函数返回      → Region（本体在被调函数帧中）
//	!> 的成功值           → 与被调函数返回一致（可能 Region）
//	try_scope 块值        → 与块内产出值一致（可能 Region）
//	其余                  → 不改变归属（由类型/逃逸分析后续决定）
//
// 关键点：**来源判断只写在这里**。此前这段逻辑散在 declareVar 的 switch 里，
// 每加一种语法（!>、try_scope…）就要补一处，漏一处就是 free arena 内存。
func (a *Analyzer) ownershipOfInit(initEx parser.Expr, valType *core.Type) Ownership {
	if initEx == nil {
		return OwnNoResource
	}
	switch v := initEx.(type) {
	case *parser.ArrayLit, *parser.MapLit, *parser.StructLit:
		// 字面量：分配点在翻译器 → 置 LocalAlloc（可进作用域 arena），
		// 最终由逃逸分析终判升级为栈/arena/堆。
		// 注意：这不属于"归属已确定"的 Region——只是一个候选。
		return OwnNoResource
	case *parser.CallExpr:
		if callee := a.extractFuncName(v); callee != "" && a.IsFuncInherited(callee) {
			// Map 的物理分配恒在静态 region（mapNew/mapNewRaw），不存在
			// “被调方 arena 帧里的 Map 本体”。返回 Map 时所有权直接交给
			// 调用方，绝不能标成 OwnInCalleeRegion（否则调用方跳过 drop，
			// 每次返回 Map 都永久泄漏）。
			if valType != nil && valType.Kind == core.TypeMap {
				return OwnNoResource
			}
			return OwnInRegion
		}
	case *parser.ScopeExpr:
		// try_scope 的块值可能直接来自块内 arena；普通 scope 不产出值。
		if v.IsTry && valType != nil && a.isMoveType(valType) {
			return OwnInRegion
		}
	case *parser.ErrorHandlerExpr:
		// 成功值来自被调函数，回退值可能指向本函数字面量——两者都可能在 arena。
		if call, ok := v.Expr.(*parser.CallExpr); ok {
			if callee := a.extractFuncName(call); callee != "" && a.IsFuncInherited(callee) {
				if valType != nil && valType.Kind == core.TypeMap {
					return OwnNoResource
				}
				return OwnInRegion
			}
		}
	}
	return OwnNoResource
}

// valueHostNeverMutated 判断宿主在当前函数内是否只读（从未被写入、push、
// 赋值、传给会修改的参数）。
//
// 用途（V5 后仅剩两处）：
//   - 区域所有者视图无法确定根变量时的**保守回退**（宁可不做视图、保留克隆）；
//   - **内联值类型**结构体的副本省略：宿主只读时共享本体可观察等价。
//
// **这不是 §9.1 对象视图的生命周期规则**——对象视图由借用登记 +
// destructiveHostMutationAfter 保证；本函数只回答「值类型副本能否省掉」。
//
// 判定方式：扫描当前函数体，看宿主名是否出现在任何写位置
// （赋值目标、push/pop/remove/set/del 接收者、mut 实参）。
// **保守**：无法确定（闭包捕获、传入未知函数、全局）一律返回 false（克隆）。
func (a *Analyzer) valueHostNeverMutated(viewExpr parser.Expr) bool {
	host := borrowHostName(viewExpr)
	if host == "" {
		return false
	}
	// 形参 + 只读参数效果 → 只读（最常见的遍历场景）
	if a.currentFnStmt != nil {
		for i, p := range a.currentFnStmt.Params {
			if p.Name != nil && p.Name.Value == host {
				return a.isReadOnlyParam(a.currentFnStmt.Name.Value, i) ||
					!a.mutatedInBody(host)
			}
		}
	}
	return !a.mutatedInBody(host)
}

// borrowHostName 取借用视图的宿主变量名（arr[i] → arr，obj.f → obj）。
// 宿主不是裸标识符（如嵌套 m[k][i]）时返回空串（保守：克隆）。
func borrowHostName(e parser.Expr) string {
	switch x := e.(type) {
	case *parser.IndexExpr:
		if id, ok := x.Left.(*parser.Identifier); ok {
			return id.Value
		}
	case *parser.InfixExpr:
		if x.Operator == "." {
			if id, ok := x.Left.(*parser.Identifier); ok {
				return id.Value
			}
		}
	}
	return ""
}

// mutatedInBody 变量在当前函数体内是否出现在写位置。
func (a *Analyzer) mutatedInBody(name string) bool {
	if a.currentFnStmt == nil || a.currentFnStmt.Body == nil || name == "" {
		return true // 无法分析 → 保守
	}
	return blockMutatesVar(a.currentFnStmt.Body, name)
}

// viewKeyOf 取借用视图的键（下标常量 / 字段名 / Map 常量键）。
// 动态键返回空串（保守：同宿主任何写都视为冲突）。
func viewKeyOf(e parser.Expr) string {
	switch x := e.(type) {
	case *parser.IndexExpr:
		switch k := x.Index.(type) {
		case *parser.IntLit:
			if k.BigValue == "" {
				return "i:" + strconv.FormatInt(k.Value, 10)
			}
		case *parser.StringLit:
			return "s:" + k.Value
		}
	case *parser.InfixExpr:
		if x.Operator == "." {
			if f, ok := x.Right.(*parser.Identifier); ok {
				return "f:" + f.Value
			}
		}
	}
	return ""
}

// viewAfter 节点是否位于借用绑定之后（NodeID 按源码顺序递增）。
func viewAfter(id core.NodeID, after core.NodeID) bool {
	return id == 0 || after == 0 || id > after
}

// assignTargetHarms 赋值目标是否破坏宿主上「key 位置的视图」。
func assignTargetHarms(left parser.Expr, host, key string) bool {
	root := rootIdentifier(left)
	if root == nil || root.Value != host {
		return false
	}
	switch x := left.(type) {
	case *parser.Identifier:
		return true // 宿主重新绑定
	case *parser.IndexExpr:
		if key == "" {
			return true
		}
		return viewKeyOf(x) == key || viewKeyOf(x) == ""
	case *parser.InfixExpr:
		if x.Operator != "." {
			return true
		}
		if key == "" {
			return true
		}
		return viewKeyOf(x) == key || viewKeyOf(x) == ""
	}
	return true
}

// destructiveHostMutationAfter 借用绑定之后，宿主是否出现**破坏性**改写
// （重新绑定、pop/remove/clear、同键 set/del、字段重赋值、把宿主交给未知
// 调用或闭包）。push/len 等非破坏性操作允许。
//
// 保守方向：无法判定的形态一律视为破坏性；NodeID 为 0 视为「之后」。
func (a *Analyzer) destructiveHostMutationAfter(host, key string, after core.NodeID) bool {
	if a.currentFnStmt == nil || a.currentFnStmt.Body == nil || host == "" {
		return true
	}
	return a.stmtDestructiveAfter(a.currentFnStmt.Body, host, key, after)
}

func (a *Analyzer) stmtDestructiveAfter(s parser.Stmt, host, key string, after core.NodeID) bool {
	if s == nil {
		return false
	}
	switch x := s.(type) {
	case *parser.ValStmt:
		for _, v := range x.Values {
			// 语法错误恢复可能留下 nil 值（例如把关键字当变量名）。
			// 这类程序已有语法诊断、构建必定失败；语义阶段只需不崩溃，
			// 不能在这里假定 AST 完整。
			if v == nil {
				continue
			}
			if a.exprDestructiveAfter(v, host, key, after) {
				return true
			}
			// 把宿主整体绑定到新变量 = 别名/移交；视图可能被另一所有者释放。
			if viewAfter(v.GetID(), after) {
				if root := rootIdentifier(v); root != nil && root.Value == host {
					if _, bare := v.(*parser.Identifier); bare && viewAfter(x.GetID(), after) {
						return true
					}
				}
			}
		}
	case *parser.ExprStmt:
		return a.exprDestructiveAfter(x.Expr, host, key, after)
	case *parser.ReturnStmt:
		for _, v := range x.Values {
			if root := rootIdentifier(v); root != nil && root.Value == host && viewAfter(v.GetID(), after) {
				return true
			}
			if a.exprDestructiveAfter(v, host, key, after) {
				return true
			}
		}
	case *parser.IfStmt:
		return a.exprDestructiveAfter(x.Condition, host, key, after) ||
			a.blockDestructiveAfter(x.Consequence, host, key, after) ||
			a.stmtDestructiveAfter(x.Alternative, host, key, after)
	case *parser.ForStmt:
		if x.Init != nil && a.stmtDestructiveAfter(x.Init, host, key, after) {
			return true
		}
		if a.exprDestructiveAfter(x.Condition, host, key, after) ||
			a.exprDestructiveAfter(x.IterExpr, host, key, after) {
			return true
		}
		if x.Update != nil && a.stmtDestructiveAfter(x.Update, host, key, after) {
			return true
		}
		return a.blockDestructiveAfter(x.Body, host, key, after)
	case *parser.SwitchStmt:
		if a.exprDestructiveAfter(x.Subject, host, key, after) {
			return true
		}
		for _, c := range x.Cases {
			if a.blockDestructiveAfter(c.Body, host, key, after) {
				return true
			}
		}
		return a.blockDestructiveAfter(x.Default, host, key, after)
	case *parser.MatchStmt:
		if a.exprDestructiveAfter(x.Subject, host, key, after) {
			return true
		}
		for _, c := range x.Cases {
			if a.blockDestructiveAfter(c.Body, host, key, after) {
				return true
			}
		}
		return a.blockDestructiveAfter(x.Wildcard, host, key, after)
	case *parser.BlockStmt:
		return a.blockDestructiveAfter(x, host, key, after)
	}
	return false
}

func (a *Analyzer) blockDestructiveAfter(b *parser.BlockStmt, host, key string, after core.NodeID) bool {
	if b == nil {
		return false
	}
	for _, s := range b.Stmts {
		if a.stmtDestructiveAfter(s, host, key, after) {
			return true
		}
	}
	return false
}

func (a *Analyzer) exprDestructiveAfter(e parser.Expr, host, key string, after core.NodeID) bool {
	if e == nil {
		return false
	}
	switch x := e.(type) {
	case *parser.AssignExpr:
		if viewAfter(x.GetID(), after) && assignTargetHarms(x.Left, host, key) {
			return true
		}
		return a.exprDestructiveAfter(x.Left, host, key, after) ||
			a.exprDestructiveAfter(x.Right, host, key, after)
	case *parser.CallExpr:
		// 方法接收者：破坏性变更方法 / 未知方法。
		if infix, ok := x.Func.(*parser.InfixExpr); ok && infix.Operator == "." {
			if root := rootIdentifier(infix.Left); root != nil && root.Value == host {
				if right, ok := infix.Right.(*parser.Identifier); ok {
					switch right.Value {
					case "push", "append", "len", "has", "keys", "values",
						"contains", "indexOf", "isEmpty", "get", "clone":
						// 非破坏性
					default:
						if viewAfter(x.GetID(), after) {
							return true
						}
					}
				}
			}
			if a.exprDestructiveAfter(infix.Left, host, key, after) {
				return true
			}
		}
		for _, arg := range x.Args {
			if viewAfter(x.GetID(), after) {
				switch arg.(type) {
				case *parser.Identifier, *parser.IndexExpr, *parser.InfixExpr:
					if root := rootIdentifier(arg); root != nil && root.Value == host {
						// 裸宿主整体交出去一定不安全；投影只有在它本身仍是
						// 区域所有者（句柄）时才可能被被调方改写。标量/字符串
						// 读取按值传递，不影响宿主。
						if _, bare := arg.(*parser.Identifier); bare {
							return true
						}
						if t := InferExprType(arg, a.st); t != nil && a.isMoveType(t) {
							return true
						}
					}
				}
			}
			if a.exprDestructiveAfter(arg, host, key, after) {
				return true
			}
		}
	case *parser.ClosureExpr:
		if viewAfter(x.GetID(), after) && blockMutatesVar(x.Body, host) {
			return true
		}
		return a.blockDestructiveAfter(x.Body, host, key, after)
	case *parser.InfixExpr:
		return a.exprDestructiveAfter(x.Left, host, key, after) ||
			a.exprDestructiveAfter(x.Right, host, key, after)
	case *parser.PrefixExpr:
		return a.exprDestructiveAfter(x.Right, host, key, after)
	case *parser.IndexExpr:
		return a.exprDestructiveAfter(x.Left, host, key, after) ||
			a.exprDestructiveAfter(x.Index, host, key, after)
	case *parser.SliceExpr:
		return a.exprDestructiveAfter(x.Left, host, key, after)
	case *parser.ArrayLit:
		for _, el := range x.Elems {
			if a.exprDestructiveAfter(el, host, key, after) {
				return true
			}
		}
	case *parser.MapLit:
		for _, v := range x.Vals {
			if a.exprDestructiveAfter(v, host, key, after) {
				return true
			}
		}
	case *parser.StructLit:
		for _, v := range x.Fields {
			if a.exprDestructiveAfter(v, host, key, after) {
				return true
			}
		}
	case *parser.YieldExpr:
		return a.exprDestructiveAfter(x.Value, host, key, after)
	case *parser.ScopeExpr:
		return a.blockDestructiveAfter(x.Body, host, key, after)
	case *parser.ErrorHandlerExpr:
		return a.exprDestructiveAfter(x.Expr, host, key, after) ||
			a.exprDestructiveAfter(x.Handler, host, key, after)
	}
	return false
}

// blockMutatesVar 扫描块，判断变量 name 是否出现在**写位置**：
//   - 赋值目标 `name = ...` / `name[i] = ...` / `name.f = ...`
//   - 变更方法接收者 `name.push(...)` / `pop` / `remove` / `set` / `del`
//   - 作为 mut 实参传递
//
// 保守：闭包捕获、作为实参传给未知函数、无法识别的形态 → 视为会被修改。
func blockMutatesVar(b *parser.BlockStmt, name string) bool {
	if b == nil {
		return false
	}
	for _, s := range b.Stmts {
		if stmtMutatesVar(s, name) {
			return true
		}
	}
	return false
}

func stmtMutatesVar(s parser.Stmt, name string) bool {
	switch x := s.(type) {
	case *parser.ValStmt:
		for _, v := range x.Values {
			if exprMutatesVar(v, name) {
				return true
			}
		}
	case *parser.ExprStmt:
		return exprMutatesVar(x.Expr, name)
	case *parser.ReturnStmt:
		for _, v := range x.Values {
			if exprMutatesVar(v, name) {
				return true
			}
		}
	case *parser.IfStmt:
		if exprMutatesVar(x.Condition, name) || blockMutatesVar(x.Consequence, name) {
			return true
		}
		return stmtMutatesVar(x.Alternative, name)
	case *parser.ForStmt:
		if x.Init != nil && stmtMutatesVar(x.Init, name) {
			return true
		}
		if exprMutatesVar(x.Condition, name) || exprMutatesVar(x.IterExpr, name) {
			return true
		}
		if x.Update != nil && stmtMutatesVar(x.Update, name) {
			return true
		}
		return blockMutatesVar(x.Body, name)
	case *parser.SwitchStmt:
		if exprMutatesVar(x.Subject, name) {
			return true
		}
		for _, c := range x.Cases {
			if blockMutatesVar(c.Body, name) {
				return true
			}
		}
		return blockMutatesVar(x.Default, name)
	case *parser.MatchStmt:
		if exprMutatesVar(x.Subject, name) {
			return true
		}
		for _, c := range x.Cases {
			if blockMutatesVar(c.Body, name) {
				return true
			}
		}
		return blockMutatesVar(x.Wildcard, name)
	case *parser.SelectStmt:
		for _, arm := range x.Arms {
			if blockMutatesVar(arm.Body, name) {
				return true
			}
		}
		return blockMutatesVar(x.Default, name)
	case *parser.BlockStmt:
		return blockMutatesVar(x, name)
	case *parser.UnsafeStmt:
		return blockMutatesVar(x.Body, name)
	case *parser.DeferStmt:
		return exprMutatesVar(x.Expr, name)
	}
	return false
}

func exprMutatesVar(e parser.Expr, name string) bool {
	if e == nil {
		return false
	}
	switch x := e.(type) {
	case *parser.AssignExpr:
		// 赋值目标根标识符是 name → 修改
		if root := rootIdentifier(x.Left); root != nil && root.Value == name {
			return true
		}
		return exprMutatesVar(x.Left, name) || exprMutatesVar(x.Right, name)
	case *parser.CallExpr:
		// 变更方法接收者
		if infix, ok := x.Func.(*parser.InfixExpr); ok && infix.Operator == "." {
			if right, ok := infix.Right.(*parser.Identifier); ok {
				if root := rootIdentifier(infix.Left); root != nil && root.Value == name {
					switch right.Value {
					case "push", "pop", "remove", "set", "del", "clear", "append":
						return true
					}
				}
			}
		}
		// 闭包捕获 / 传参：保守视为可能修改
		for _, a := range x.Args {
			if id, ok := a.(*parser.Identifier); ok && id.Value == name {
				return true
			}
			if exprMutatesVar(a, name) {
				return true
			}
		}
		if infix, ok := x.Func.(*parser.InfixExpr); ok {
			return exprMutatesVar(infix.Left, name)
		}
	case *parser.ClosureExpr:
		// 闭包捕获宿主 → 保守视为可能修改
		return blockMutatesVar(x.Body, name)
	case *parser.InfixExpr:
		return exprMutatesVar(x.Left, name) || exprMutatesVar(x.Right, name)
	case *parser.PrefixExpr:
		return exprMutatesVar(x.Right, name)
	case *parser.IndexExpr:
		return exprMutatesVar(x.Left, name) || exprMutatesVar(x.Index, name)
	case *parser.SliceExpr:
		return exprMutatesVar(x.Left, name)
	case *parser.ArrayLit:
		for _, el := range x.Elems {
			if exprMutatesVar(el, name) {
				return true
			}
		}
	case *parser.MapLit:
		for _, v := range x.Vals {
			if exprMutatesVar(v, name) {
				return true
			}
		}
	case *parser.StructLit:
		for _, v := range x.Fields {
			if exprMutatesVar(v, name) {
				return true
			}
		}
	case *parser.YieldExpr:
		return exprMutatesVar(x.Value, name)
	case *parser.ScopeExpr:
		return blockMutatesVar(x.Body, name)
	case *parser.ErrorHandlerExpr:
		return exprMutatesVar(x.Expr, name) || exprMutatesVar(x.Handler, name)
	}
	return false
}

// isScalarOnlyStruct 结构体的所有字段是否都是**确定的标量类型**。
//
// **这是与「区域所有者」（core.IsRegionOwner / MAL §6.1）不同的谓词**：
//   - IsRegionOwner 回答「赋值/传参是否转移所有权」，递归看容器字段；
//     `struct Rec { name string }` 是**值类型**（string 是 ARC 值）；
//   - isScalarOnlyStruct 只回答「字段是否全是确定的标量」，
//     含 string 的值类型结构体在这里返回 false（它不是纯标量本体）。
//
// 调用点的语义依赖这个区别：形参登记用它判断「被调方是否完全不拥有本体」，
// 而不是判断移动性。
//
// 只认标量 Kind（i8..i128 / u8..u128 / f32 / f64 / bool / 纯标签枚举）。
// 泛型参数、string、容器、嵌套结构体一律返回 false —— 保守方向：宁可多生成
// 一次 drop（泄漏/多余释放字段），也不能漏掉所有权转移。
//
// 为什么不直接复用 core.IsRegionOwner：区域所有者回答的是另一个问题
// （见上）；而对泛型实例化结构体，字段类型可能仍是未替换的类型参数
// （实测 `Box<i64>` 的 `value` 字段 Kind 不是 i64），直接借用会把
// 「是否纯标量」答错。
func isScalarOnlyStruct(t *core.Type) bool {
	if t == nil || t.Kind != core.TypeStruct {
		return false
	}
	// **泛型实例化结构体一律不算值类型参数**。
	//
	// 理由：泛型结构体（`Box<T>` 及其实例化 `Box<i64>`）在 Nsoar 里是**移动
	// 类型**（15_generics.md §8：「泛型结构体与普通结构体一样是移动类型，
	// 赋值/传参转移所有权」）。而 `core.IsRegionOwner` 对实例化后的字段类型
	// 未必拿得到真实类型，判定结果与语言规范不一致。
	//
	// 名称里带 `<` 就是实例化名（`Box<i64>`）。保守跳过——多生成一次
	// drop 只可能泄漏，不会悬垂；漏生成会让调用方与被调方共享本体。
	if strings.Contains(t.Name, "<") {
		return false
	}
	for _, f := range t.Fields {
		if f.Type == nil {
			return false
		}
		switch f.Type.Kind {
		case core.TypeI8, core.TypeI16, core.TypeI32, core.TypeI64, core.TypeI128,
			core.TypeU8, core.TypeU16, core.TypeU32, core.TypeU64, core.TypeU128,
			core.TypeF32, core.TypeF64, core.TypeBool:
			// 标量：继续
		case core.TypeEnum:
			// 纯标签枚举按 i64 存储；带载荷枚举本体在堆，不算标量
			if f.Type.EnumHasPayload() {
				return false
			}
		default:
			return false
		}
	}
	return true
}
