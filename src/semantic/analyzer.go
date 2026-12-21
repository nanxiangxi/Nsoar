package semantic

import (
	"Nsoar/core"
	"Nsoar/module"
	"Nsoar/parser"
	"strings"
)

// ============================================================================
// 语义分析器 — 两遍扫描
// 第一遍：收集声明（前向声明支持）
// 第二遍：类型检查 + 所有权分析 → 输出 MemoryMarkers
// ============================================================================

// Analyzer 语义分析器
type Analyzer struct {
	filePath       string
	diags          *core.Diagnostics
	st             *SymbolTable
	markers        *MemoryMarkers
	bc             *BorrowChecker
	program        *parser.Program
	AllowIntrinsic bool // 允许调用 __ 前缀的内部函数（标准库预编译时使用）
	// TargetOS 目标平台 OS（windows/linux/macos/ios/android/harmonyos…）。
	// 为空时按桌面语义处理（兼容直接调用语义分析器的测试/LSP）。
	TargetOS string
	// arrayElemTypeHint 显式数组注解（val xs []i128 = [...]）提供的元素类型。
	// 分析初始化表达式时优先于首元素推断：否则 `[]i128 = [maxi64 + 1]` 会先
	// 按推断的 i64 报「常量超出 i64」。
	arrayElemTypeHint *core.Type
	// intExprTypeHint 显式标量注解（val x i128 = ...）在分析初始化表达式时
	// 提供的目标整数类型：常量移位 `1 << 64` 需要按 i128 目标位宽判界。
	intExprTypeHint *core.Type
	// MergedPackage 本次分析的 Program 是多源文件合并而成（标准库包 /
	// 运行时内核）。此时「同包跨文件访问本文件私有符号」规则不适用——
	// 合并本来就是当一个整体编译单元处理。
	MergedPackage bool
	// inStdlib 当前正在装载的包是否为标准库（resolved.Type == PkgStdlib）。
	// 只有标准库可以声明 `intrinsic fn`（文档 编译器功能清单「intrinsic 仅标准库可用」）；
	// 用户代码/第三方包声明 intrinsic 会绕过 unsafe 门禁直接调用 libc（如 exit/system），
	// 这里在收集声明阶段拒绝。
	inStdlib bool
	// tlsABINames thread_local_as 已占用的链接符号名（防重复绑定）。
	tlsABINames map[string]bool
	// RecordTypes 打开时在 analyzeExpr 入口记录表达式源码位置 → 类型串。
	// 仅 LSP 等项目级工具打开；正常编译保持关闭。
	RecordTypes bool
	exprTypes   map[core.SourcePos]string
	// declFacts 语义声明事实（结构体字段/函数签名），仅 RecordTypes 时填充。
	declFacts *DeclFacts
	// pkgParseErrFiles 包内文件路径 → 该文件解析时已有语法错误。
	// 语法错误恢复会留下 nil 子节点；语义分析按完整 AST 直线访问子节点，
	// 对这类文件跳过函数体/初始化式分析（诊断已由 parser 报告，构建必失败）。
	pkgParseErrFiles map[string]bool
	// externFuncs extern 函数声明表（名字 → 声明），用于调用点检查
	// 「必须在 unsafe 块内」与「参数个数/类型」（文档 01_语法/20_extern.md）。
	// 键为声明名（= 链接符号名，不含包前缀）。
	externFuncs map[string]*parser.FnStmt
	// externVars extern 全局变量声明表（符号名 → GlobalInfo），用于读写点检查
	// 「必须在 unsafe 块内」与「extern val 只读」。键为声明名（= 链接符号名）。
	// 文档 01_语法/20_extern.md §9。
	externVars map[string]*GlobalInfo
	// 错误类型追踪
	funcErrorTypes map[string]string // 函数名 → 错误类型（从签名收集，联合类型以 '|' 连接）
	inErrorHandler bool              // 是否在 !> 错误处理上下文中
	inHandlerValue bool              // 正在分析 !> { ... } 块内的 r>（值而非函数返回）
	// 当前 !> 处理块对应的成功值类型（多返回值时非空）：
	// 处理块内的 r> 必须按该列表逐个返回值与类型匹配。
	handlerMultiTypes []*core.Type
	inClosureValue    bool // 正在分析闭包体内的 r>（闭包返回值）
	// 闭包体的多返回值声明类型栈（栈顶 nil = 单值/无返回值闭包）
	closureMultiRetTypes [][]*core.Type
	closureScopes        []*Scope // 正在分析的闭包参数作用域边界
	// 接口系统
	interfaceDefs  map[string][]parser.MethodSig // 接口名 → 方法签名列表
	interfaceNames map[string]bool               // 接口名（短名 + 限定名）→ 用于「接口不能作值类型」诊断
	// 包符号加载
	loadedPkgs map[string]bool // 已加载的包（避免重复）
	pkgLoading map[string]bool // 正在加载中的包（按解析后的规范目录，import 环检测）
	pkgStack   []string        // 加载栈（环诊断路径）
	pkgLoader  *module.Loader  // 包加载器（nil 时使用兼容解析路径）
	// 文件路径 → 已解析的包 AST。
	//
	// 翻译器需要**同一份** AST 实例：MemoryMarkers 按 NodeID 索引，
	// 而 NodeID 在每次 parser.Parse 时新分配。若翻译器重新解析包源码，
	// 得到的节点 ID 与语义分析时打的标记完全对不上——表现为跨包函数体里
	// 的 arena/OwnInCalleeRegion 标记全部失效（实测：跨包调用返回结构体后 push 进
	// 数组，数组元素全部指向被 arena 复用的同一块内存）。
	pkgFileASTs map[string]*parser.Program
	// 命名校验去重（同一声明可能被收集多次：包内限定/非限定两遍）
	namingChecked map[string]bool
	// 包内可见性（分析包文件体时设置）：
	//   当前文件可见的函数短名；包内文件私有函数名 → 声明文件
	pkgVisibleFns map[string]bool
	pkgPrivateFns map[string]string
	// 当前分析窗口的包/文件（类型级可见性检查用）
	currentPkg  string
	currentFile string
	modName     string // 当前模块名（来自 nsoar.mod）
	modLoaded   bool   // 模块名是否已加载
	// 参数效果分析（只读参数不转移所有权）
	fnAsts       map[string]*fnEntry      // 函数限定名 → AST
	paramEffects map[string][]ParamEffect // 函数限定名 → 每个参数的效果
	// pkgAliasCanon 导入别名（可见名）→ 规范包名（如 `impt ccss "soar/css"`
	// 时 ccss → css）。
	//
	// fnAsts / paramEffects 的键用**可见名**（`ccss.CssMatchSel`），而 NIR
	// 翻译器在调用点用**规范包名**（`css.CssMatchSel`）查效果表 → 落空 →
	// 只读形参被当拥有型（S8-A 报 L4/L2/L3，真实悬垂风险方向）。这里记下
	// 映射，isReadOnlyParam / resolveCallee 查表前先把前缀归一成规范名。
	pkgAliasCanon map[string]string
	// 泛型特化代价：特化函数体分析时参数/返回类型的具体化不改变参数效果，
	// 效果表只按泛型定义名（源码名）登记。此字段在特化分析期间指向源码名，
	// 使只读/逃逸判定与调用点保持一致（否则特化名查不到效果表 → 一律按
	// 逃逸处理，与调用点不转移所有权冲突 → 双释放）。
	paramEffectOverride string
	currentFunc         string         // 当前正在分析的函数名（标记归属）
	currentFnStmt       *parser.FnStmt // 当前分析的函数声明（形参只读判定用）
	fnDepth             int            // 函数体嵌套深度（>0 时不允许再声明 fn）
	// 当前函数签名声明的错误类型集合（`!A !B` 全部展开，规范 §4.3/§4.4）
	currentFnDeclaredErr     map[string]bool
	currentFnDeclaredErrList []string
	// 当前方法的接收者（struct.md：fn self / fn self mut）
	receiverName string // 接收者变量名（通常 "self"；空 = 非方法/无 Receiver）
	receiverMut  bool   // 是否可变接收者（fn self mut）
	// currentImplType 当前 impl 块的结构体名：方法的效果表键是
	// `Type.method`，而 analyzeFn 只拿得到裸方法名。
	currentImplType string
	// mutParams 每个函数的「哪些形参是 mut 可变借用」（D309）
	// mutParamEscapes 每个 mut 形参是否逃出被调方（true = 需要调用点晋升克隆）
	mutParamEscapes map[string][]bool
	mutParams map[string][]bool
	// heldLocks 当前已加锁但未解锁的锁变量（08_并发生命周期模型 §6.2）。
	// 键是锁变量名，值记录加锁位置（诊断用）。遇到挂起调用（`!`）时
	// 若非空 → 报错「不允许持锁跨挂起点」。
	heldLocks map[string]core.SourcePos
	// 赋值只能出现在独立语句位置（运算符规范 §8）：仅语句级分析时置 true，
	// 分析赋值右侧/嵌套表达式前必须复位，从而拒绝链式赋值与值位置赋值。
	allowAssignExpr bool
	// 表达式语句的根表达式：其值被丢弃。用于校验 `!> { ... }` 结果未被
	// 使用时允许 handler 不写回退值（规范 §4.1 的 r> 只在取值时需要）。
	discardRoot parser.Expr
	loopDepth   int // 当前循环嵌套深度（break/continue 合法性校验）
	scopeDepth  int // 当前结构化并发作用域深度（spawn 合法性）
	// unsafeDepth 当前 unsafe 词法块嵌套深度（>0 时允许裸指针解引用/
	// 指针算术/mem.* 原语；文档 01_语法/19_unsafe.md）。
	unsafeDepth int
	// 跨边界修饰符（.move/.clone/.share）的合法位置深度：
	// spawn 实参、通道 send 实参、显式赋值转移点（val 初始化）。
	// 并发规范 §2.4：其他位置出现修饰符是编译错误。
	crossModifierAllowed int
	// 挂起效果分析：maySuspend 固定点缓存 + 当前被 ! 标记的调用
	maySuspendCache map[string]bool
	// 多返回值函数：函数名 → 返回类型列表（sret ABI）。
	// 这类函数的调用只能出现在解包声明 `val a, b := f()` 中。
	multiReturns map[string][]*core.Type
	// 当前允许「不解包」的多返回值调用（解包声明正在分析的那个调用）
	multiRetAllowed *parser.CallExpr
	suspendVisiting map[string]bool
	// exprVisiting exprHasSuspend 的环保护（同一节点在一次判定中只访问一次）
	exprVisiting map[parser.Expr]bool
	markedCall   *parser.CallExpr
	// 借用型数组变量（m.keys()/m.values()/非标识符源切片）：元素由源持有，
	// 传入变更函数时由翻译器深克隆（见 translateCall），原视图不转移所有权
	borrowedElemVars map[string]bool
	// P5：逐函数返回来源摘要（替代 fnInherit/genericInherit 启发式）。
	retSummaries       map[string]returnOrigin
	retSummaryVisiting map[string]bool
	// retStringFresh 函数返回的字符串是否是**新构造引用**（拼接/深拷贝/
	// 构造器），供翻译器决定存储时是否需要 retain（Fresh 不需要）。
	retStringFresh   map[string]bool
	fnRegionVarCache map[string]bool
	// 用户自定义析构：结构体名 → 析构函数名（约定 impl 里的 fn drop）。
	// 句柄包装结构体（sync.*）靠它在作用域结束自动释放句柄。
	structDroppers map[string]string // 用户自定义克隆：结构体名 → 克隆函数名（约定 impl 里的 fn clone）。
	// 带析构类型要跨任务/通道时必须由它显式复制一份所有权。
	structCloners map[string]string
	// 已声明方法（key = pkg.Struct.method），用于拒绝同名方法重复定义。
	methodDecls map[string]core.SourcePos
	// 方法接收者效果（key = Struct.method）：接收者按 Escape 处理时，
	// 在只读参数上调用该方法需要转移所有权。
	methodRecvEffect map[string]ParamEffect
	// 声明了 fn drop 的结构体：仅这类类型允许自定义 fn clone（句柄包装）。
	structDropDecls map[string]bool
	// 当前函数声明的返回类型（方法在符号表中以 Struct.method 注册，
	// 按短名查不到 FnStmt 符号；return 检查用此声明做后备）。
	currentRetTypes      []*core.Type
	currentRetTypesValid bool
	descIndex            map[string]int
	// 泛型 impl 块模板：结构体基础名 → impl 声明（规范 generics.md §3.3）
	genericImpls      map[string]*parser.ImplStmt
	genericImplBlocks map[string][]*parser.ImplStmt
	// 包加载期：当前正在注册的导入包规范名（resolved.Name）。非空时，
	// 泛型结构体模板名以「规范名.短名」限定（跨包泛型唯一身份，避免短名撞符号）。
	// 主程序/顶层编译时为空，模板保持短名。
	templatePkg string
	// 已做过泛型实参检查的调用节点（避免重复分析时重复报错）
	genericCallChecked map[core.NodeID]bool
	// 函数级变量名唯一化：同一函数内不同词法作用域的同名声明必须得到
	// 不同的内部名。codegen 按名去重 alloca、drop 类型也按名查找——两块
	// 不同作用域、不同类型的同名变量（内层 string、外层 map）会共用同一
	// 栈槽，清理时把 Map 句柄当字符串释放（Windows release 实测段错误）。
	fnDeclaredNames map[string]bool
	fnSeenDeclIDs   map[parser.NodeID]bool
	// 全局值（顶层 val / val mut）
	globalList   []*GlobalInfo
	mainGlobals  []*GlobalInfo
	globalByNode map[core.NodeID]*GlobalInfo
	constState   map[*GlobalInfo]int
	pkgOrder     []string
	switchDepth  int // 当前 switch 嵌套深度（break 合法位置）
	// 待解析载荷类型的枚举（D331）：声明时先登记枚举名，字段类型延后解析，
	// 以便允许自引用与前向引用。
	pendingEnumPayloads []pendingEnumPayload
	// 枚举释放描述的递归保护（按类型指针）
	enumVisiting map[*core.Type]bool
	// 结构化析构描述（§8 D1）：与 desc 字符串并行构建。
	dropTypeCache        map[string]*core.DropType
	dropTypeFrags        []*core.DropType
	dropTypeIndex        map[string]int
	dropTypeEnumVisiting map[*core.Type]bool
}

// NewAnalyzer 创建新的语义分析器
func NewAnalyzer(filePath string) *Analyzer {
	diags := core.NewDiagnostics()
	markers := NewMemoryMarkers()
	a := &Analyzer{
		filePath:             filePath,
		diags:                diags,
		st:                   NewSymbolTable(),
		markers:              markers,
		bc:                   NewBorrowChecker(diags, markers),
		funcErrorTypes:       make(map[string]string),
		interfaceDefs:        make(map[string][]parser.MethodSig),
		interfaceNames:       make(map[string]bool),
		fnAsts:               make(map[string]*fnEntry),
		borrowedElemVars:     make(map[string]bool),
		retSummaries:         make(map[string]returnOrigin),
		structDroppers:       make(map[string]string),
		structCloners:        make(map[string]string),
		methodDecls:          make(map[string]core.SourcePos),
		methodRecvEffect:     make(map[string]ParamEffect),
		structDropDecls:      make(map[string]bool),
		descIndex:            make(map[string]int),
		dropTypeCache:        make(map[string]*core.DropType),
		dropTypeIndex:        make(map[string]int),
		dropTypeEnumVisiting: make(map[*core.Type]bool),
		genericImpls:         make(map[string]*parser.ImplStmt),
		genericImplBlocks:    make(map[string][]*parser.ImplStmt),
		genericCallChecked:   make(map[core.NodeID]bool),
		pkgLoading:           make(map[string]bool),
		pkgFileASTs:          make(map[string]*parser.Program),
		maySuspendCache:      make(map[string]bool),
		exprTypes:            make(map[core.SourcePos]string),
		declFacts:            newDeclFacts(),
		multiReturns:         make(map[string][]*core.Type),
		suspendVisiting:      make(map[string]bool),
		namingChecked:        make(map[string]bool),
		globalByNode:         make(map[core.NodeID]*GlobalInfo),
		constState:           make(map[*GlobalInfo]int),
		externFuncs:          make(map[string]*parser.FnStmt),
		externVars:           make(map[string]*GlobalInfo),
	}
	// 部分 move 的屏蔽副本需要独立片段号（见 maskMovedFields）。
	a.bc.allocFragID = a.allocDropFragID
	return a
}

// allocDropFragID 为「部分 move 屏蔽副本」保留一个新的描述片段号。
// 片段表只增不减；副本登记进表是为了让后续类型登记不会复用该号。
func (a *Analyzer) allocDropFragID(node *core.DropType) int {
	id := len(a.dropTypeFrags)
	node.FragID = id
	a.dropTypeFrags = append(a.dropTypeFrags, node)
	return id
}

// SetPackageLoader 设置包加载器（项目/单文件构建由 build 注入）。
// 未设置时使用兼容的 module.Resolve + 目录扫描路径。
func (a *Analyzer) SetPackageLoader(l *module.Loader) {
	a.pkgLoader = l
}

// Analyze 分析程序，返回（带类型的AST，内存标记，诊断信息）
// 注意：AST 被原地修改（填充类型信息），同时输出 MemoryMarkers
func (a *Analyzer) Analyze(program *parser.Program) (*parser.Program, *MemoryMarkers, *core.Diagnostics) {
	a.program = program
	// 分析窗口：主程序 currentPkg 为空；`nsoar std` 把包源当主程序编译时
	// currentPkg 为该包名（包内类型不视为跨包访问）
	a.currentFile = a.filePath
	a.st.SetActiveFile(a.currentFile)
	a.st.SetDiags(a.diags)
	// 多源文件合并成一个编译单元（标准库包 / 运行时内核）：关闭「同包
	// 跨文件访问本文件私有符号」检查。合并语义下它们本就是一个整体：
	// 各语句仍带自己的 Pos.File（诊断要能指出文件），但可见性边界不存在。
	if a.MergedPackage {
		a.st.SetSuppressFilePrivate(true)
	}
	if program.PackageName != "" && program.PackageName != "main" {
		a.currentPkg = program.PackageName
	}
	// 主程序编译自身包源（nsoar std）时同样按包上下文解析短类型名；
	// 主程序（main）为空，避免遮蔽其他包/全局短名。
	a.st.SetActivePackage(a.currentPkg)

	// 泛型惰性实例化：ResolveTypeName 遇到 `Base<args>` 时回调本分析器
	a.st.onGenericInstantiate = a.instantiateGenericStruct
	a.st.onGenericEnumInstantiate = a.instantiateGenericEnum

	// 加载导入包的符号（必须先于声明收集：函数签名可能引用包内类型）
	// 注意：import 语句存储在 program.Imports，不在 program.Stmts 中
	for _, imp := range program.Imports {
		a.analyzeImport(imp)
	}

	// 第一遍：收集声明
	a.collectDeclarations(program)
	// 全局值预注册 + 常量求值/类型推断/初始化顺序
	a.collectGlobalVals(program)
	a.finalizeGlobals()

	// 参数效果分析（只读参数在调用点不转移所有权）
	a.computeParamEffects()
	a.computeMutParamEscapes()

	// 第二遍：分析语义
	a.analyzeProgram(program)

	// P5：分析完成后固化返回来源摘要（此时 region 变量标记已完整）。
	a.finalizeReturnSummaries()

	return program, a.markers, a.diags
}

// collectDeclarations 第一遍：收集所有声明（前向声明）
func (a *Analyzer) collectDeclarations(program *parser.Program) {
	// 类型别名必须先收集：函数签名/参数/返回类型经 ResolveTypeName 解析别名，
	// 而别名此前只在第二遍注册 → `type UserId int` 作返回类型会被当成 void。
	a.collectTypeAliases(program)
	// 先注册所有结构体壳，再解析字段：支持前向引用（`struct A { b B }`
	// 中 B 声明在 A 之后），否则字段类型会静默退化为 int64。
	for _, stmt := range program.Stmts {
		if s, ok := stmt.(*parser.StructStmt); ok {
			a.registerStructShell(s)
		}
	}
	for _, stmt := range program.Stmts {
		a.collectStmt(stmt)
	}
	// 接口方法签名先于参数效果分析登记：泛型约束里的方法调用要靠它
	// 判断接收者是否只读（analyzeInterface 第二遍会再登记一次）。
	for _, stmt := range program.Stmts {
		if s, ok := stmt.(*parser.InterfaceStmt); ok && s.Name != nil {
			if _, exists := a.interfaceDefs[s.Name.Value]; !exists {
				a.interfaceDefs[s.Name.Value] = s.Methods
			}
			a.interfaceNames[s.Name.Value] = true
		}
	}
	// 此时全部类型名已就绪，字段类型可严格校验
	a.checkStructFieldTypes(program)
	// 枚举载荷字段类型（D331）同样延后到这里：允许自引用/前向引用
	a.resolveEnumPayloadTypes()
}

// isTypeSymbolKind 是否为类型类符号（结构体 / 枚举）
func isTypeSymbolKind(k SymbolKind) bool {
	return k == SymStruct || k == SymEnum
}

// declareTypeSymbol 登记类型名。
// 同一作用域内类型名不能重复（枚举规范 §3.1）；重名时报错并保留先声明者。
func (a *Analyzer) declareTypeSymbol(sym *Symbol, label string, pos core.SourcePos) bool {
	if prev := a.st.ResolveInCurrent(sym.Name); prev != nil && isTypeSymbolKind(prev.Kind) {
		// 与本包同名才是真冲突；导入包的同名短类型（Pkg 非本包）不与本包声明冲突，
		// 本包声明覆盖本包可见的短名绑定（跨包同类型须用限定名，规范 §命名）。
		if prev.Pkg == a.currentPkg {
			a.diags.Error(pos, "%s名 '%s' 与已定义的类型重名", label, sym.Name)
			return false
		}
		a.st.DefineGlobal(sym.Name, sym)
		return true
	}
	a.st.Define(sym)
	return true
}

// collectTypeAliases 预收集类型别名（支持别名引用另一别名，多轮直到收敛）。
// 目标仍无法解析的别名留给第二遍 analyzeTypeAlias 报错。
func (a *Analyzer) collectTypeAliases(program *parser.Program) {
	// extern type 名称：不透明外部句柄，先于别名/结构体登记（别名可指向它，
	// 函数签名也可以引用它）。
	for _, stmt := range program.Stmts {
		if ts, ok := stmt.(*parser.ExternTypeStmt); ok && ts.Name != nil && ts.Name.Value != "" {
			a.collectExternTypeDecl(ts)
		}
	}
	var pending []*parser.TypeAliasStmt
	for _, stmt := range program.Stmts {
		if ta, ok := stmt.(*parser.TypeAliasStmt); ok {
			pending = append(pending, ta)
		}
	}
	for progress := true; progress && len(pending) > 0; {
		progress = false
		var next []*parser.TypeAliasStmt
		for _, ta := range pending {
			if ta.Name == nil || ta.Target == nil {
				continue
			}
			target := ResolveTypeName(ta.Target.Value, a.st)
			if target == nil {
				next = append(next, ta)
				continue
			}
			a.declareTypeSymbol(&Symbol{
				Name:        ta.Name.Value,
				Kind:        SymStruct, // 与 analyzeTypeAlias 一致：别名按结构体符号处理
				Type:        target,
				ExportLevel: getExportLevel(ta.Name.Value),
			}, "类型别名", ta.Name.GetPos())
			progress = true
		}
		pending = next
	}
}

// collectExternTypeDecl 登记 `extern type NAME`（FFI 不透明外部句柄）。
//
// 语义：值是一个机器字（C 指针宽度），Nsoar 侧只能持有/比较相等/传回
// extern fn/存字段容器，不可解引用/算术/转整数。名字即 C 类型名。
// 同一符号可跨包重复声明（与 extern fn 一致：链接符号是全局的）。
func (a *Analyzer) collectExternTypeDecl(ts *parser.ExternTypeStmt) {
	name := ts.Name.Value
	// 同名重复声明：一致时静默接受（不同包各写 `extern type FILE` 是常态）。
	if prev := a.st.Resolve(name); prev != nil && prev.Kind == SymStruct &&
		prev.Type != nil && prev.Type.Kind == core.TypeExtern {
		return
	}
	a.declareTypeSymbol(&Symbol{
		Name:        name,
		Kind:        SymStruct, // 复用类型符号类：ResolveTypeName 经 sym.Type 返回
		Type:        core.NewExternType(name),
		ExportLevel: core.ExportAll, // C 类型名是全局的（无文件私有）
	}, "extern 类型", ts.Name.GetPos())
}


// collectStmt 收集单个语句的声明
func (a *Analyzer) collectStmt(stmt parser.Stmt) {
	// 按声明所在文件切换 currentFile（多文件包拼接后按真实文件归属）。
	if stmt != nil {
		if f := stmt.GetPos().File; f != "" {
			a.currentFile = f
			a.st.SetActiveFile(f)
		}
	}
	switch s := stmt.(type) {
	case *parser.FnStmt:
		a.collectFnDecl(s)
	case *parser.StructStmt:
		a.collectStructDecl(s)
	case *parser.EnumStmt:
		a.collectEnumDecl(s)
	case *parser.ErrorStmt:
		a.collectErrorDecl(s)
	case *parser.ImplStmt:
		// 泛型 impl 块：登记为模板，具体方法在实例化时注册（规范 §3.3）
		if s.StructName != nil && (len(s.TypeParams) > 0 || strings.Contains(s.StructName.Value, "<")) {
			base, _, _ := splitGenericTypeName(s.StructName.Value)
			if len(s.TypeParams) > 0 {
				seen := make(map[string]bool)
				for _, tp := range s.TypeParams {
					if tp.Name == nil {
						continue
					}
					if seen[tp.Name.Value] {
						a.diags.Error(tp.Name.GetPos(), "类型参数 '%s' 重复定义", tp.Name.Value)
					}
					seen[tp.Name.Value] = true
				}
			}
			// 先给出声明层面的精确诊断（未使用/未声明类型参数），
			// 再做 V1 形态校验；非法形态不得登记，避免方法泄漏到不匹配实例。
			a.checkGenericImplDeclarations(s)
			if !a.validateGenericImplShape(s) {
				return
			}
			a.checkGenericImplMethodDuplicates(s, base)
			a.genericImpls[base] = s
			a.genericImplBlocks[base] = append(a.genericImplBlocks[base], s)
			return
		}
		// `impl Box`：泛型结构体缺少类型实参，必须拒绝
		if s.StructName != nil {
			if sym := a.st.Resolve(s.StructName.Value); sym != nil && sym.GenericStruct != nil {
				a.diags.Error(s.StructName.GetPos(),
					"泛型 impl 的目标必须写类型实参（如 'impl<T> %s<T>'），V1 仅支持全参数 impl",
					s.StructName.Value)
				return
			}
		}
		for _, method := range s.Methods {
			if method.Name == nil {
				continue
			}
			// 方法 key 必须带所属包：跨包同名结构体（net.Conn / tls.Conn）
			// 不能共用裸名 `Conn.Write`。
			fullName := methodKeyForName(a.methodPkg(), s.StructName.Value, method.Name.Value)
			// 记录 fn drop 声明：仅含自定义析构的句柄类型允许自定义 fn clone
			if method.Name.Value == "drop" {
				a.structDropDecls[s.StructName.Value] = true
			}
			// 同一结构体的方法名不能重复（含跨多个 impl 块）
			key := fullName
			if prev, exists := a.methodDecls[key]; exists {
				a.diags.Error(method.GetPos(), "方法 '%s' 重复定义（首次定义于 %s）",
					s.StructName.Value+"."+method.Name.Value, prev.String())
			} else {
				a.methodDecls[key] = method.GetPos()
			}
			// 创建带全名的函数副本
			methodCopy := *method
			methodCopy.Name = &parser.Identifier{Value: fullName}
			a.collectFnDecl(&methodCopy)
		}
	}
}

// collectFnDecl 收集函数声明（不分析函数体）
func (a *Analyzer) collectFnDecl(stmt *parser.FnStmt) {
	if stmt.Name == nil {
		return
	}
	// intrinsic 函数声明只允许出现在标准库中（文档「intrinsic 仅标准库可用」）。
	// 否则用户/第三方包可写 `intrinsic fn exit(code int)` 直接调用 libc，
	// 完全绕开 unsafe 词法门禁与所有内存安全规则。标准库在 nsoar std 预编译时
	// （AllowIntrinsic）或作为导入包装载时（inStdlib）放行。
	if stmt.IsIntrinsic && !a.AllowIntrinsic && !a.inStdlib {
		a.diags.Error(stmt.Name.GetPos(),
			"intrinsic 函数只能由标准库声明（'%s'）：用户代码请使用 unsafe 块配合 mem.* 原语进行底层操作", stmt.Name.Value)
		return
	}
	// linkname 让 Nsoar 实现挂到任意 ABI 符号名上（文档 20_extern.md §6.1）。
	// 只允许标准库——否则用户可劫持运行时/编译器生成的 ABI 符号，
	// 把 `m[k]`、字符串拼接等顶层能力替换成任意实现。
	if stmt.LinkName != "" && !a.AllowIntrinsic && !a.inStdlib {
		a.diags.Error(stmt.Name.GetPos(),
			"linkname 函数只能由标准库声明（'%s'）：它用于把 Nsoar 实现挂到运行时 ABI 符号上", stmt.Name.Value)
		return
	}
	// 「只声明不实现」的非 intrinsic 函数同样只能出现在标准库中。
	// 否则 `fn exit(code int)` 会生成一个外部声明，直接链接到 libc 的同名符号
	// （实测可调用 exit/system），完全绕开内存安全边界——与 intrinsic 是同一个洞
	// 的另一种写法（文档 01_语法/19_unsafe.md §7）。
	// extern 声明是这条规则的**受控版本**：允许写，但类型受限（见 01_语法/20_extern.md）。
	if !stmt.IsIntrinsic && !stmt.IsExtern && stmt.Body == nil && !a.AllowIntrinsic && !a.inStdlib {
		a.diags.Error(stmt.Name.GetPos(),
			"函数 '%s' 缺少函数体：声明外部符号请用 extern fn（见 01_语法/20_extern.md）", stmt.Name.Value)
		return
	}
	if stmt.IsExtern {
		a.checkExternDecl(stmt)
		if prev, exists := a.externFuncs[stmt.Name.Value]; exists {
			// 链接符号是全局的：不同包重复声明同一个 C 符号很自然（等价 C 的
			// 重复声明）。**签名一致**时静默接受；不一致则必须报错，否则调用点
			// 的 ABI 取决于哪个声明先被看到（未定义行为）。
			if !sameExternSignature(prev, stmt) {
				a.diags.Error(stmt.Name.GetPos(),
					"extern 函数 '%s' 的声明与首次声明（%s）签名不一致",
					stmt.Name.Value, prev.GetPos().String())
			}
			return
		}
		a.externFuncs[stmt.Name.Value] = stmt
		// extern 声明豁免 Nsoar 命名规则（C 符号是小写/带下划线的外部名字）
	} else if stmt.Receiver == nil {
		a.checkPackageDeclName(stmt.Name, "函数")
		// 顶层函数不能重名（不支持重载）；重名会在 LLVM 阶段变成符号重定义。
		if prev := a.st.ResolveInCurrent(stmt.Name.Value); prev != nil && prev.Kind == SymFunction {
			a.diags.Error(stmt.Name.GetPos(), "函数 '%s' 重复定义（不支持按参数类型重载）", stmt.Name.Value)
			return
		}
	}

	// 参数名在函数内不能重复
	seenParams := map[string]bool{}
	for _, p := range stmt.Params {
		if p.Name == nil || p.Name.Value == "" {
			continue
		}
		if seenParams[p.Name.Value] {
			a.diags.Error(p.Name.GetPos(), "参数名 '%s' 重复", p.Name.Value)
			continue
		}
		seenParams[p.Name.Value] = true
	}

	// 源码禁止 void 类型：参数与返回类型都不能写 void
	for _, p := range stmt.Params {
		if p.Type != nil && typeNameUsesVoid(p.Type.Value) {
			name := ""
			if p.Name != nil {
				name = p.Name.Value
			}
			a.diags.Error(p.Type.GetPos(), "参数 '%s' 不能使用 void 类型", name)
		}
	}
	for _, rt := range stmt.ReturnTypes {
		if typeNameUsesVoid(rt.Value) {
			a.diags.Error(rt.GetPos(),
				"不能显式使用 'void' 作为返回类型（无返回值请省略 ': 返回类型'）")
		}
	}

	// 程序入口签名：main 必须无参数、无返回类型（02_function.md）
	if stmt.Receiver == nil && stmt.Name.Value == "main" &&
		a.program != nil && a.program.PackageName == "main" {
		if len(stmt.Params) > 0 {
			a.diags.Error(stmt.Name.GetPos(), "main 函数不能有参数")
		}
		if len(stmt.ReturnTypes) > 0 || stmt.ErrorType != nil {
			a.diags.Error(stmt.Name.GetPos(), "main 函数不能声明返回类型")
		}
	}

	// 错误组名属于包级类型名（05_naming.md §3），同样受命名规则约束。
	if stmt.ErrorType != nil {
		for _, group := range declaredErrorTypes(stmt.ErrorType) {
			if _, ok := classifyName(group); !ok {
				a.diags.Error(stmt.ErrorType.GetPos(),
					"错误组名 '%s' 不符合命名规则：全局导出/本包共享的名字不得包含下划线（见 05_naming.md）",
					group)
			}
		}
	}

	// 保存 AST 供参数效果分析（包括泛型：效果分析不依赖类型）
	if _, exists := a.fnAsts[stmt.Name.Value]; !exists {
		a.fnAsts[stmt.Name.Value] = &fnEntry{stmt: stmt}
	}

	// 泛型函数跳过声明收集（类型参数无法解析）。
	// 但类型参数规则（§8.1 未使用）必须在声明处检查。
	if len(stmt.TypeParams) > 0 {
		a.checkGenericDeclarations(stmt)
		if a.RecordTypes {
			for _, tp := range stmt.TypeParams {
				if tp.Name == nil || tp.Constraint == nil {
					continue
				}
				a.declFacts.recordTypeParam(stmt.Name.Value, tp.Name.Value,
					tp.Constraint.Value, a.currentPkg, stmt.GetPos())
			}
		}
		// 错误组名不涉及类型参数：调用处（!>/未消费检查）必须能看到它，
		// 否则泛型函数与错误处理的组合会被误报「未声明错误类型」。
		if stmt.ErrorType != nil {
			if types := declaredErrorTypes(stmt.ErrorType); len(types) > 0 {
				a.funcErrorTypes[stmt.Name.Value] = strings.Join(types, "|")
			}
		}
		// 登记泛型函数声明，供调用处返回类型推断读取形参/返回类型模式（规范 §4）
		a.st.RegisterGenericFunc(stmt.Name.Value, stmt)
		return
	}

	name := stmt.Name.Value

	// 解析参数类型
	var paramTypes []*core.Type
	for _, p := range stmt.Params {
		if p.Type != nil {
			a.checkTypeAccess(p.Type.Value, p.Type.GetPos())
		}
		t := a.resolveTypeNameAt(p.Type.Value, p.Type.GetPos())
		if t == nil {
			t = core.I64Type // 默认类型
		}
		paramTypes = append(paramTypes, t)
	}

	// 解析返回类型。多返回值用 sret ABI：函数符号的返回类型记为 void，
	// 各返回值类型记录在 multiReturns，调用方据此解包。
	resolveRet := func(typeName string) *core.Type {
		if t := a.resolveTypeNameAt(typeName, stmt.GetPos()); t != nil {
			return t
		}
		if sym := a.st.Resolve(typeName); sym != nil && sym.Kind == SymStruct {
			return sym.Type
		}
		// 方法返回枚举类型（`fn self kind() : Token`）：枚举符号与结构体
		// 是并列的类型类符号，漏了枚举会让返回类型退化成 void，
		// 调用点拿不到值（生成非法 IR）。
		if sym := a.st.Resolve(typeName); sym != nil && sym.Kind == SymEnum {
			return sym.Type
		}
		return nil
	}
	for _, rt := range stmt.ReturnTypes {
		a.checkTypeAccess(rt.Value, rt.GetPos())
	}
	retType := core.VoidType
	if len(stmt.ReturnTypes) > 1 {
		var multi []*core.Type
		for _, rt := range stmt.ReturnTypes {
			t := resolveRet(rt.Value)
			if t == nil {
				t = core.I64Type
			}
			multi = append(multi, t)
		}
		a.multiReturns[name] = multi
		retType = core.VoidType
	} else if len(stmt.ReturnTypes) > 0 {
		if t := resolveRet(stmt.ReturnTypes[0].Value); t != nil {
			retType = t
		}
	}

	// 构建函数类型
	funcType := core.NewFuncType(paramTypes, retType)
	// 多返回函数作为值时，类型必须携带 MultiReturns：调用点据此分配 sret
	// 缓冲并解包（与闭包字面量的核心.Type 构造对称）。
	if multi := a.multiReturns[name]; len(multi) > 0 {
		funcType.MultiReturns = multi
	}

	// 判断导出级别
	exportLevel := getExportLevel(name)
	// extern 函数是 C ABI 符号绑定，全局可链接、不受「本文件私有」规则约束：
	// File 置空使 checkFilePrivate 跳过（其名即链接符号，可跨文件/跨包重复声明）。
	declFile := stmt.GetPos().File
	if stmt.IsExtern {
		declFile = ""
	}

	a.st.Define(&Symbol{
		Name:        name,
		Kind:        SymFunction,
		Type:        funcType,
		ExportLevel: exportLevel,
		File:        declFile,
		Pkg:         a.currentPkg,
		Pos:         stmt.GetPos(),
	})
	if a.RecordTypes {
		a.declFacts.recordFunc(stmt, paramTypes, retType, a.currentPkg)
	}

	// 存储错误类型（联合错误类型 `!A !B` 以 '|' 连接存储，规范 §4.4）
	if stmt.ErrorType != nil {
		if types := declaredErrorTypes(stmt.ErrorType); len(types) > 0 {
			a.funcErrorTypes[name] = strings.Join(types, "|")
		}
	}
}

// declaredErrorTypes 展开 `!T` 声明中的错误组名。
// 单一错误类型 → [T]；联合错误类型 `!A !B` → [A, B]（规范 §4.4）。
func declaredErrorTypes(expr parser.Expr) []string {
	switch e := expr.(type) {
	case *parser.Identifier:
		return []string{e.Value}
	case *parser.UnionTypeExpr:
		var out []string
		for _, t := range e.Types {
			out = append(out, declaredErrorTypes(t)...)
		}
		return out
	}
	return nil
}

// registerStructShell 只注册结构体名与空壳类型（不解析字段）。
// 声明收集分成「先壳后字段」两步，才能支持前向引用与自引用
// （struct Node { left Node }：回填字段时壳指针已在符号表中）。
func (a *Analyzer) registerStructShell(stmt *parser.StructStmt) {
	if stmt.Name == nil {
		return
	}
	a.checkPackageDeclName(stmt.Name, "结构体")

	name := stmt.Name.Value
	// 记录声明包：desc 表 key 必须带包名（跨包同名类型会撞 @N 索引）
	declPkg := a.currentPkg
	if declPkg == "" {
		declPkg = a.methodPkg()
	}

	// 泛型结构体：只登记模板，字段类型在实例化时解析（规范 §3.2/§4.4）
	if len(stmt.TypeParams) > 0 {
		params := make([]string, 0, len(stmt.TypeParams))
		seen := make(map[string]bool)
		for _, tp := range stmt.TypeParams {
			if tp.Name == nil {
				continue
			}
			if seen[tp.Name.Value] {
				a.diags.Error(tp.Name.GetPos(), "类型参数 '%s' 重复定义", tp.Name.Value)
				continue
			}
			seen[tp.Name.Value] = true
			params = append(params, tp.Name.Value)
		}
		tmplName := name
		if a.templatePkg != "" {
			// 跨包泛型唯一身份：规范包名.短名（如 lib.Box）
			tmplName = a.templatePkg + "." + name
		}
		tmpl := &GenericStructTemplate{
			Name:       tmplName,
			TypeParams: params,
			Decl:       *stmt,
			Pkg:        a.currentPkg,
			File:       a.currentFile,
			Pos:        stmt.GetPos(),
			Instances:  make(map[string]*Symbol),
		}
		if a.RecordTypes {
			for _, tp := range stmt.TypeParams {
				if tp.Name == nil || tp.Constraint == nil {
					continue
				}
				a.declFacts.recordTypeParam(tmplName, tp.Name.Value,
					tp.Constraint.Value, a.currentPkg, stmt.GetPos())
			}
		}
		a.declareTypeSymbol(&Symbol{
			Name:          name,
			Kind:          SymStruct,
			ExportLevel:   getExportLevel(name),
			GenericStruct: tmpl,
		}, "结构体", stmt.Name.GetPos())
		return
	}

	structType := core.NewStructType(name, nil)
	structType.Pkg = declPkg
	// extern struct：C 布局结构体（文档 20_extern.md §16）。
	if stmt.IsExtern {
		structType.CStruct = true
	}
	exportLevel := getExportLevel(name)
	a.declareTypeSymbol(&Symbol{
		Name:        name,
		Kind:        SymStruct,
		Type:        structType,
		ExportLevel: exportLevel,
	}, "结构体", stmt.Name.GetPos())
}

// collectStructDecl 注册（若尚未注册）并回填字段列表。
func (a *Analyzer) collectStructDecl(stmt *parser.StructStmt) {
	if stmt.Name == nil {
		return
	}
	if a.st.ResolveInCurrent(stmt.Name.Value) == nil {
		a.registerStructShell(stmt)
	}
	if len(stmt.TypeParams) > 0 {
		// 泛型字段在实例化时解析，但类型参数必须被使用（§6）
		a.checkGenericStructDeclarations(stmt)
		return
	}
	sym := a.st.ResolveInCurrent(stmt.Name.Value)
	if sym == nil || sym.Type == nil || sym.Type.Kind != core.TypeStruct {
		return
	}
	if len(sym.Type.Fields) > 0 {
		return // 已回填
	}

	// 回填字段列表（此时自引用的 ResolveTypeName 返回壳指针本身）
	fields := make([]core.StructField, 0, len(stmt.Fields))
	for i, f := range stmt.Fields {
		if f.Type != nil {
			a.checkTypeAccess(f.Type.Value, f.Type.GetPos())
		}
		fieldType := ResolveTypeName(f.Type.Value, a.st)
		if fieldType == nil {
			fieldType = core.I64Type // 未定义类型由 checkStructFieldTypes 报错
		}
		fields = append(fields, core.StructField{
			Name:        f.Name.Value,
			Type:        fieldType,
			ExportLevel: getExportLevel(f.Name.Value),
			Index:       i,
		})
	}
	sym.Type.Fields = fields
	// extern struct（C 布局结构体）：字段只允许 8 字节槽标量 / extern type /
	// 嵌套 extern struct —— 这样 Nsoar 的 8 字节槽布局与 C 结构体一致
	// （无 padding 差异）。宽度不一致（i32 是 4 字节但槽是 8）会错位 → 拒绝。
	if stmt.IsExtern {
		for i, f := range stmt.Fields {
			if i >= len(fields) {
				break
			}
			if ok, why := a.externStructFieldAllowed(fields[i].Type); !ok {
				pos := stmt.GetPos()
				if f.Name != nil {
					pos = f.Name.GetPos()
				}
				a.diags.Error(pos, "extern struct 字段 '%s' 类型不合法：%s", f.Name.Value, why)
			}
		}
	}
	if a.RecordTypes {
		a.declFacts.recordStruct(stmt, sym, a.currentPkg)
	}
}

// externStructFieldAllowed 校验 extern struct 的字段类型：必须是 C 布局
// 无歧义且与 Nsoar 8 字节槽一致的标量 / extern type / 嵌套 extern struct。
func (a *Analyzer) externStructFieldAllowed(t *core.Type) (bool, string) {
	if t == nil {
		return false, ""
	}
	switch t.Kind {
	case core.TypeI64, core.TypeU64, core.TypeF64, core.TypeExtern, core.TypeCStr:
		// 8 字节槽，与 C 的 long long / double / 指针 / char* 一致。
		return true, ""
	case core.TypeI8, core.TypeI16, core.TypeI32,
		core.TypeU8, core.TypeU16, core.TypeU32, core.TypeF32, core.TypeBool:
		// 窄类型：Nsoar 的槽是 8 字节（宽于 C 的 4/2/1）→ 布局不一致，拒绝。
		return false, "窄标量（8 字节槽）与 C 布局不一致；extern struct 字段请用 i64/u64/f64/isize/usize"
	case core.TypeString:
		return false, "string 不能作 extern struct 字段（ARC 不归 C）"
	case core.TypeStruct:
		if t.CStruct {
			return true, ""
		}
		return false, "只能嵌套 extern struct（普通 Nsoar 结构体的布局不由 C 决定）"
	}
	return false, t.String() + " 不能作 extern struct 字段"
}

// checkStructFieldTypes 校验结构体字段类型均已定义。
// 必须在所有类型壳注册完成后调用（支持前向引用）。
func (a *Analyzer) checkStructFieldTypes(program *parser.Program) {
	for _, stmt := range program.Stmts {
		s, ok := stmt.(*parser.StructStmt)
		if !ok || s.Name == nil {
			continue
		}
		for _, f := range s.Fields {
			if f.Type == nil || f.Name == nil {
				continue
			}
			if typeNameUsesVoid(f.Type.Value) {
				a.diags.Error(f.Type.GetPos(), "字段 '%s' 不能使用 void 类型", f.Name.Value)
				continue
			}
			if len(s.TypeParams) > 0 {
				continue // 泛型字段在实例化时解析
			}
			if ResolveTypeName(f.Type.Value, a.st) == nil {
				a.diags.Error(f.Type.GetPos(), "字段 '%s' 的类型 '%s' 未定义",
					f.Name.Value, f.Type.Value)
			}
		}
	}
}

// collectEnumDecl 收集枚举声明（第一遍）
func (a *Analyzer) collectEnumDecl(stmt *parser.EnumStmt) {
	if stmt.Name == nil {
		return
	}
	a.checkPackageDeclName(stmt.Name, "枚举")

	name := stmt.Name.Value
	// 枚举选项的命名级别必须与枚举名同级（05_naming.md §3）。
	a.checkEnumVariantNames(stmt, name)

	// 泛型枚举（D380）：登记为模板，使用处按类型实参惰性实例化出具体枚举类型。
	// 符号本身不直接参与代码生成（与泛型结构体同构）。
	if len(stmt.TypeParams) > 0 {
		var params []string
		seen := map[string]bool{}
		for _, tp := range stmt.TypeParams {
			if tp.Name == nil || seen[tp.Name.Value] {
				continue
			}
			seen[tp.Name.Value] = true
			params = append(params, tp.Name.Value)
		}
		tmplName := name
		if a.templatePkg != "" {
			tmplName = a.templatePkg + "." + name
		}
		tmpl := &GenericEnumTemplate{
			Name:       tmplName,
			TypeParams: params,
			Decl:       *stmt,
			Pkg:        a.currentPkg,
			File:       a.currentFile,
			Pos:        stmt.GetPos(),
			Instances:  make(map[string]*Symbol),
		}
		a.declareTypeSymbol(&Symbol{
			Name:        name,
			Kind:        SymEnum,
			ExportLevel: getExportLevel(name),
			GenericEnum: tmpl,
		}, "枚举", stmt.Name.GetPos())
		return
	}

	// 构建变体列表
	var variants []core.EnumVariant
	for i, v := range stmt.Variants {
		variant := core.EnumVariant{
			Name:  v.Value,
			Index: i,
		}
		// 载荷字段（D331）：声明了 `Variant(field type, ...)` 时解析字段类型。
		// 类型解析放在枚举符号登记之前没有意义（自引用枚举），因此先占位，
		// 收尾阶段再统一解析——见 resolveEnumPayloadTypes。
		if i < len(stmt.Decls) && stmt.Decls[i].HasPayload() {
			for fi, f := range stmt.Decls[i].Fields {
				variant.Fields = append(variant.Fields, core.StructField{
					Name:  f.Name.Value,
					Index: fi,
				})
			}
		}
		variants = append(variants, variant)
	}

	enumType := core.NewEnumType(name, variants)
	enumType.Pkg = a.methodPkg()
	exportLevel := getExportLevel(name)

	a.declareTypeSymbol(&Symbol{
		Name:        name,
		Kind:        SymEnum,
		Type:        enumType,
		ExportLevel: exportLevel,
	}, "枚举", stmt.Name.GetPos())

	// 载荷字段类型必须在枚举名登记之后再解析（允许 `enum Tree { Node(l Tree, r Tree) }`
	// 这类自引用）。延迟到包级收尾统一处理，见 pendingEnumPayloads。
	if stmt.Decls != nil {
		hasPayload := false
		for _, d := range stmt.Decls {
			if d.HasPayload() {
				hasPayload = true
				break
			}
		}
		if hasPayload {
			a.pendingEnumPayloads = append(a.pendingEnumPayloads, pendingEnumPayload{
				stmt: stmt,
				typ:  enumType,
			})
		}
	}
}

// pendingEnumPayload 待解析载荷类型的枚举声明
type pendingEnumPayload struct {
	stmt *parser.EnumStmt
	typ  *core.Type
}

// resolveEnumPayloadTypes 解析所有带载荷枚举的字段类型。
//
// 必须在包内所有类型声明都登记之后调用：载荷字段可以引用同一包中稍后
// 声明的枚举/结构体（`enum Expr { List(items []Expr) }` 甚至自引用）。
func (a *Analyzer) resolveEnumPayloadTypes() {
	for _, p := range a.pendingEnumPayloads {
		if p.typ == nil || p.stmt == nil {
			continue
		}
		for vi := range p.typ.Variants {
			if vi >= len(p.stmt.Decls) || !p.stmt.Decls[vi].HasPayload() {
				continue
			}
			decl := p.stmt.Decls[vi]
			for fi := range p.typ.Variants[vi].Fields {
				if fi >= len(decl.Fields) {
					continue
				}
				typeIdent := decl.Fields[fi].Type
				if typeIdent == nil {
					continue
				}
				t := ResolveTypeName(typeIdent.Value, a.st)
				if t == nil {
					a.diags.Error(typeIdent.GetPos(),
						"枚举变体 '%s.%s' 的载荷字段 '%s' 类型 '%s' 未定义",
						p.typ.Name, p.typ.Variants[vi].Name,
						decl.Fields[fi].Name.Value, typeIdent.Value)
					continue
				}
				p.typ.Variants[vi].Fields[fi].Type = t
			}
		}
	}
	a.pendingEnumPayloads = nil
}

// collectErrorDecl 收集错误类型声明（第一遍）
func (a *Analyzer) collectErrorDecl(stmt *parser.ErrorStmt) {
	if stmt.Name == nil {
		return
	}
	a.checkPackageDeclName(stmt.Name, "错误类型")

	name := stmt.Name.Value

	// 构建错误标签列表（复用枚举变体结构）
	var tags []core.EnumVariant
	for i, t := range stmt.Tags {
		tags = append(tags, core.EnumVariant{
			Name:  t.Value,
			Index: i,
		})
	}

	errType := core.NewEnumType(name, tags)
	errType.Pkg = a.methodPkg()
	exportLevel := getExportLevel(name)

	a.declareTypeSymbol(&Symbol{
		Name:        name,
		Kind:        SymEnum, // 复用枚举符号类型
		Type:        errType,
		ExportLevel: exportLevel,
	}, "错误类型", stmt.Name.GetPos())
}

// ExprTypes 返回 RecordTypes 模式下记录的表达式位置 → 类型串。
func (a *Analyzer) ExprTypes() map[core.SourcePos]string {
	if a.exprTypes == nil {
		return map[core.SourcePos]string{}
	}
	return a.exprTypes
}

// DeclFacts 返回 RecordTypes 模式下记录的声明事实。
func (a *Analyzer) DeclFacts() *DeclFacts {
	if a.declFacts == nil {
		return newDeclFacts()
	}
	return a.declFacts
}

// methodPkg 方法所属的包标识。
//
// 主程序（package main）的 a.currentPkg 故意为空（避免短包名遮蔽），
// 但方法/类型仍需要一个稳定命名空间：否则 `struct Conn` 的方法符号是
// 裸 `Conn_Write`，与导入的 net.Conn.Write 在链接期撞车。这里主程序
// 统一用 "main" 作为方法命名空间。
func (a *Analyzer) methodPkg() string {
	if a.currentPkg != "" {
		return a.currentPkg
	}
	if a.program != nil && a.program.PackageName == "main" {
		return "main"
	}
	return ""
}
