package semantic

import (
	"Nsoar/core"
	"Nsoar/parser"
	"strings"
)

// ============================================================================
// 符号表 — 嵌套作用域的符号管理
// ============================================================================

// SymbolKind 符号种类
type SymbolKind int

const (
	SymVariable SymbolKind = iota // 变量
	SymConstant                   // 常量（val 不可变）
	SymFunction                   // 函数
	SymStruct                     // 结构体类型
	SymEnum                       // 枚举类型
	SymPackage                    // 包
	SymBuiltin                    // 内置函数
)

// Symbol 符号信息
type Symbol struct {
	Name        string
	Kind        SymbolKind
	Type        *core.Type
	ExportLevel core.ExportLevel
	IsParam     bool   // 是否为函数参数
	IsIterVar   bool   // 是否为 for-in 遍历/索引变量（不可变）
	IsMut       bool   // 是否可变绑定
	Pkg         string // 声明所属包（空 = 主程序）
	File        string // 声明所在文件（用于文件私有可见性）
	Pos         core.SourcePos

	// ---- 泛型模板信息（仅泛型结构体上的符号使用，规范 generics.md §3.2）----
	// GenericStruct 指向泛型结构体模板的声明；带这些字段的符号本身不直接参与
	// 代码生成，实例化时按类型实参惰性生成具体类型与成员符号。
	GenericStruct *GenericStructTemplate

	// GenericEnum 指向泛型枚举模板（D380）。与 GenericStruct 同构：
	// 符号本身不参与代码生成，使用处按类型实参惰性实例化出具体枚举类型。
	GenericEnum *GenericEnumTemplate

	// ---- 通道元素类型推断（并发规范 ESC语法与语义.md §2.5）----
	// 未写 Chan<T> 注解的 `val ch := chan.new(cap)` 先按 int64 占位，
	// 由同一函数内首个 send 的实参类型确定元素类型；确定后回填声明 AST，
	// 翻译器据此选择通道元素描述符。DeclVal/DeclIndex 用于回填。
	ChanPending bool
	DeclVal     *parser.ValStmt
	DeclIndex   int

	// Global 顶层值声明的语义信息（全局常量/变量；局部变量为 nil）。
	Global *GlobalInfo
}

// GenericStructTemplate 泛型结构体模板
type GenericStructTemplate struct {
	Name       string   // 结构体名（不含类型参数）
	TypeParams []string // 类型参数名列表
	Decl       parser.StructStmt
	Pkg        string
	File       string
	Pos        core.SourcePos
	// Templates 已实例化的具体类型（源码规范名，如 Box<int>）
	Instances map[string]*Symbol
}

// GenericEnumTemplate 泛型枚举模板（D380）。
type GenericEnumTemplate struct {
	Name       string   // 枚举名（不含类型参数）
	TypeParams []string // 类型参数名列表
	Decl       parser.EnumStmt
	Pkg        string
	File       string
	Pos        core.SourcePos
	// Instances 已实例化的具体枚举类型（源码规范名，如 Maybe<int> → Symbol）
	Instances map[string]*Symbol
}

// Scope 作用域
type Scope struct {
	symbols  map[string]*Symbol
	parent   *Scope
	level    int    // 作用域层级（0=全局）
	funcName string // 所属函数名（空表示全局）
}

// SymbolTable 符号表
type SymbolTable struct {
	global  *Scope
	current *Scope
	level   int
	// 泛型类型参数绑定栈（类型参数名 → 具体类型名），规范 generics.md §3。
	// 特化分析期间压入；ResolveTypeName 借此把 `T` 解析为具体类型。
	typeParamBindings []map[string]string
	// 泛型实例化回调（按需生成结构体/成员符号），可为 nil
	onGenericInstantiate func(tmpl *GenericStructTemplate, args []string) *Symbol
	// 泛型枚举实例化回调（D380）：按需生成具体枚举类型符号，可为 nil
	onGenericEnumInstantiate func(tmpl *GenericEnumTemplate, args []string) *Symbol
	// 泛型函数声明（函数名 → AST）。泛型函数没有具体签名，
	// 不进入普通符号表；类型推断需要读取形参/返回类型模式。
	genericFuncs map[string]*parser.FnStmt
	// spawn 多返回值：SpawnExpr 节点 → 隐藏结果结构体类型。
	// InferExprType 是包级函数（只有 st 参数），表必须挂在 st 上。
	spawnResultStructs map[core.NodeID]*core.Type
	// 结构体字面量的实例类型名（节点 → 规范名）。
	// 泛型函数的 Body AST 被各单态化版本共享：改写 e.Name 会让 Box<int>
	// 泄漏到 Box<string> 的分析中。这里旁路记录，AST 保持源码原样。
	structLitNames map[*parser.StructLit]string
	// 包级短类型名覆盖表：包名 → (短名 → 本包声明的类型符号)。
	// 不同包可以导出同名类型（如两个包都有 Color），短名不能跨包使用；
	// 解析限定名之外的短名时，当前包自己的类型必须优先于其他包的全局短名。
	pkgShortTypes map[string]map[string]*Symbol
	activePkg     string
	// activeFile 当前分析的文件绝对路径（用于「本文件私有」跨文件可见性检查）。
	activeFile string
	// suppressFilePrivate 临时关闭「本文件私有」跨文件检查（多源文件合并成
	// 一个编译单元时使用，见 checkFilePrivate 的说明）。
	suppressFilePrivate bool
	// diags 诊断收集器（可为 nil）。Resolve 命中本文件私有符号且跨文件引用时
	// 通过它报错（05_naming.md §4：同包其他文件不能使用本文件私有符号）。
	diags *core.Diagnostics
	// reportedFilePrivate 已报过「跨文件访问本文件私有」的名字集合，避免重复报。
	reportedFilePrivate map[string]bool
}

// SetActiveFile 设置当前分析文件的绝对路径（本文件私有可见性检查用）。
func (st *SymbolTable) SetActiveFile(file string) {
	st.activeFile = file
}

// SetSuppressFilePrivate 开关「本文件私有」跨文件检查。
//
// 多源文件合并成一个编译单元（CompilePackage / CompileSourcePackage）
// 时打开：合并语义下它们本就是一个整体，文件边界不该限制可见性。
func (st *SymbolTable) SetSuppressFilePrivate(v bool) {
	st.suppressFilePrivate = v
}

// SetDiags 注入诊断收集器（Resolve 中报文件私有违规）。
func (st *SymbolTable) SetDiags(d *core.Diagnostics) {
	st.diags = d
}

// SetActivePackage 设置当前解析上下文所属的包（空 = 主程序）。
// 短类型名解析优先使用该包自己的声明。
func (st *SymbolTable) SetActivePackage(pkg string) {
	st.activePkg = pkg
}

// ActivePackage 返回当前解析上下文所属的包。
func (st *SymbolTable) ActivePackage() string {
	return st.activePkg
}

// SetPackageShortType 登记包级短类型名（本包内解析优先）。
func (st *SymbolTable) SetPackageShortType(pkg, name string, sym *Symbol) {
	if st.pkgShortTypes == nil {
		st.pkgShortTypes = make(map[string]map[string]*Symbol)
	}
	if st.pkgShortTypes[pkg] == nil {
		st.pkgShortTypes[pkg] = make(map[string]*Symbol)
	}
	st.pkgShortTypes[pkg][name] = sym
}

// ResolveGlobal 仅在全局作用域查找符号（忽略包短名覆盖与局部作用域）。
func (st *SymbolTable) ResolveGlobal(name string) *Symbol {
	if sym, ok := st.global.symbols[name]; ok {
		return sym
	}
	return nil
}

// SetStructLitType 记录结构体字面量在当前分析遍中的实例类型名。
func (st *SymbolTable) SetStructLitType(lit *parser.StructLit, name string) {
	if st.structLitNames == nil {
		st.structLitNames = make(map[*parser.StructLit]string)
	}
	st.structLitNames[lit] = name
}

// StructLitType 查询结构体字面量已解析的实例类型名。
func (st *SymbolTable) StructLitType(lit *parser.StructLit) (string, bool) {
	if st == nil || st.structLitNames == nil {
		return "", false
	}
	name, ok := st.structLitNames[lit]
	return name, ok
}

// NewSymbolTable 创建新的符号表
func NewSymbolTable() *SymbolTable {
	global := &Scope{
		symbols: make(map[string]*Symbol),
		parent:  nil,
		level:   0,
	}
	return &SymbolTable{
		global:       global,
		current:      global,
		level:        0,
		genericFuncs:       make(map[string]*parser.FnStmt),
		spawnResultStructs: make(map[core.NodeID]*core.Type),
	}
}

// RegisterGenericFunc 登记泛型函数声明（供类型推断使用）
func (st *SymbolTable) RegisterGenericFunc(name string, stmt *parser.FnStmt) {
	if st.genericFuncs == nil {
		st.genericFuncs = make(map[string]*parser.FnStmt)
	}
	st.genericFuncs[name] = stmt
}

// GenericFunc 查询泛型函数声明
func (st *SymbolTable) GenericFunc(name string) *parser.FnStmt {
	if st.genericFuncs == nil {
		return nil
	}
	if def := st.genericFuncs[name]; def != nil {
		return def
	}
	// 跨包调用：调用点写的是 `lib.Unwrap` 或短名 `Unwrap`，
	// 而登记键是规范限定名。按后缀匹配兜底。
	for key, def := range st.genericFuncs {
		if def == nil {
			continue
		}
		if strings.HasSuffix(key, "."+name) || strings.HasSuffix(name, "."+key) {
			return def
		}
	}
	return nil
}

// EnterScope 进入新作用域
func (st *SymbolTable) EnterScope(funcName string) {
	st.level++
	st.current = &Scope{
		symbols:  make(map[string]*Symbol),
		parent:   st.current,
		level:    st.level,
		funcName: funcName,
	}
}

// ExitScope 退出当前作用域
func (st *SymbolTable) ExitScope() {
	if st.current.parent != nil {
		st.current = st.current.parent
		st.level--
	}
}

// Define 在当前作用域定义符号
func (st *SymbolTable) Define(sym *Symbol) bool {
	if _, exists := st.current.symbols[sym.Name]; exists {
		return false // 当前作用域已存在同名符号
	}
	st.current.symbols[sym.Name] = sym
	return true
}

// DefineAs 以指定键在当前作用域定义符号（支持遮蔽：
// 键为源码名，Symbol.Name 为唯一内部名，引用解析后可重写为内部名）
func (st *SymbolTable) DefineAs(key string, sym *Symbol) bool {
	if _, exists := st.current.symbols[key]; exists {
		return false
	}
	st.current.symbols[key] = sym
	return true
}

// DefineGlobal 在全局作用域定义符号（泛型实例化生成的具体类型/成员使用）
func (st *SymbolTable) DefineGlobal(key string, sym *Symbol) {
	st.global.symbols[key] = sym
}

// BindTypeParams 压入一层类型参数绑定（泛型特化分析）
func (st *SymbolTable) BindTypeParams(bindings map[string]string) {
	st.typeParamBindings = append(st.typeParamBindings, bindings)
}

// UnbindTypeParams 弹出最近一层类型参数绑定
func (st *SymbolTable) UnbindTypeParams() {
	if n := len(st.typeParamBindings); n > 0 {
		st.typeParamBindings = st.typeParamBindings[:n-1]
	}
}

// ResolveTypeParam 查询类型参数绑定的具体类型名
func (st *SymbolTable) ResolveTypeParam(name string) (string, bool) {
	for i := len(st.typeParamBindings) - 1; i >= 0; i-- {
		if v, ok := st.typeParamBindings[i][name]; ok {
			return v, true
		}
	}
	return "", false
}

// Resolve 在当前作用域链中查找符号。
// 命中全局作用域时，当前包的短类型名覆盖表优先：两个包可以各自导出
// 同名类型，包内代码必须解析到自己包的类型，而不是先加载的包。
func (st *SymbolTable) Resolve(name string) *Symbol {
	scope := st.current
	for scope != nil {
		if sym, ok := scope.symbols[name]; ok {
			if scope == st.global && st.activePkg != "" {
				if overlay := st.pkgShortTypes[st.activePkg]; overlay != nil {
					if own := overlay[name]; own != nil {
						return own
					}
				}
			}
			if scope == st.global {
				st.checkFilePrivate(sym, name)
			}
			return sym
		}
		scope = scope.parent
	}
	if st.activePkg != "" {
		if overlay := st.pkgShortTypes[st.activePkg]; overlay != nil {
			if own := overlay[name]; own != nil {
				st.checkFilePrivate(own, name)
				return own
			}
		}
	}
	return nil
}

// checkFilePrivate 检查一个**包级**符号是否被跨文件访问本文件私有符号
// （05_naming.md §4：同包其他文件不能使用本文件私有符号）。
//
// 仅对包级符号生效：局部变量/形参 File 为空、ExportLevel 为默认，不受影响。
func (st *SymbolTable) checkFilePrivate(sym *Symbol, name string) {
	if st.diags == nil || st.activeFile == "" || sym == nil {
		return
	}
	// 多源文件合并成一个编译单元（标准库包 / 运行时内核）：文件私有
	// 可见性边界不存在。各语句仍带自己的 Pos.File（诊断要能指出文件），
	// 但「同包跨文件」这个概念在合并语义下不适用。
	if st.suppressFilePrivate {
		return
	}
	// 编译器生成名（`__` 前缀 internal/intrinsic）豁免（05_naming.md §3）。
	if strings.HasPrefix(sym.Name, "__") || strings.HasPrefix(name, "__") {
		return
	}
	// 包限定名（pkg.sym，含 internal/intrinsic 的跨包解析 pkg.__x）不是
	// 「同包跨文件访问本文件私有」，跳过（跨包可见性由 checkTypeAccess /
	// checkValueAccess 单独校验）。
	if strings.Contains(name, ".") {
		return
	}
	if sym.File == "" || sym.File == st.activeFile {
		return
	}
	if sym.ExportLevel != core.ExportNone {
		return
	}
	// extern 全局变量（extern val/mut）是 C 符号绑定，全局可链接、
	// 不受「本文件私有」约束（可跨文件/跨包重复声明同一 C 符号）。
	if sym.Global != nil && sym.Global.IsExtern {
		return
	}
	key := sym.File + "\x00" + name
	if st.reportedFilePrivate == nil {
		st.reportedFilePrivate = make(map[string]bool)
	}
	if st.reportedFilePrivate[key] {
		return
	}
	st.reportedFilePrivate[key] = true
	st.diags.Error(sym.Pos,
		"符号 '%s' 是文件私有（全小写，仅本文件可见），不能从其他文件访问（见 05_naming.md §4）",
		name)
}

// ResolveInCurrent 仅在当前作用域查找符号
func (st *SymbolTable) ResolveInCurrent(name string) *Symbol {
	if sym, ok := st.current.symbols[name]; ok {
		return sym
	}
	return nil
}

// IsGlobal 是否在全局作用域
func (st *SymbolTable) IsGlobal() bool {
	return st.level == 0
}

// IsInFunction 是否在函数内部
func (st *SymbolTable) IsInFunction() bool {
	scope := st.current
	for scope != nil {
		if scope.funcName != "" {
			return true
		}
		scope = scope.parent
	}
	return false
}

// CurrentFuncName 获取当前函数名
func (st *SymbolTable) CurrentFuncName() string {
	scope := st.current
	for scope != nil {
		if scope.funcName != "" {
			return scope.funcName
		}
		scope = scope.parent
	}
	return ""
}

// CurrentScope 获取当前作用域
func (st *SymbolTable) CurrentScope() *Scope {
	return st.current
}

// AllSymbols 获取当前作用域的所有符号（用于未使用变量检查）
func (st *SymbolTable) AllSymbols() []*Symbol {
	var result []*Symbol
	seen := make(map[string]bool)
	scope := st.current
	for scope != nil {
		for name, sym := range scope.symbols {
			if !seen[name] {
				result = append(result, sym)
				seen[name] = true
			}
		}
		scope = scope.parent
	}
	return result
}

// EachTypeSymbol 遍历所有已知的类型符号（结构体/枚举，含导入包）。
//
// 用途：MAL §6.1 单一判据——语义层把「区域所有者」预计算成表交给翻译层，
// 翻译层不再自己递归推导（此前 `isMoveStructNIR` 复刻了一份判据）。
// 覆盖全局作用域与包级短名覆盖表（跨包同名类型以符号指针去重）。
func (st *SymbolTable) EachTypeSymbol(fn func(sym *Symbol)) {
	seen := make(map[*Symbol]bool)
	visit := func(sym *Symbol) {
		if sym == nil || seen[sym] || !isTypeSymbolKind(sym.Kind) || sym.Type == nil {
			return
		}
		seen[sym] = true
		fn(sym)
	}
	for _, sym := range st.global.symbols {
		visit(sym)
	}
	for _, byName := range st.pkgShortTypes {
		for _, sym := range byName {
			visit(sym)
		}
	}
}
