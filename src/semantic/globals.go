package semantic

import (
	"Nsoar/constexpr"
	"Nsoar/core"
	"Nsoar/parser"
	"fmt"
	"path/filepath"
	"strings"
)

// GlobalInfo 顶层值声明（全局常量或全局变量）的语义信息。
type GlobalInfo struct {
	Key       string // 唯一键：pkg + "\x00" + file + "\x00" + name
	Name      string
	Qualified string // 主程序为 Name；包内共享为 pkg.Name
	Pkg       string // "" = 主程序
	File      string
	IsMut     bool
	Type      *core.Type
	TypeSrc   string
	Decl      *parser.ValStmt
	Init      parser.Expr // nil = 零值声明
	Const     *constexpr.Value
	Zero      bool
	DeclOrder int
	// DropType 结构化析构/克隆描述（§8 D3）。
	DropType *core.DropType
	// MultiIndex / MultiNames 顶层多值解包（D300）：
	// `val mut a, b := f()` 会为每个名字建一个 GlobalInfo，它们共享同一个
	// Decl（*parser.ValStmt）与 Init。MultiIndex == 0 的那个负责发起调用并
	// 把各槽写回去，其余只占位（初始化函数里跳过）。
	MultiIndex int
	MultiNames []string
	// IsThreadLocal 线程局部变量（thread_local，规范 19_unsafe.md §5.5）。
	IsThreadLocal bool
	// ThreadLocalABIName thread_local_as 的显式链接符号名（§5.5.1）。
	ThreadLocalABIName string
	// IsExtern 外部全局变量声明（extern val/mut，规范 01_语法/20_extern.md §9）：
	// 由 C 定义、无初始化器、声明名即链接符号名。翻译器发 `external global`
	// 声明而非定义；读写须在 unsafe 内（语义层已检查）。
	IsExtern bool
}

// GlobalEnv 全局值环境（语义层输出，翻译器消费）。
type GlobalEnv struct {
	ByKey        map[string]*GlobalInfo
	ByQualified  map[string]*GlobalInfo
	ByPkgFile    map[string]map[string]*GlobalInfo // pkg+"\x00"+file → name → info
	List         []*GlobalInfo
	PackageOrder []string
}

// GlobalEnv 返回全局值环境。
//
// **别名导入的包**：包级全局值在语义层是按**可见名**（导入别名）登记的
// （`impt cfont "font"` → `gi.Pkg = "cfont"` / `gi.Qualified = "cfont.data"`），
// 而 NIR 翻译器常常用**规范包名**（`font`）去查（`t.currentPkg` 在包体翻译
// 时是规范名）→ 落空 → 全局值的类型丢失（下标访问报「无法确定数组元素类型」，
// 或退化成裸变量引用 → 非法 IR `use of undefined value '%data'`）。
//
// 这里在索引时为「别名包」的全局值**同时**登记一份规范包名的键
// （`font.data` / `font\x00file`），翻译器两种口径都能查到同一个 GlobalInfo。
func (a *Analyzer) GlobalEnv() *GlobalEnv {
	env := &GlobalEnv{
		ByKey:       make(map[string]*GlobalInfo),
		ByQualified: make(map[string]*GlobalInfo),
		ByPkgFile:   make(map[string]map[string]*GlobalInfo),
	}
	// 别名 → 规范名（`cfont` → `font`）
	canonOf := func(pkg string) string {
		if a.pkgAliasCanon == nil {
			return ""
		}
		return a.pkgAliasCanon[pkg]
	}
	addPkgFile := func(pkg, file string, gi *GlobalInfo) {
		pf := pkg + "\x00" + file
		if env.ByPkgFile[pf] == nil {
			env.ByPkgFile[pf] = make(map[string]*GlobalInfo)
		}
		env.ByPkgFile[pf][gi.Name] = gi
	}
	for _, gi := range a.globalList {
		env.ByKey[gi.Key] = gi
		if gi.Qualified != "" {
			env.ByQualified[gi.Qualified] = gi
		}
		// 路径分隔符统一：语义层与翻译器可能分别拿到 `\` 与 `/` 形式，
		// 私有全局值按文件查找时必须使用同一键。
		file := filepath.ToSlash(filepath.Clean(gi.File))
		addPkgFile(gi.Pkg, file, gi)
		// 别名包：补一份规范包名的键（翻译器用规范名查）。
		if canon := canonOf(gi.Pkg); canon != "" && canon != gi.Pkg {
			addPkgFile(canon, file, gi)
			if gi.Qualified != "" {
				// `cfont.data` → 也登记 `font.data`
				suffix := strings.TrimPrefix(gi.Qualified, gi.Pkg+".")
				if suffix != gi.Qualified {
					if _, exists := env.ByQualified[canon+"."+suffix]; !exists {
						env.ByQualified[canon+"."+suffix] = gi
					}
				}
			}
		}
		env.List = append(env.List, gi)
	}
	env.PackageOrder = append(env.PackageOrder, a.pkgOrder...)
	return env
}

// collectGlobalVals 预注册主程序的顶层 val（常量和变量）。
// 类型/函数/结构体已收集完毕，因此注解与前向引用可解析。
func (a *Analyzer) collectGlobalVals(program *parser.Program) {
	order := 0
	for _, stmt := range program.Stmts {
		vs, ok := stmt.(*parser.ValStmt)
		if !ok {
			continue
		}
		order++
		if len(vs.Names) != 1 {
			a.collectMultiGlobalVal(vs, order)
			continue
		}
		name := vs.Names[0]
		a.checkPackageDeclName(name, "变量")
		if vs.IsThreadLocal {
			a.checkThreadLocalDecl(vs)
		}
		kind := SymConstant
		if vs.IsMut {
			kind = SymVariable
		}
		gi := &GlobalInfo{
			Key:                globalKey(a.currentPkg, a.currentFile, name.Value),
			Name:               name.Value,
			Qualified:          qualifiedGlobal(a.currentPkg, name.Value),
			Pkg:                a.currentPkg,
			File:               a.currentFile,
			IsMut:              vs.IsMut,
			Decl:               vs,
			DeclOrder:          order,
			IsThreadLocal:      vs.IsThreadLocal,
			ThreadLocalABIName: vs.ThreadLocalABIName,
			IsExtern:           vs.IsExtern,
		}
		// extern 变量声明（§9）：由 C 定义，声明名即链接符号名。单独处理：
		// 类型白名单、无初始化、登记到 externVars、跳过普通全局初始化。
		if vs.IsExtern {
			a.collectExternVar(vs, gi)
			continue
		}
		if vs.ThreadLocalABIName != "" && !a.inStdlib && !a.AllowIntrinsic {
			a.diags.Error(vs.GetPos(),
				"thread_local_as 只能由标准库声明（它绑定的是运行时 ABI 符号）")
		}
		if len(vs.Types) > 0 && vs.Types[0] != nil {
			gi.TypeSrc = vs.Types[0].Value
			if typeNameUsesVoid(gi.TypeSrc) {
				a.diags.Error(vs.Types[0].GetPos(), "不能声明 void 类型的全局变量")
				gi.Type = core.I64Type
			} else {
				gi.Type = ResolveTypeName(gi.TypeSrc, a.st)
			}
		}
		if len(vs.Values) > 0 {
			gi.Init = vs.Values[0]
			// embed 声明的初始化器只是空值占位（规范 21_embed.md §2），
			// 内容由文件提供。这里不能按普通表达式校验——否则
			// `embed("x") val A []T = []` 会报「空数组字面量必须提供元素类型」，
			// 而它其实有类型标注（Types[0]）。
			if vs.EmbedPattern == "" && gi.Type == nil {
				if al, ok := gi.Init.(*parser.ArrayLit); ok && len(al.Elems) == 0 && al.TypeHint == nil {
					a.diags.Error(gi.Init.GetPos(),
						"空数组字面量必须提供元素类型（如 []int{} 或显式类型标注）")
				}
			}
		}
		if len(vs.Values) == 0 && gi.Type == nil {
			a.diags.Error(vs.GetPos(), "全局声明需要初始值或类型标注")
			continue
		}
		if len(vs.Values) == 0 && gi.Type != nil {
			if isHandleType(gi.Type) {
				a.diags.Error(vs.GetPos(), "%s 句柄没有零值，必须初始化", gi.Type)
				continue
			}
			if structContainsHandle(gi.Type, map[string]bool{}) {
				a.diags.Error(vs.GetPos(), "%s 含句柄字段，不能用零值声明", gi.Type)
				continue
			}
			gi.Zero = true
		}
		if !a.st.Define(&Symbol{
			Name:        name.Value,
			Kind:        kind,
			Type:        gi.Type,
			IsMut:       vs.IsMut,
			ExportLevel: getExportLevel(name.Value),
			Pkg:         gi.Pkg,
			File:        gi.File,
			Pos:         name.GetPos(),
			Global:      gi,
		}) {
			a.diags.Error(name.GetPos(), "变量 '%s' 已在当前作用域中定义", name.Value)
			continue
		}
		a.globalList = append(a.globalList, gi)
		a.mainGlobals = append(a.mainGlobals, gi)
		a.globalByNode[vs.ID] = gi
	}
}

// finalizeGlobals 求值常量、推断变量类型、检查初始化顺序。
func (a *Analyzer) finalizeGlobals() {
	// 1. 常量求值（含前向引用/循环检测）。
	for _, gi := range a.mainGlobals {
		if gi.IsMut {
			continue
		}
		if _, err := a.evalGlobalConst(gi); err != nil {
			a.reportConstErr(err)
		}
	}
	// 2. 变量类型推断（固定点；允许前向引用）。
	for progress := true; progress; {
		progress = false
		for _, gi := range a.mainGlobals {
			if !gi.IsMut || gi.Type != nil {
				continue
			}
			if gi.Init == nil {
				continue
			}
			t := InferExprType(gi.Init, a.st)
			if t != nil && t.Kind != core.TypeVoid {
				gi.Type = t
				if sym := a.st.Resolve(gi.Name); sym != nil {
					sym.Type = t
				}
				progress = true
			}
		}
	}
	for _, gi := range a.mainGlobals {
		if gi.Type == nil {
			if gi.IsMut {
				a.diags.Error(gi.Decl.GetPos(),
					"无法推断全局变量 '%s' 的类型，请写出类型标注", gi.Name)
			}
			continue
		}
		gi.DropType = a.dropTypeOf(gi.Type)
	}
	// 变量初始化顺序不在语义层计算：翻译器在 NIR 调用图上统一推导
	// （D414；见 nir/gen/translator_globals.go buildGlobalInitFunctions）。
}

// collectPackageGlobals 预注册导入包的顶层 val，并在包作用域内求值/推断。
func (a *Analyzer) collectPackageGlobals(pkg string, files []packageSourceFile) {
	savedPkg, savedFile := a.currentPkg, a.currentFile
	defer func() { a.currentPkg, a.currentFile = savedPkg, savedFile }()
	a.currentPkg = pkg

	shared := make(map[string]*GlobalInfo)    // 包内共享/导出名
	perFile := make(map[string][]*GlobalInfo) // 文件 → 该文件声明的全局值（含共享）
	order := 0
	for _, f := range files {
		a.currentFile = f.path
		for _, stmt := range f.program.Stmts {
			vs, ok := stmt.(*parser.ValStmt)
			if !ok || len(vs.Names) != 1 {
				if ok {
					a.diags.Error(vs.GetPos(), "顶层 val 只能由编译期常量初始化，不能解包多返回值；多个顶层值请分别声明，或用 val ( a := 1  b := 2 ) 块")
				}
				continue
			}
			order++
			name := vs.Names[0]
			gi := &GlobalInfo{
				Key:                globalKey(pkg, f.path, name.Value),
				Name:               name.Value,
				Pkg:                pkg,
				File:               f.path,
				IsMut:              vs.IsMut,
				Decl:               vs,
				DeclOrder:          order,
				IsThreadLocal:      vs.IsThreadLocal,
				ThreadLocalABIName: vs.ThreadLocalABIName,
				IsExtern:           vs.IsExtern,
			}
			// extern 全局变量（§9）：由 C 定义、无初始化、声明名即链接符号名。
			// 走与主包相同的 collectExternVar（类型白名单 / unsafe 门禁 / 登记），
			// 但包内还需登记包作用域符号（下方 enter 会用 perFile/shared）。
			if vs.IsExtern {
				level := getExportLevel(name.Value)
				if level != core.ExportNone {
					gi.Qualified = pkg + "." + name.Value
				}
				a.collectExternVar(vs, gi)
				perFile[f.path] = append(perFile[f.path], gi)
				if gi.Qualified != "" {
					shared[name.Value] = gi
					if !a.st.Define(&Symbol{
						Name:        gi.Qualified,
						Kind:        SymVariable,
						Type:        gi.Type,
						IsMut:       vs.IsMut,
						ExportLevel: level,
						Pkg:         pkg,
						File:        f.path,
						Pos:         name.GetPos(),
						Global:      gi,
					}) {
						a.diags.Error(name.GetPos(), "包 '%s' 内重复声明 '%s'", pkg, name.Value)
					}
				}
				continue
			}
			if vs.IsThreadLocal {
				a.checkThreadLocalDecl(vs)
			}
			level := getExportLevel(name.Value)
			if level != core.ExportNone {
				gi.Qualified = pkg + "." + name.Value
			}
			if len(vs.Types) > 0 && vs.Types[0] != nil {
				gi.TypeSrc = vs.Types[0].Value
				if typeNameUsesVoid(gi.TypeSrc) {
					a.diags.Error(vs.Types[0].GetPos(), "不能声明 void 类型的全局变量")
					gi.Type = core.I64Type
				} else {
					gi.Type = ResolveTypeName(gi.TypeSrc, a.st)
				}
			}
			if len(vs.Values) > 0 {
				gi.Init = vs.Values[0]
			}
			if len(vs.Values) == 0 && gi.Type == nil {
				a.diags.Error(vs.GetPos(), "全局声明需要初始值或类型标注")
				continue
			}
			if len(vs.Values) == 0 && gi.Type != nil {
				if isHandleType(gi.Type) || structContainsHandle(gi.Type, map[string]bool{}) {
					a.diags.Error(vs.GetPos(), "%s 没有零值，必须初始化", gi.Type)
					continue
				}
				gi.Zero = true
			}
			if gi.Qualified != "" {
				if !a.st.Define(&Symbol{
					Name:        gi.Qualified,
					Kind:        symbolKindForGlobal(vs.IsMut),
					Type:        gi.Type,
					IsMut:       vs.IsMut,
					ExportLevel: level,
					Pkg:         pkg,
					File:        f.path,
					Pos:         name.GetPos(),
					Global:      gi,
				}) {
					a.diags.Error(name.GetPos(), "包 '%s' 内重复声明 '%s'", pkg, name.Value)
					continue
				}
			}
			a.globalList = append(a.globalList, gi)
			a.globalByNode[vs.ID] = gi
			perFile[f.path] = append(perFile[f.path], gi)
			if gi.Qualified != "" {
				shared[name.Value] = gi
			}
		}
	}

	// 每个文件一个作用域：共享名 + 本文件私有名
	enter := func(file string) {
		a.currentFile = file
		a.st.EnterScope("__pkgvals_" + pkg + "_" + sanitizePath(file))
		// 包内函数短名（类型推断需要被调函数的返回类型）
		for _, f := range files {
			for _, stmt := range f.program.Stmts {
				if fn, ok := stmt.(*parser.FnStmt); ok && fn.Name != nil {
					if a.st.ResolveInCurrent(fn.Name.Value) != nil {
						continue
					}
					qualified := pkg + "." + fn.Name.Value
					if core.IsFilePrivateName(fn.Name.Value) {
						// 私有函数只对声明文件可见；同名函数取本文件的内部符号
						if f.path != file {
							continue
						}
						qualified = core.FilePrivateQualifiedName(pkg, file, fn.Name.Value)
					}
					if sym := a.st.Resolve(qualified); sym != nil {
						a.st.Define(&Symbol{
							Name: fn.Name.Value, Kind: sym.Kind, Type: sym.Type,
							ExportLevel: sym.ExportLevel, Pkg: sym.Pkg, File: sym.File,
						})
					}
				}
			}
		}
		for name, gi := range shared {
			a.defineGlobalShort(name, gi)
		}
		for _, gi := range perFile[file] {
			a.defineGlobalShort(gi.Name, gi)
		}
	}
	for _, f := range files {
		enter(f.path)
		for _, gi := range perFile[f.path] {
			if !gi.IsMut {
				if _, err := a.evalGlobalConst(gi); err != nil {
					a.reportConstErr(err)
				}
			}
		}
		a.st.ExitScope()
	}
	// 变量类型推断：跨文件固定点（每轮在各文件作用域内推断）
	for progress := true; progress; {
		progress = false
		for _, f := range files {
			enter(f.path)
			for _, gi := range perFile[f.path] {
				if gi.IsMut && gi.Type == nil && gi.Init != nil {
					if t := InferExprType(gi.Init, a.st); t != nil && t.Kind != core.TypeVoid {
						gi.Type = t
						progress = true
					}
				}
			}
			a.st.ExitScope()
		}
	}
	// 把推断出的类型同步回限定符号（跨包引用/可见性检查使用）
	for _, gi := range a.globalList {
		if gi.Pkg != pkg || gi.Qualified == "" {
			continue
		}
		if sym := a.st.Resolve(gi.Qualified); sym != nil {
			sym.Type = gi.Type
		}
	}
	for _, gi := range a.globalList {
		if gi.Pkg != pkg {
			continue
		}
		if gi.Type == nil {
			if gi.IsMut {
				a.diags.Error(gi.Decl.GetPos(), "无法推断全局变量 '%s' 的类型，请写出类型标注", gi.Name)
			}
			continue
		}
		gi.DropType = a.dropTypeOf(gi.Type)
	}
	// 包内顺序同样由翻译器按 NIR 调用图推导（D414）。
	if !containsString(a.pkgOrder, pkg) {
		a.pkgOrder = append(a.pkgOrder, pkg)
	}
}

func (a *Analyzer) defineGlobalShort(name string, gi *GlobalInfo) {
	if a.st.ResolveInCurrent(name) != nil {
		return
	}
	a.st.Define(&Symbol{
		Name:        name,
		Kind:        symbolKindForGlobal(gi.IsMut),
		Type:        gi.Type,
		IsMut:       gi.IsMut,
		ExportLevel: getExportLevel(name),
		Pkg:         gi.Pkg,
		File:        gi.File,
		Pos:         gi.Decl.GetPos(),
		Global:      gi,
	})
}

func symbolKindForGlobal(isMut bool) SymbolKind {
	if isMut {
		return SymVariable
	}
	return SymConstant
}

func sanitizePath(p string) string {
	var b strings.Builder
	for _, r := range p {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9') || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

func containsString(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// analyzeGlobalVal 第二遍对顶层 val 的初始化检查（类型/挂起/修饰符）。
func (a *Analyzer) analyzeGlobalVal(gi *GlobalInfo) {
	if gi.IsMut && gi.Init != nil {
		a.analyzeGlobalInitializer(gi)
	}
}

// analyzeGlobalInitializer 检查全局变量初始化表达式。
func (a *Analyzer) analyzeGlobalInitializer(gi *GlobalInfo) {
	prevFunc := a.currentFunc
	prevScope := a.scopeDepth
	prevCross := a.crossModifierAllowed
	a.currentFunc = ""
	a.scopeDepth = 1 // 初始化函数是隐式根 scope（允许 spawn）
	a.crossModifierAllowed++

	a.analyzeExpr(gi.Init)

	// 初始化在主线程、main 之前同步执行：禁止可能挂起的调用。
	if a.exprHasSuspend(gi.Init) {
		a.diags.Error(gi.Init.GetPos(),
			"全局初始化不得包含可能挂起的调用（初始化在 main 之前同步执行）")
	}
	// 显式类型兼容检查
	if gi.Type != nil {
		if it := InferExprType(gi.Init, a.st); it != nil && it.Kind != core.TypeVoid {
			declaredEmptyMap := false
			if ml, ok := gi.Init.(*parser.MapLit); ok && len(ml.Keys) == 0 && gi.Type.Kind == core.TypeMap {
				declaredEmptyMap = true
			}
			if !declaredEmptyMap && !gi.Type.Equals(it) && !a.isTypeCompatible(it, gi.Type) &&
				!a.literalCompatHandled(gi.Init, gi.Type, gi.Init.GetPos()) {
				a.diags.Error(gi.Init.GetPos(),
					"声明类型不兼容: 不能将 '%s' 初始化为 '%s'", it, gi.Type)
			}
		}
	}
	a.crossModifierAllowed = prevCross
	a.scopeDepth = prevScope
	a.currentFunc = prevFunc
}

// --- 常量求值 ---

func (a *Analyzer) evalGlobalConst(gi *GlobalInfo) (*constexpr.Value, error) {
	if gi.Const != nil {
		return gi.Const, nil
	}
	switch a.constState[gi] {
	case 1:
		return nil, constexpr.Errorf(gi.Decl.GetPos(), "全局常量循环引用: %s", gi.Name)
	case 2:
		if gi.Const == nil {
			return nil, constexpr.Errorf(gi.Decl.GetPos(), "全局常量 '%s' 求值失败", gi.Name)
		}
		return gi.Const, nil
	}
	a.constState[gi] = 1
	defer func() {
		if gi.Const != nil {
			a.constState[gi] = 2
		} else {
			delete(a.constState, gi)
		}
	}()
	// embed("pat") 声明（21_embed.md）：初始化器为空，内容是文件。
	// 必须在下面的 Init==nil / Eval 分支之前处理——否则会被当成
	// 「无初始化器」走 ZeroValue 路径，得到零值而不是文件内容。
	if gi.Decl != nil && gi.Decl.EmbedPattern != "" {
		stmt := gi.Decl
		typeName := ""
		if len(stmt.Types) == 1 && stmt.Types[0] != nil {
			typeName = stmt.Types[0].Value
		}
		v, err := a.evalEmbedConst(stmt, typeName, gi.File)
		if err != nil {
			return nil, err
		}
		gi.Const = v
		if gi.Type == nil {
			gi.Type = v.Type
		}
		if sym := a.st.Resolve(gi.Name); sym != nil && sym.Type == nil {
			sym.Type = gi.Type
		}
		return gi.Const, nil
	}
	if !gi.IsMut && gi.Type == nil && gi.Init != nil {
		// 常量类型由值决定；先求值再回填
	}
	if gi.Init == nil {
		zv, err := constexpr.ZeroValue(gi.Type)
		if err != nil {
			return nil, constexpr.Errorf(gi.Decl.GetPos(), "%v", err)
		}
		gi.Const = &zv
	} else {
		v, err := constexpr.Eval(gi.Init, &globalConstEnv{a: a})
		if err != nil {
			return nil, err
		}
		if gi.Type != nil {
			cv, err := constexpr.Convert(v, gi.Type, gi.Init.GetPos())
			if err != nil {
				return nil, err
			}
			v = cv
		}
		gi.Const = &v
	}
	if gi.Type == nil && gi.Const != nil {
		gi.Type = gi.Const.Type
	}
	if sym := a.st.Resolve(gi.Name); sym != nil && sym.Type == nil {
		sym.Type = gi.Type
	}
	return gi.Const, nil
}

// reportConstErr 把常量求值错误转成诊断。
func (a *Analyzer) reportConstErr(err error) {
	if ce, ok := err.(*constexpr.Error); ok {
		a.diags.Error(ce.Pos, "%s", ce.Msg)
		return
	}
	a.diags.Error(core.SourcePos{}, "%v", err)
}

// globalConstEnv 常量求值环境。
type globalConstEnv struct{ a *Analyzer }

func (e *globalConstEnv) LookupConst(name string) (constexpr.Value, bool, error) {
	sym := e.a.st.Resolve(name)
	if sym == nil {
		return constexpr.Value{}, false, constexpr.Errorf(core.SourcePos{}, "未定义的标识符 '%s'", name)
	}
	if sym.Kind != SymConstant || sym.Global == nil {
		return constexpr.Value{}, false, nil
	}
	v, err := e.a.evalGlobalConst(sym.Global)
	if err != nil {
		return constexpr.Value{}, false, err
	}
	return *v, true, nil
}

func (e *globalConstEnv) LookupQualifiedConst(pkg, name string) (constexpr.Value, bool, error) {
	sym := e.a.st.Resolve(pkg + "." + name)
	if sym == nil || sym.Kind != SymConstant || sym.Global == nil {
		return constexpr.Value{}, false, nil
	}
	v, err := e.a.evalGlobalConst(sym.Global)
	if err != nil {
		return constexpr.Value{}, false, err
	}
	return *v, true, nil
}

func (e *globalConstEnv) ResolveType(name string) *core.Type {
	return ResolveTypeName(name, e.a.st)
}

func globalKey(pkg, file, name string) string {
	return fmt.Sprintf("%s\x00%s\x00%s", pkg, file, name)
}

func qualifiedGlobal(pkg, name string) string {
	if pkg == "" {
		return name
	}
	return pkg + "." + name
}

// checkThreadLocalDecl 校验 thread_local 声明的合法形态（规范 §5.5）：
// 必须 mut、类型不得有堆所有者语义、初始化必须是编译期常量。
func (a *Analyzer) checkThreadLocalDecl(vs *parser.ValStmt) {
	if vs.ThreadLocalABIName != "" {
		// ABI 名必须是合法 C 标识符，且不得重复（否则两个 TLS 变量落到同一符号）
		if !isValidCIdent(vs.ThreadLocalABIName) {
			a.diags.Error(vs.GetPos(),
				"thread_local_as 的符号名 '%s' 不是合法的 C 标识符（字母/数字/下划线，不能以数字开头）",
				vs.ThreadLocalABIName)
		}
		if a.tlsABINames == nil {
			a.tlsABINames = make(map[string]bool)
		}
		if a.tlsABINames[vs.ThreadLocalABIName] {
			a.diags.Error(vs.GetPos(),
				"thread_local_as 的符号名 '%s' 重复声明", vs.ThreadLocalABIName)
		}
		a.tlsABINames[vs.ThreadLocalABIName] = true
	}
	if !vs.IsMut {
		a.diags.Error(vs.GetPos(), "thread_local 变量必须声明为 mut")
	}
	if len(vs.Types) == 0 || vs.Types[0] == nil {
		a.diags.Error(vs.GetPos(), "thread_local 变量必须有显式类型标注")
		return
	}
	typ := ResolveTypeName(vs.Types[0].Value, a.st)
	if typ == nil {
		return // 类型未定义由常规校验报错
	}
	if threadLocalTypeForbidden(typ) {
		a.diags.Error(vs.Types[0].GetPos(),
			"thread_local 变量不得使用带所有者的类型 '%s'（线程局部值没有确定的销毁点，会泄漏或双重释放）；可用指针或标量", typ.String())
	}
	if len(vs.Values) > 0 && vs.Values[0] != nil {
		if _, err := a.evalGlobalConst(&GlobalInfo{
			Key: "thread_local_" + vs.Names[0].Value, Name: vs.Names[0].Value,
			Decl: vs, Init: vs.Values[0], Type: typ,
		}); err != nil {
			a.diags.Error(vs.Values[0].GetPos(),
				"thread_local 变量只能用编译期常量初始化（线程局部值没有确定的初始化时机）")
		}
	}
}

// threadLocalTypeForbidden 判断类型是否有堆所有者语义（不能作线程局部变量）。
func threadLocalTypeForbidden(t *core.Type) bool {
	if t == nil {
		return false
	}
	switch t.Kind {
	case core.TypeString, core.TypeArray, core.TypeMap, core.TypeStruct,
		core.TypeEnum, core.TypeFunc, core.TypeTask, core.TypeChan, core.TypeShared:
		return true
	}
	return false
}

// isValidCIdent 判断是否是合法的 C 标识符（thread_local_as 的 ABI 名要求）。
func isValidCIdent(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		if r == '_' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
			continue
		}
		if i > 0 && r >= '0' && r <= '9' {
			continue
		}
		return false
	}
	return true
}

// collectMultiGlobalVal 顶层多值解包 `val mut a, b := f()`（D300）。
//
// 顶层 `val` 必须是编译期常量表达式，因此解包只对**全局变量**（val mut）
// 有意义——它的初始化器允许任意表达式（含函数调用）。
func (a *Analyzer) collectMultiGlobalVal(vs *parser.ValStmt, order int) {
	if !vs.IsMut {
		a.diags.Error(vs.GetPos(), "顶层 val 只能由编译期常量初始化，不能解包多返回值；多个顶层值请分别声明，或用 val ( a := 1  b := 2 ) 块")
		return
	}
	if len(vs.Values) != 1 {
		a.diags.Error(vs.GetPos(), "顶层多值声明的初始化必须是一个函数调用")
		return
	}
	call, ok := vs.Values[0].(*parser.CallExpr)
	if !ok {
		a.diags.Error(vs.GetPos(), "顶层多值声明的初始化必须是一个函数调用")
		return
	}
	types, _, okRet := a.multiReturnTypes(call)
	if !okRet || len(types) != len(vs.Names) {
		a.diags.Error(vs.GetPos(), "顶层多值声明的名字数量与被调函数的返回值数量不一致")
		return
	}
	names := make([]string, len(vs.Names))
	for i, n := range vs.Names {
		names[i] = n.Value
	}
	for i, n := range vs.Names {
		name := n.Value
		a.checkPackageDeclName(n, "变量")
		gi := &GlobalInfo{
			Key:        globalKey(a.currentPkg, a.currentFile, name),
			Name:       name,
			Qualified:  qualifiedGlobal(a.currentPkg, name),
			Pkg:        a.currentPkg,
			File:       a.currentFile,
			IsMut:      true,
			Type:       types[i],
			Decl:       vs,
			Init:       vs.Values[0],
			DeclOrder:  order,
			MultiIndex: i,
			MultiNames: names,
		}
		if !a.st.Define(&Symbol{
			Name:        name,
			Kind:        SymVariable,
			Type:        gi.Type,
			IsMut:       true,
			ExportLevel: getExportLevel(name),
			Pkg:         gi.Pkg,
			File:        gi.File,
			Pos:         n.GetPos(),
			Global:      gi,
		}) {
			a.diags.Error(n.GetPos(), "变量 '%s' 已在当前作用域中定义", name)
			continue
		}
		a.globalList = append(a.globalList, gi)
		a.mainGlobals = append(a.mainGlobals, gi)
	}
}

// collectExternVar 处理 extern 全局变量声明（文档 01_语法/20_extern.md §9）。
//
// 与普通全局声明不同：由 C 定义、无初始化器、声明名即链接符号名。这里
// 做类型白名单、登记符号（供读写点解析）、登记到 externVars（供 unsafe
// 门禁与只读检查），并**跳过**普通全局初始化路径（不发 zeroinitializer）。
func (a *Analyzer) collectExternVar(vs *parser.ValStmt, gi *GlobalInfo) {
	name := vs.Names[0]
	pos := name.GetPos()
	// 类型：extern 变量必须显式声明类型，且在白名单内。
	if len(vs.Types) == 0 || vs.Types[0] == nil {
		return // 解析器已报「必须写类型」
	}
	gi.TypeSrc = vs.Types[0].Value
	if typeNameUsesVoid(gi.TypeSrc) {
		a.diags.Error(vs.Types[0].GetPos(), "extern 变量不能声明 void 类型")
		gi.Type = core.I64Type
	} else {
		a.checkTypeAccess(gi.TypeSrc, vs.Types[0].GetPos())
		gi.Type = ResolveTypeName(gi.TypeSrc, a.st)
	}
	if gi.Type != nil {
		// 规范 §9.2：extern 变量白名单不含 string——裸符号不是 Nsoar 的
		// ARC 字符串（没有 rc/len 头），按 string 读会越界解释内存。
		if gi.Type.Kind == core.TypeString {
			a.diags.Error(vs.Types[0].GetPos(),
				"extern 变量 '%s' 不能是 string（裸符号不归 Nsoar ARC 管理）；请声明 ptr 并在 Nsoar 侧构造字符串", name.Value)
		} else if ok, why := externTypeAllowed(gi.Type); !ok {
			a.diags.Error(vs.Types[0].GetPos(),
				"extern 变量 '%s' 的类型不合法：%s", name.Value, why)
		}
	}
	// 跨包重复声明：符号名全局唯一（等价 C 的重复声明）。**先**查 externVars：
	// 已有同符号时只校验签名一致性，不再 Define（避免跨包作用域同名冲突）。
	if prev, ok := a.externVars[name.Value]; ok {
		same := prev.Type != nil && gi.Type != nil && prev.Type.Equals(gi.Type) && prev.IsMut == gi.IsMut
		if !same {
			a.diags.Error(pos,
				"extern 变量 '%s' 的声明与首次声明（%s）不一致（类型或读写性不同）",
				name.Value, prev.Decl.GetPos().String())
			return
		}
		// 一致：本声明也进 globalList（各编译单元的翻译器据此发 external
		// 声明），但符号表只保留首个（调用方按名字解析到它即可）。
		a.globalList = append(a.globalList, gi)
		a.globalByNode[vs.ID] = gi
		return
	}
	// 符号登记（声明名 = 链接符号名，豁免命名规则）。
	if !a.st.Define(&Symbol{
		Name:   name.Value,
		Kind:   SymVariable,
		Type:   gi.Type,
		IsMut:  vs.IsMut,
		Pkg:    gi.Pkg,
		File:   gi.File,
		Pos:    pos,
		Global: gi,
	}) {
		a.diags.Error(pos, "extern 变量 '%s' 已在当前作用域中定义", name.Value)
		return
	}
	a.externVars[name.Value] = gi
	a.globalList = append(a.globalList, gi)
	a.globalByNode[vs.ID] = gi
}
