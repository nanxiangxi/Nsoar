package semantic

import (
	"Nsoar/core"
	"Nsoar/lexer"
	"Nsoar/module"
	"Nsoar/parser"
	"os"
	"path/filepath"
	"strings"
)

// ============================================================================
// 包符号加载与包内可见性
//
// 两阶段：
//  1. 注册阶段：解析包内所有文件，注册限定符号（pkg.Name），不分析函数体；
//  2. 分析阶段：逐文件建立非限定名作用域并分析函数体。
//     可见性按 05_naming.md：
//       - 全局导出 / 本包共享 → 包内所有文件可见
//       - 本文件私有（全小写）→ 仅声明所在文件可见
// ============================================================================

// packageSourceFile 已注册的包源文件（保留 AST 供分析阶段使用）
type packageSourceFile struct {
	path    string
	program *parser.Program
}

// loadPackageSymbols 加载 import 的包（先注册所有文件，再分析）。
// pos 指向 import 语句，importerFile 为发起导入的源文件（嵌套导入时是包内文件）。
func (a *Analyzer) loadPackageSymbols(importPath, pkgName string, pos core.SourcePos, importerFile string) {
	// 注册包符号：嵌套导入（包的包依赖）也经由此路径，
	// 包名符号必须可见（否则包限定调用/类型推断整体失效）
	a.st.Define(&Symbol{Name: pkgName, Kind: SymPackage})

	if a.loadedPkgs == nil {
		a.loadedPkgs = make(map[string]bool)
	}
	// 以 importPath + pkgName 为键：同一包用不同别名导入时都要注册
	key := importPath + "\x00" + pkgName

	resolved, err := a.resolvePackage(importPath, importerFile)
	if err != nil {
		a.diags.Error(pos, "无法解析导入 \"%s\": %v", importPath, err)
		return
	}

	// 记录当前装载的包是否为标准库：只有标准库可声明 intrinsic（见 collectFnDecl）。
	// 嵌套导入会各自设置/恢复，互不干扰。
	savedInStdlib := a.inStdlib
	a.inStdlib = resolved.Type == module.PkgStdlib
	defer func() { a.inStdlib = savedInStdlib }()

	// 导入别名 → 规范包名（`impt ccss "soar/css"` 时 ccss → css）：
	// fnAsts/paramEffects 的键用可见名，而 NIR 调用点用规范名查效果表。
	if pkgName != "" && resolved.Name != "" && pkgName != resolved.Name {
		if a.pkgAliasCanon == nil {
			a.pkgAliasCanon = make(map[string]string)
		}
		a.pkgAliasCanon[pkgName] = resolved.Name
	}

	// import 环检测必须先于 loaded 检查：加载中的包早已标记 loaded
	// （A→B→A 时若先查 loaded 会把环静默截断）。按解析后的规范目录判定，
	// 同一包用不同路径/别名导入也能识别。
	if a.pkgLoading[resolved.Dir] {
		chain := append(append([]string(nil), a.pkgStack...), importPath)
		a.diags.Error(pos, "包循环依赖: %s", strings.Join(chain, " → "))
		return
	}
	if a.loadedPkgs[key] {
		return
	}
	a.pkgLoading[resolved.Dir] = true
	a.pkgStack = append(a.pkgStack, importPath)
	defer func() {
		delete(a.pkgLoading, resolved.Dir)
		if len(a.pkgStack) > 0 {
			a.pkgStack = a.pkgStack[:len(a.pkgStack)-1]
		}
	}()
	a.loadedPkgs[key] = true

	var files []packageSourceFile
	nsrFiles, err := a.packageSourceFiles(resolved)
	if err != nil {
		a.diags.Error(pos, "读取包 \"%s\" 失败: %v", importPath, err)
		return
	}
	for _, nsrFile := range nsrFiles {
		if program := a.parsePackageFile(nsrFile, pkgName); program != nil {
			files = append(files, packageSourceFile{path: nsrFile, program: program})
		}
	}
	a.checkPackageDeclNames(importPath, resolved.Name, files)
	// 类型 → 别名 → 函数签名 → 全局值 → 函数体。
	// 类型/别名必须先于函数签名注册，否则 `fn GetColor() : Color`
	// 或 `fn GetID() : ExportedID` 会被当成返回 void（跨包导出的枚举/别名）。
	a.registerPackageTypeShells(pkgName, resolved.Name, files)
	a.registerPackageTypeAliases(pkgName, files)
	for _, f := range files {
		a.registerPackageFileDecls(pkgName, resolved.Name, f.path, f.program)
	}
	// 全局值：所有文件注册完毕后统一求值/推断/排序
	a.collectPackageGlobals(pkgName, files)
	// 包体分析发生在主程序效果表计算之前（导入阶段），这里先为本轮已登记的
	// 函数（含本包与其他已加载包）算一次参数效果；否则包内调用一律按保守
	// 移动处理，把只读参数误报成所有权转移。主程序声明收集完成后
	// Analyze 会再算一次覆盖全部函数。
	a.computeParamEffects()
	a.computeMutParamEscapes()
	a.analyzePackageFiles(pkgName, resolved.Name, files)
}

// parsePackageFile 解析单个包文件，并递归加载其导入包（不注册/分析本文件声明）。
func (a *Analyzer) parsePackageFile(nsrFile, pkgName string) *parser.Program {
	// 注册窗口的包/文件上下文（类型级可见性检查用）
	savedPkg, savedFile := a.currentPkg, a.currentFile
	a.currentPkg, a.currentFile = pkgName, nsrFile
	defer func() { a.currentPkg, a.currentFile = savedPkg, savedFile }()

	src, err := os.ReadFile(nsrFile)
	if err != nil {
		return nil
	}

	tokens := lexer.Tokenize(string(src), nsrFile)
	program, parseDiags := parser.Parse(tokens, nsrFile)
	if parseDiags != nil && parseDiags.HasErrors() {
		// 包内语法错误不能静默丢弃：否则会退化成“符号未定义”的间接错误
		a.diags.Merge(parseDiags)
		if a.pkgParseErrFiles == nil {
			a.pkgParseErrFiles = make(map[string]bool)
		}
		a.pkgParseErrFiles[nsrFile] = true
	}
	if program == nil {
		return nil
	}

	// 递归加载该文件导入的包（函数签名可能引用其类型）。
	// 嵌套导入以当前包文件为导入方，解析到它最近的项目/包清单。
	for _, imp := range program.Imports {
		subName := extractPackageName(imp.Path)
		if imp.Alias != nil {
			subName = imp.Alias.Value
		}
		a.loadPackageSymbols(imp.Path, subName, imp.GetPos(), nsrFile)
	}

	// 跨包泛型结构体/impl 现已支持（D192）：模板与 impl 块在包注册期登记，
	// 实例化在导入方按「规范包名.短名」唯一身份单态化（见 S1.2/S1.3/S1.4）。
	// 缓存已解析的 AST：翻译器必须复用**同一个实例**（NodeID 绑定 markers）。
	if a.pkgFileASTs != nil {
		a.pkgFileASTs[nsrFile] = program
	}
	return program
}

// resolvePackage 解析导入路径：优先使用注入的 Loader（与构建完全一致）。
func (a *Analyzer) resolvePackage(importPath, importerFile string) (*module.ResolvedPackage, error) {
	if a.pkgLoader != nil {
		return a.pkgLoader.ResolveImport(importPath, importerFile)
	}
	// 兼容路径：按最近的 nsoar.mod 取模块名
	if !a.modLoaded {
		a.modLoaded = true
		src := importerFile
		if src == "" {
			src = a.filePath
		}
		if modFile, err := module.FindModFileFromSource(src); err == nil {
			if mod, err := module.ParseModFile(modFile); err == nil {
				a.modName = mod.Name
			}
		}
	}
	return module.Resolve(importPath, a.modName, importerFile)
}

// packageSourceFiles 返回包内参与编译的源文件。
func (a *Analyzer) packageSourceFiles(resolved *module.ResolvedPackage) ([]string, error) {
	if a.pkgLoader != nil {
		return a.pkgLoader.SourceFiles(resolved)
	}
	return findNsrFiles(resolved.Dir), nil
}

// checkPackageDeclNames 校验包内文件的 package 声明：
//   - 非 main 包名必须等于解析后目录/导入路径末段
//   - 同目录所有文件必须声明同一个包
func (a *Analyzer) checkPackageDeclNames(importPath, expected string, files []packageSourceFile) {
	first := ""
	firstFile := ""
	for _, f := range files {
		decl := f.program.PackageName
		if first == "" {
			first, firstFile = decl, f.path
		} else if decl != first {
			a.diags.Error(core.SourcePos{File: f.path, Line: 1},
				"包 \"%s\" 内包名不一致: %s 声明为 '%s'，%s 声明为 '%s'",
				importPath, firstFile, first, f.path, decl)
			continue
		}
		if expected != "" && expected != "main" && decl != expected {
			a.diags.Error(core.SourcePos{File: f.path, Line: 1},
				"包名 '%s' 与导入路径 \"%s\" 的末段 '%s' 不一致", decl, importPath, expected)
		}
	}
}

// registerPackageTypeShells 注册包内全部结构体壳与枚举，再统一回填结构体字段。
// 类型必须先于函数签名注册：签名/别名可能引用枚举或跨文件的前向声明。
//
// 本包类型登记在一个独立作用域中：不同包可以导出同名类型（如两个包都有
// Color），包内短名必须解析到自己包的类型，不能被先加载的包抢走。
func (a *Analyzer) registerPackageTypeShells(pkgName, canonicalPkg string, files []packageSourceFile) {
	savedPkg, savedFile := a.currentPkg, a.currentFile
	savedActive := a.st.ActivePackage()
	savedTemplatePkg := a.templatePkg
	a.currentPkg, a.currentFile = pkgName, ""
	a.st.SetActivePackage(pkgName)
	// 包加载期：泛型结构体模板名以「规范包名.短名」限定（跨包唯一身份）
	a.templatePkg = canonicalPkg
	defer func() {
		a.currentPkg, a.currentFile = savedPkg, savedFile
		a.st.SetActivePackage(savedActive)
		a.templatePkg = savedTemplatePkg
	}()

	a.st.EnterScope("__pkg_types_" + pkgName)
	defer a.st.ExitScope()

	// **别名占位**：类型别名的名字必须在结构体字段解析之前就可见。
	// 否则包内 `type Color color.Color` 之后写 `struct Theme { bg Color }`
	// 时，字段类型解析（第二轮 collectStructDecl）看不到别名 → 落到导入
	// 包的短名/报「必须使用包限定名」。主程序是「先 collectTypeAliases
	// 再注册结构体壳」，包加载路径此前顺序相反（先 shells 后 aliases）。
	// 这里先登记一个占位符号（Type 稍后由 registerPackageTypeAliases 回填）。
	for _, f := range files {
		a.currentPkg, a.currentFile = pkgName, f.path
		for _, stmt := range f.program.Stmts {
			ta, ok := stmt.(*parser.TypeAliasStmt)
			if !ok || ta.Name == nil || ta.Name.Value == "" {
				continue
			}
			if a.st.ResolveInCurrent(ta.Name.Value) != nil {
				continue
			}
			a.st.Define(&Symbol{
				Name:        ta.Name.Value,
				Kind:        SymStruct, // 与主程序一致：别名按结构体符号处理
				ExportLevel: getExportLevel(ta.Name.Value),
				Pkg:         pkgName,
				File:        f.path,
			})
		}
	}

	for _, f := range files {
		a.currentPkg, a.currentFile = pkgName, f.path
		for _, stmt := range f.program.Stmts {
			switch s := stmt.(type) {
			case *parser.StructStmt:
				if s.Name == nil {
					continue
				}
				if a.st.ResolveInCurrent(s.Name.Value) == nil {
					a.registerStructShell(s)
				}
			case *parser.EnumStmt:
				if s.Name == nil {
					continue
				}
				if a.st.ResolveInCurrent(s.Name.Value) == nil {
					a.collectEnumDecl(s)
				}
			case *parser.ExternTypeStmt:
				// 第三方/内部包的 `extern type NAME`：与主程序同样登记为类型符号
				// （否则包内引用该类型名解析失败，例如 `fn Open() : FILE`）。
				if s.Name == nil || s.Name.Value == "" {
					continue
				}
				a.collectExternTypeDecl(s)
			case *parser.InterfaceStmt:
				// 接口可跨包使用：登记限定名 pkg.Interface，并保留短名
				// 作为兼容键（不带包限定时按首个登记者解析）。
				if s.Name == nil || s.Name.Value == "" {
					continue
				}
				qualified := pkgName + "." + s.Name.Value
				if _, exists := a.interfaceDefs[qualified]; !exists {
					a.interfaceDefs[qualified] = s.Methods
				}
				if _, exists := a.interfaceDefs[s.Name.Value]; !exists {
					a.interfaceDefs[s.Name.Value] = s.Methods
				}
				a.interfaceNames[qualified] = true
				a.interfaceNames[s.Name.Value] = true
				if canonicalPkg != "" && canonicalPkg != pkgName {
					a.interfaceNames[canonicalPkg+"."+s.Name.Value] = true
				}
			}
			if name := declTypeName(stmt); name != "" {
				if sym := a.st.ResolveInCurrent(name); sym != nil &&
					sym.Pkg == "" && sym.File == "" {
					sym.Pkg, sym.File = pkgName, f.path
				}
			}
		}
	}

	// 第二轮：回填字段（此时包内全部类型名已就绪，支持前向引用）
	//
	// **别名目标必须在回填字段之前解析**：`type Color color.Color` 的占位
	// 符号此时 Type 还是 nil，若直接回填字段，`struct Theme { bg Color }`
	// 会把字段类型解析成 i64（ResolveTypeName 对 Type==nil 的符号返回 nil
	// → 兜底 I64Type）。主程序是「先 collectTypeAliases 再 collectStmt」，
	// 包路径必须同样先别名后字段。
	a.resolvePackageTypeAliasTargets(pkgName, files)
	for _, f := range files {
		a.currentPkg, a.currentFile = pkgName, f.path
		for _, stmt := range f.program.Stmts {
			if s, ok := stmt.(*parser.StructStmt); ok {
				a.collectStructDecl(s)
			}
		}
	}

	a.publishPackageTypes(pkgName, canonicalPkg, files)
}

// resolvePackageTypeAliasTargets 在**当前作用域**（registerPackageTypeShells
// 的 `__pkg_types_<pkg>` 作用域）里解析包内类型别名的目标类型，回填到
// 预登记的占位符号上。
//
// 占位符号在 registerPackageTypeShells 开头登记（Name+Kind+Pkg+File，
// Type 为 nil）；这里按「多轮收敛」（别名可引用别名）把 Type 填上。
// 目标解析失败（未定义/非导出/循环）→ 诊断，占位符号保持 Type==nil
// （字段回填会把它当 i64 并另报类型错误，与主程序旧行为一致）。
func (a *Analyzer) resolvePackageTypeAliasTargets(pkgName string, files []packageSourceFile) {
	type pendingAlias struct {
		file string
		stmt *parser.TypeAliasStmt
	}
	var pending []pendingAlias
	for _, f := range files {
		for _, stmt := range f.program.Stmts {
			if ta, ok := stmt.(*parser.TypeAliasStmt); ok && ta.Name != nil && ta.Target != nil {
				pending = append(pending, pendingAlias{file: f.path, stmt: ta})
			}
		}
	}
	for progress := true; progress && len(pending) > 0; {
		progress = false
		var next []pendingAlias
		for _, p := range pending {
			a.currentPkg, a.currentFile = pkgName, p.file
			a.checkPackageDeclName(p.stmt.Name, "类型别名")
			a.checkTypeAccess(p.stmt.Target.Value, p.stmt.Target.GetPos())
			target := ResolveTypeName(p.stmt.Target.Value, a.st)
			if target == nil {
				next = append(next, p)
				continue
			}
			if sym := a.st.ResolveInCurrent(p.stmt.Name.Value); sym != nil && sym.Type == nil {
				sym.Type = target
			}
			progress = true
		}
		pending = next
	}
	for _, p := range pending {
		a.diags.Error(p.stmt.Name.GetPos(), "类型别名 '%s' 的目标类型 '%s' 未定义",
			p.stmt.Name.Value, p.stmt.Target.Value)
	}
}

// declTypeName 返回结构体/枚举声明的类型名（其他声明返回空串）。
func declTypeName(stmt parser.Stmt) string {
	switch s := stmt.(type) {
	case *parser.StructStmt:
		if s.Name != nil {
			return s.Name.Value
		}
	case *parser.EnumStmt:
		if s.Name != nil {
			return s.Name.Value
		}
	case *parser.ExternTypeStmt:
		// extern type（外部句柄类型）也要被包内类型发布流程认作类型名）。
		if s.Name != nil {
			return s.Name.Value
		}
	}
	return ""
}

// publishPackageTypes 把独立作用域中登记的本包类型发布到：
//   - 全局限定名 pkg.Name（跨包注解/可见性检查）
//   - 本包短名覆盖表（包内代码解析自己的短名）
//   - 全局短名（仅当没有被其他包/主程序占用，用于跨包短名错误诊断）
func (a *Analyzer) publishPackageTypes(pkgName, canonicalPkg string, files []packageSourceFile) {
	seen := make(map[string]bool)
	for _, f := range files {
		for _, stmt := range f.program.Stmts {
			name := ""
			kind := SymStruct
			switch s := stmt.(type) {
			case *parser.StructStmt:
				if s.Name == nil {
					continue
				}
				name = s.Name.Value
				kind = SymStruct
			case *parser.EnumStmt:
				if s.Name == nil {
					continue
				}
				name = s.Name.Value
				kind = SymEnum
			case *parser.ExternTypeStmt:
				// extern type 也要发布（跨包用 `pkg.FILE` 或短名都能解析）。
				if s.Name == nil {
					continue
				}
				name = s.Name.Value
				kind = SymStruct
			default:
				continue
			}
			sym := a.st.ResolveInCurrent(name)
			if sym == nil {
				continue
			}
			if sym.Pkg == "" && sym.File == "" {
				sym.Pkg, sym.File = pkgName, f.path
			}
			if seen[name] {
				continue // 同包重复共享声明由 analyzePackageFiles 统一诊断
			}
			seen[name] = true
			a.st.SetPackageShortType(pkgName, name, sym)
			if a.st.ResolveGlobal(name) == nil {
				a.st.DefineGlobal(name, sym)
			}
			qualified := pkgName + "." + name
			pubSym := &Symbol{
				Name:          qualified,
				Kind:          kind,
				Type:          sym.Type,
				GenericStruct: sym.GenericStruct, // 跨包泛型模板：Type 为 nil，但需发布以供 ResolveTypeName
				GenericEnum:   sym.GenericEnum,   // 跨包泛型枚举模板（D381）：同样 Type 可能符号化，需发布
				ExportLevel:   sym.ExportLevel,
				Pkg:           pkgName,
				File:          sym.File,
			}
			if (sym.Type != nil || sym.GenericStruct != nil || sym.GenericEnum != nil) && a.st.ResolveGlobal(qualified) == nil {
				a.st.DefineGlobal(qualified, pubSym)
			}
			// 规范名与别名不同：同时发布规范限定键（嵌套包按规范名书写也能解析）
			if canonicalPkg != "" && canonicalPkg != pkgName {
				canonKey := canonicalPkg + "." + name
				if (sym.Type != nil || sym.GenericStruct != nil || sym.GenericEnum != nil) && a.st.ResolveGlobal(canonKey) == nil {
					a.st.DefineGlobal(canonKey, &Symbol{
						Name:          canonKey,
						Kind:          kind,
						Type:          sym.Type,
						GenericStruct: sym.GenericStruct,
						GenericEnum:   sym.GenericEnum,
						ExportLevel:   sym.ExportLevel,
						Pkg:           canonicalPkg,
						File:          sym.File,
					})
				}
			}
		}
	}
}

// registerPackageTypeAliases 包级别名统一解析（多轮收敛，支持别名引用别名）。
// 必须在函数签名注册之前完成：`fn GetID() : ExportedID` 依赖别名已解析。
func (a *Analyzer) registerPackageTypeAliases(pkgName string, files []packageSourceFile) {
	type pendingAlias struct {
		file string
		stmt *parser.TypeAliasStmt
	}
	var pending []pendingAlias
	for _, f := range files {
		for _, stmt := range f.program.Stmts {
			if ta, ok := stmt.(*parser.TypeAliasStmt); ok && ta.Name != nil && ta.Target != nil {
				pending = append(pending, pendingAlias{file: f.path, stmt: ta})
			}
		}
	}

	savedPkg, savedFile := a.currentPkg, a.currentFile
	savedActive := a.st.ActivePackage()
	a.st.SetActivePackage(pkgName)
	defer func() {
		a.currentPkg, a.currentFile = savedPkg, savedFile
		a.st.SetActivePackage(savedActive)
	}()

	// 别名与包内类型在同一独立作用域解析：短名优先本包声明。
	a.st.EnterScope("__pkg_alias_" + pkgName)
	defer a.st.ExitScope()

	var resolved []pendingAlias
	for progress := true; progress && len(pending) > 0; {
		progress = false
		var next []pendingAlias
		for _, p := range pending {
			a.currentPkg, a.currentFile = pkgName, p.file
			a.checkPackageDeclName(p.stmt.Name, "类型别名")
			a.checkTypeAccess(p.stmt.Target.Value, p.stmt.Target.GetPos())
			target := ResolveTypeName(p.stmt.Target.Value, a.st)
			if target == nil {
				next = append(next, p)
				continue
			}
			name := p.stmt.Name.Value
			// 同文件重复类型名报错；同包跨文件的私有同名别名各自解析，
			// 共享/导出重名由重复声明扫描统一诊断。
			if prev := a.st.ResolveInCurrent(name); prev != nil {
				if isTypeSymbolKind(prev.Kind) && prev.File == p.file && prev.Type != nil {
					// 已有**已定型**的同包类型（结构体/枚举壳、另一个别名）→ 重名
					a.diags.Error(p.stmt.Name.GetPos(),
						"类型别名名 '%s' 与已定义的类型重名", name)
				} else if prev.Type == nil && prev.Pkg == pkgName && prev.File == p.file {
					// 本轮在 registerPackageTypeShells 里立的**占位符号**
					// （Type 为空）：回填目标类型即可，不算重名。
					prev.Type = target
				}
			} else {
				a.declareTypeSymbol(&Symbol{
					Name:        name,
					Kind:        SymStruct, // 与主程序一致：别名按结构体符号处理
					Type:        target,
					ExportLevel: getExportLevel(name),
					Pkg:         pkgName,
					File:        p.file,
				}, "类型别名", p.stmt.Name.GetPos())
			}
			resolved = append(resolved, p)
			progress = true
		}
		pending = next
	}
	for _, p := range pending {
		a.diags.Error(p.stmt.Name.GetPos(), "类型别名 '%s' 的目标类型 '%s' 未定义",
			p.stmt.Name.Value, p.stmt.Target.Value)
	}

	// 发布到包短名覆盖表与全局限定名（与其他包同名时只登记限定名）。
	seen := make(map[string]bool)
	for _, p := range resolved {
		name := p.stmt.Name.Value
		sym := a.st.ResolveInCurrent(name)
		if sym == nil {
			continue
		}
		if sym.Pkg == "" && sym.File == "" {
			sym.Pkg, sym.File = pkgName, p.file
		}
		if seen[name] {
			continue
		}
		seen[name] = true
		a.st.SetPackageShortType(pkgName, name, sym)
		if a.st.ResolveGlobal(name) == nil {
			a.st.DefineGlobal(name, sym)
		}
		qualified := pkgName + "." + name
		if a.st.ResolveGlobal(qualified) != nil {
			continue
		}
		a.st.DefineGlobal(qualified, &Symbol{
			Name:        qualified,
			Kind:        SymStruct,
			Type:        sym.Type,
			ExportLevel: sym.ExportLevel,
			Pkg:         pkgName,
			File:        sym.File,
		})
	}
}

// registerPackageFileDecls 注册单个包文件的函数与 impl 方法签名（不分析函数体）。
func (a *Analyzer) registerPackageFileDecls(pkgName, canonicalPkg, nsrFile string, program *parser.Program) {
	savedPkg, savedFile := a.currentPkg, a.currentFile
	savedActive := a.st.ActivePackage()
	a.currentPkg, a.currentFile = pkgName, nsrFile
	a.st.SetActivePackage(pkgName)
	defer func() {
		a.currentPkg, a.currentFile = savedPkg, savedFile
		a.st.SetActivePackage(savedActive)
	}()

	// 注册函数签名：pkgName.FuncName
	for _, stmt := range program.Stmts {
		fn, ok := stmt.(*parser.FnStmt)
		if !ok || fn.Name == nil {
			continue
		}
		a.checkPackageDeclName(fn.Name, "函数")
		// extern 声明：**链接符号名就是声明名**，不能做包限定/文件私有改名
		// （文档 01_语法/20_extern.md §2）。否则包内的 `extern fn abs` 会被
		// 登记成 lib._fXXXX_abs，调用点（短名）既找不到声明、也漏掉 unsafe
		// 门禁检查。直接按原名走 collectFnDecl（它已处理 extern 的白名单、
		// 重复检测与命名豁免）。
		if fn.IsExtern {
			externCopy := *fn
			a.collectFnDecl(&externCopy)
			continue
		}
		qualified := pkgName + "." + fn.Name.Value
		// 本文件私有函数允许不同文件同名（05_naming.md §4）：
		// 内部符号按文件哈希区分，短名可见性仍由文件作用域控制。
		if core.IsFilePrivateName(fn.Name.Value) {
			qualified = core.FilePrivateQualifiedName(pkgName, nsrFile, fn.Name.Value)
			// 保留 pkg.name 诊断别名：跨包访问私有函数时要报「非导出符号」，
			// 而不是「未定义函数」。
			alias := pkgName + "." + fn.Name.Value
			if a.st.Resolve(alias) == nil {
				_ = a.st.Define(&Symbol{
					Name:        alias,
					Kind:        SymFunction,
					ExportLevel: core.ExportNone,
					Pkg:         pkgName,
					File:        nsrFile,
				})
			}
		}
		fnCopy := *fn
		fnCopy.Name = &parser.Identifier{Value: qualified}
		// 保存 AST 供参数效果分析（含泛型），并记录所属包
		if _, exists := a.fnAsts[qualified]; !exists {
			a.fnAsts[qualified] = &fnEntry{stmt: &fnCopy, pkg: pkgName}
		}
		if len(fn.TypeParams) == 0 {
			a.collectFnDecl(&fnCopy)
			continue
		}
		// 登记泛型函数声明（限定名），供调用处按实参推断返回类型（规范 §4）
		a.st.RegisterGenericFunc(qualified, &fnCopy)
		// 泛型函数自身的错误组同样要登记：错误组名不涉及类型参数，包内/跨包
		// 调用处（!>/未消费检查）必须能看到它。主包路径在 collectFnDecl 的
		// 泛型分支已登记；包装载路径此前漏了这一步 → 包内泛型函数用 `!>` 传播
		// 被误报「'!>' 的操作数 'Wrap<i64>' 未声明错误类型」（D431 同类）。
		if fn.ErrorType != nil {
			if types := declaredErrorTypes(fn.ErrorType); len(types) > 0 {
				a.funcErrorTypes[qualified] = strings.Join(types, "|")
			}
		}
		// 泛型函数：仅当返回类型是具体类型时注册（供返回类型推断）
		if !a.genericReturnIsConcrete(fn) {
			continue
		}
		retType := ResolveTypeName(fn.ReturnTypes[0].Value, a.st)
		if retType == nil {
			continue
		}
		a.st.Define(&Symbol{
			Name:        qualified,
			Kind:        SymFunction,
			Type:        core.NewFuncType(nil, retType),
			ExportLevel: getExportLevel(fn.Name.Value),
		})
	}

	// 注册 impl 方法签名（与主程序 collectStmt 的 impl 处理一致）
	for _, stmt := range program.Stmts {
		s, ok := stmt.(*parser.ImplStmt)
		if !ok || s.StructName == nil {
			continue
		}
		structName := s.StructName.Value
		// 跨包泛型 impl 块：登记为模板（键 = 规范包名.基础名），
		// 具体方法在实例化时生成（与主程序 collectStmt 一致），绝不扁平化为具体函数。
		if len(s.TypeParams) > 0 || strings.Contains(structName, "<") {
			base, _, _ := splitGenericTypeName(structName)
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
			a.checkGenericImplDeclarations(s)
			if !a.validateGenericImplShape(s) {
				continue
			}
			a.checkGenericImplMethodDuplicates(s, base)
			key := base
			if canonicalPkg != "" {
				key = canonicalPkg + "." + base
			}
			a.genericImpls[key] = s
			a.genericImplBlocks[key] = append(a.genericImplBlocks[key], s)
			continue
		}
		for _, method := range s.Methods {
			if method.Name == nil {
				continue
			}
			shortKey := methodKeyForName(pkgName, structName, method.Name.Value)
			// 记录 fn drop 声明：仅含自定义析构的句柄类型允许自定义 fn clone
			if method.Name.Value == "drop" {
				a.structDropDecls[structName] = true
			}
			// 同一结构体的方法名不能重复（含跨多个 impl 块/多个文件）
			key := shortKey
			if prev, exists := a.methodDecls[key]; exists {
				a.diags.Error(method.GetPos(), "方法 '%s' 重复定义（首次定义于 %s）",
					structName+"."+method.Name.Value, prev.String())
			} else {
				a.methodDecls[key] = method.GetPos()
			}
			methodCopy := *method
			methodCopy.Name = &parser.Identifier{Value: shortKey}
			if _, exists := a.fnAsts[shortKey]; !exists {
				a.fnAsts[shortKey] = &fnEntry{stmt: &methodCopy, pkg: pkgName}
			}
			if len(method.TypeParams) == 0 {
				a.collectFnDecl(&methodCopy)
			}
		}
	}

}

// analyzePackageFiles 逐文件建立可见的非限定名作用域并分析函数体。
func (a *Analyzer) analyzePackageFiles(pkgName, canonicalPkg string, files []packageSourceFile) {
	// 收集包内函数声明的可见级别与所属文件
	shared := make(map[string]string)                 // 共享名 → 首个声明文件
	privateByFile := make(map[string]map[string]bool) // 文件 → 私有名集合
	dup := make(map[string]string)                    // 共享名 → 首个声明文件（重复时保留）
	for _, f := range files {
		for _, stmt := range f.program.Stmts {
			name := ""
			switch s := stmt.(type) {
			case *parser.FnStmt:
				if s.Name == nil || s.Receiver != nil {
					continue
				}
				name = s.Name.Value
			case *parser.ValStmt:
				if len(s.Names) != 1 {
					continue
				}
				name = s.Names[0].Value
			case *parser.StructStmt:
				if s.Name == nil {
					continue
				}
				name = s.Name.Value
			case *parser.EnumStmt:
				if s.Name == nil {
					continue
				}
				name = s.Name.Value
			case *parser.TypeAliasStmt:
				if s.Name == nil {
					continue
				}
				name = s.Name.Value
			case *parser.InterfaceStmt:
				if s.Name == nil {
					continue
				}
				name = s.Name.Value
			case *parser.ErrorStmt:
				if s.Name == nil {
					continue
				}
				name = s.Name.Value
			default:
				continue
			}
			if strings.Contains(name, ".") {
				continue
			}
			// 编译器生成名（__ 前缀）按包共享处理：包内工具函数可跨文件使用
			level := getExportLevel(name)
			if strings.HasPrefix(name, "__") {
				level = core.ExportPackage
			}
			if level == core.ExportNone {
				if privateByFile[f.path] == nil {
					privateByFile[f.path] = make(map[string]bool)
				}
				privateByFile[f.path][name] = true
			} else if prev, ok := shared[name]; ok && prev != f.path {
				dup[name] = prev
			} else {
				shared[name] = f.path
			}
		}
	}
	for name, file := range dup {
		a.diags.Error(core.SourcePos{File: file},
			"包 '%s' 内重复声明 '%s'（本包共享/全局导出的名字不能跨文件重复）", pkgName, name)
	}

	// 包内文件私有登记（跨文件调用时给出明确诊断）
	privateFiles := make(map[string]string)
	for file, names := range privateByFile {
		for name := range names {
			privateFiles[name] = file
		}
	}
	savedPrivateFns := a.pkgPrivateFns
	a.pkgPrivateFns = privateFiles
	defer func() { a.pkgPrivateFns = savedPrivateFns }()

	for _, f := range files {
		savedPkg, savedFile := a.currentPkg, a.currentFile
		savedActive := a.st.ActivePackage()
		a.currentPkg, a.currentFile = pkgName, f.path
		a.st.SetActivePackage(pkgName)
		a.st.EnterScope("__pkg_" + pkgName)
		// 当前文件可见的函数短名（共享/全局 + 本文件私有）
		visible := make(map[string]bool, len(shared)+len(privateByFile[f.path]))
		for name := range shared {
			visible[name] = true
		}
		for name := range privateByFile[f.path] {
			visible[name] = true
		}
		savedVisibleFns := a.pkgVisibleFns
		a.pkgVisibleFns = visible

		definePackageName := func(name string) {
			if a.st.Resolve(name) != nil {
				return
			}
			qualifiedName := pkgName + "." + name
			if core.IsFilePrivateName(name) {
				// 私有函数按当前文件取内部唯一名；私有全局值没有限定名，
				// 由下方 perFile 直接定义（GlobalInfo 带类型）。
				qualifiedName = core.FilePrivateQualifiedName(pkgName, f.path, name)
			}
			if sym := a.st.Resolve(qualifiedName); sym != nil {
				a.st.Define(&Symbol{
					Name:        name,
					Kind:        sym.Kind,
					Type:        sym.Type,
					IsMut:       sym.IsMut,
					ExportLevel: sym.ExportLevel,
					Pkg:         sym.Pkg,
					File:        sym.File,
					Global:      sym.Global,
				})
			}
		}

		// 1) 本文件私有名：仅本文件可见
		for name := range privateByFile[f.path] {
			definePackageName(name)
		}
		// 1b) 本文件私有的全局值没有 pkg.Name 限定符号，直接按 GlobalInfo 定义；
		// 不同文件允许各自同名（05_naming.md §4）。
		for _, gi := range a.globalList {
			if gi.Pkg != pkgName || gi.File != f.path || !core.IsFilePrivateName(gi.Name) {
				continue
			}
			if a.st.ResolveInCurrent(gi.Name) != nil {
				continue
			}
			_ = a.st.Define(&Symbol{
				Name:        gi.Name,
				Kind:        symbolKindForGlobal(gi.IsMut),
				Type:        gi.Type,
				IsMut:       gi.IsMut,
				ExportLevel: core.ExportNone,
				Pkg:         gi.Pkg,
				File:        gi.File,
				Global:      gi,
			})
		}
		// 2) 包共享/全局名：包内所有文件可见
		for name := range shared {
			definePackageName(name)
		}

		// 3) 本包类型定义（供包内函数参数/返回类型解析）
		for _, stmt := range f.program.Stmts {
			if s, ok := stmt.(*parser.StructStmt); ok && s.Name != nil {
				a.collectStructDecl(s)
			}
		}
		// 枚举：共享/导出名已由 definePackageName 拷入本文件作用域；
		// 文件私有枚举在此按文件独立定义（不同文件允许同名、变体可不同）。
		for _, stmt := range f.program.Stmts {
			s, ok := stmt.(*parser.EnumStmt)
			if !ok || s.Name == nil {
				continue
			}
			if a.st.ResolveInCurrent(s.Name.Value) == nil {
				a.collectEnumDecl(s)
			}
			if sym := a.st.ResolveInCurrent(s.Name.Value); sym != nil {
				sym.Pkg, sym.File = pkgName, f.path
			}
		}
		// 别名：同上，私有别名按文件解析目标
		a.definePackageFileAliases(pkgName, f.path, f.program)
		// 字段类型严格校验（此时父作用域已有本包全部类型名，前向引用可解析）
		a.checkStructFieldTypes(f.program)
		// 枚举载荷字段类型（D331）：允许自引用与前向引用，同样延后到这里
		a.resolveEnumPayloadTypes()

		// 4) 全局变量初始化表达式检查（常量已在 collectPackageGlobals 求值）
		// 解析失败的文件只做声明登记：残缺 AST 的表达式遍历会 panic，
		// 且其诊断是语法错误的级联噪声。
		if !a.pkgParseErrFiles[f.path] {
			for _, stmt := range f.program.Stmts {
				vs, ok := stmt.(*parser.ValStmt)
				if !ok {
					continue
				}
				if gi := a.globalByNode[vs.ID]; gi != nil && gi.IsMut && gi.Init != nil {
					a.analyzeGlobalInitializer(gi)
				}
			}
		}

		// 5) 分析非泛型函数体（intrinsic 无函数体自动跳过）
		oldAllowIntrinsic := a.AllowIntrinsic
		a.AllowIntrinsic = true
		if !a.pkgParseErrFiles[f.path] {
			for _, stmt := range f.program.Stmts {
				fn, ok := stmt.(*parser.FnStmt)
				if !ok || fn.Name == nil {
					continue
				}
				if len(fn.TypeParams) > 0 {
					continue // 泛型函数在单态化时分析
				}
				a.analyzeFn(fn) // fn.Name.Value 是非限定名
			}
			// 5) 分析 impl 块方法体
			for _, stmt := range f.program.Stmts {
				s, ok := stmt.(*parser.ImplStmt)
				if !ok || s.StructName == nil {
					continue
				}
				for _, method := range s.Methods {
					if method.Name == nil || len(method.TypeParams) > 0 {
						continue
					}
					if method.Name.Value == "clone" && method.Receiver != nil && len(method.Params) == 0 {
						// 普通结构体的 .clone() 固定为内置深拷贝；仅含 drop 的句柄类型可自定义
						if !a.structDropDecls[s.StructName.Value] {
							a.diags.Error(method.GetPos(),
								"普通结构体的 '.clone()' 由编译器内置深拷贝，不能定义 'fn self clone()'")
						} else {
							a.registerStructCloner(s.StructName.Value, canonicalPkg, "clone")
							a.aliasStructCloner(pkgName, s.StructName.Value,
								a.structCloners[canonicalPkg+"."+s.StructName.Value])
						}
					}
					if method.Name.Value == "drop" {
						a.registerStructDropper(s.StructName.Value, canonicalPkg, "drop")
						a.aliasStructDropper(pkgName, s.StructName.Value,
							a.structDroppers[canonicalPkg+"."+s.StructName.Value])
						if blocksSuspend(a, method) {
							a.diags.Error(method.GetPos(), "析构函数 'drop' 不得包含挂起点（作用域收尾是同步路径）")
						}
					}
					// 接收者类型补全：解析器把 `fn self.Method(...)` 的 TypeName 记为
					// "self"。必须替换为 impl 的结构体名，否则 analyzeFn 会把 self
					// 当成未知指针类型 → `self.field` 的类型推断失败 → 跨包调用
					// `fmt.ToString(self.n)` 无法推断泛型参数。
					// （analyzeImpl 里对主包有同样处理；包导入路径此前漏了这一步。）
					if method.Receiver != nil &&
						(method.Receiver.TypeName == nil || method.Receiver.TypeName.Value == "" ||
							method.Receiver.TypeName.Value == "self") {
						method.Receiver.TypeName = &parser.Identifier{Value: s.StructName.Value}
					}
					a.analyzeFn(method)
				}
			}
		}
		a.AllowIntrinsic = oldAllowIntrinsic
		a.pkgVisibleFns = savedVisibleFns
		a.currentPkg, a.currentFile = savedPkg, savedFile
		a.st.SetActivePackage(savedActive)

		a.st.ExitScope()
	}
}

// definePackageFileAliases 在当前文件作用域定义别名（多轮收敛，支持别名链）。
// 只定义本文件可见、且尚未由共享名拷贝提供的别名；文件私有别名按文件独立解析。
func (a *Analyzer) definePackageFileAliases(pkgName, file string, program *parser.Program) {
	var pending []*parser.TypeAliasStmt
	for _, stmt := range program.Stmts {
		if ta, ok := stmt.(*parser.TypeAliasStmt); ok && ta.Name != nil && ta.Target != nil {
			pending = append(pending, ta)
		}
	}
	for progress := true; progress && len(pending) > 0; {
		progress = false
		var next []*parser.TypeAliasStmt
		for _, ta := range pending {
			target := ResolveTypeName(ta.Target.Value, a.st)
			if target == nil {
				next = append(next, ta)
				continue
			}
			if a.st.ResolveInCurrent(ta.Name.Value) == nil {
				_ = a.st.Define(&Symbol{
					Name:        ta.Name.Value,
					Kind:        SymStruct,
					Type:        target,
					ExportLevel: getExportLevel(ta.Name.Value),
					Pkg:         pkgName,
					File:        file,
				})
			}
			progress = true
		}
		pending = next
	}
}

// genericReturnIsConcrete 检查泛型函数的返回类型是否为具体类型（非类型参数）
func (a *Analyzer) genericReturnIsConcrete(fn *parser.FnStmt) bool {
	if len(fn.ReturnTypes) == 0 {
		return false // 无返回类型（void），注册意义不大
	}
	retName := fn.ReturnTypes[0].Value
	for _, tp := range fn.TypeParams {
		if tp.Name != nil && tp.Name.Value == retName {
			return false // 返回类型是类型参数 T
		}
	}
	return true
}

// findNsrFiles 查找目录下所有 .nsr 文件
func findNsrFiles(dir string) []string {
	var files []string
	entries, err := os.ReadDir(dir)
	if err != nil {
		return files
	}
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".nsr") {
			files = append(files, filepath.Join(dir, e.Name()))
		}
	}
	return files
}
