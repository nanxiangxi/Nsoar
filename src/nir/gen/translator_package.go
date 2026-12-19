package nirgen

import (
	"Nsoar/core"
	"Nsoar/lexer"
	"Nsoar/module"
	"Nsoar/nir"
	"Nsoar/parser"
	"fmt"
	"os"
	"strings"
)

// generateErrorToString 生成错误索引转字符串的函数
func (t *Translator) generateErrorToString() {
	fn := nir.NewFunction("error_to_string", "string")
	fn.AddParam("idx", "i16")

	entry := fn.NewBlock("entry")

	// 创建默认返回（未知错误）
	defaultBlock := fn.NewBlock("default")
	defaultStrID := t.builder.NewVR()
	defaultStrVR := &nir.VirtualRegister{ID: defaultStrID}
	defaultBlock.AddInst(&nir.StrNewInst{
		Result: defaultStrVR,
		Lit:    "UnknownError",
	})
	defaultBlock.SetTerminator(&nir.ReturnInst{Val: defaultStrVR})

	// 为每个错误标签生成一个块
	// 按索引排序
	type errEntry struct {
		idx  int
		name string
	}
	var entries []errEntry
	for name, idx := range t.errorTagIndex {
		entries = append(entries, errEntry{idx: idx, name: name})
	}
	// 简单排序（按索引）
	for i := 0; i < len(entries); i++ {
		for j := i + 1; j < len(entries); j++ {
			if entries[j].idx < entries[i].idx {
				entries[i], entries[j] = entries[j], entries[i]
			}
		}
	}

	// 生成比较链（简单实现：逐个比较）
	currentBlock := entry
	for _, e := range entries {
		nextBlock := fn.NewBlock(fmt.Sprintf("check_%d", e.idx))

		// 引用参数 idx
		idxRefVRID := t.builder.NewVR()
		idxRefVR := &nir.VirtualRegister{ID: idxRefVRID}
		currentBlock.AddInst(&nir.ValRefInst{Result: idxRefVR, Name: "idx", Typ: "i16"})

		// 比较 idx == e.idx
		cmpVRID := t.builder.NewVR()
		cmpVR := &nir.VirtualRegister{ID: cmpVRID}
		currentBlock.AddInst(&nir.ICmpInst{
			Result: cmpVR,
			Cond:   "eq",
			LHS:    idxRefVR,
			RHS:    &nir.ConstInt{Val: int64(e.idx)},
			Typ:    "i16",
		})

		// 匹配块
		matchBlock := fn.NewBlock(fmt.Sprintf("match_%d", e.idx))
		strVRID := t.builder.NewVR()
		strVR := &nir.VirtualRegister{ID: strVRID}
		matchBlock.AddInst(&nir.StrNewInst{
			Result: strVR,
			Lit:    e.name,
		})
		matchBlock.SetTerminator(&nir.ReturnInst{Val: strVR})

		// 条件分支
		currentBlock.SetTerminator(&nir.CondBranchInst{
			Cond:      cmpVR,
			ThenBlock: matchBlock,
			ElseBlock: nextBlock,
		})

		currentBlock = nextBlock
	}

	// 最后一个块跳转到默认
	currentBlock.SetTerminator(&nir.BranchInst{Target: defaultBlock})

	t.module.AddFunction(fn)
}

// loadPackage 加载导入的包（标准库、项目内部包、外部库）。
// visibleName 是调用点可见的包名（别名优先）；importerFile 用于嵌套导入解析。
func (t *Translator) loadPackage(importPath, visibleName, importerFile string) {
	if visibleName == "" {
		visibleName = packageNameFromPath(importPath)
	}
	t.loadedPkgNames[visibleName] = true
	// 避免重复加载（同一路径可被多个别名导入：仅补记可见名）
	if t.loadedPkgs[importPath] {
		if rp := t.pkgResolved[importPath]; rp != nil && visibleName != rp.Name {
			t.pkgAliasTargets[visibleName] = rp.Name
			t.registerVisiblePackageTypes(rp.Name, visibleName)
		}
		return
	}

	// 解析包路径（优先使用与语义层共享的 Loader）
	resolved, err := t.resolveImport(importPath, importerFile)
	if err != nil {
		// 路径解析失败，静默忽略（语义分析器已报错）
		return
	}

	nsrFiles, err := t.packageSourceFiles(resolved)
	if err != nil || len(nsrFiles) == 0 {
		return
	}

	t.loadedPkgs[importPath] = true
	t.pkgResolved[importPath] = resolved
	t.loadedPkgNames[resolved.Name] = true
	if visibleName != resolved.Name {
		t.pkgAliasTargets[visibleName] = resolved.Name
	}

	// 分阶段加载：解析 → 类型 → 函数签名 → 函数体。
	// 枚举/别名必须先于签名注册，否则跨包返回类型会退化为 void 或 i8*。
	var files []packageFileAST
	for _, nsrFile := range nsrFiles {
		if f, ok := t.parsePackageFile(nsrFile); ok {
			files = append(files, f)
		}
	}
	t.pkgFiles[resolved.Name] = files

	// 记录「该包全部源文件都有新鲜预编译 .ll」（nsoar std 保留的产物）。
	// 这样的包：函数体不再翻译、全局变量只发外部声明（D240 提速）。
	// 包注册期：以规范包名为 currentPkg，使包内短类型名（Box<T>/Color）归一化正确。
	savedPkg := t.currentPkg
	t.currentPkg = resolved.Name
	for _, f := range files {
		t.registerPackageTypes(resolved.Name, visibleName, f)
	}
	// 别名在全部类型之后解析：目标可能是同包另一个文件的枚举/别名
	for _, f := range files {
		t.registerPackageAliases(resolved.Name, visibleName, files, f)
	}
	// 全部类型已就绪：归一化结构体字段类型（枚举 → i64、别名 → 底层类型）
	for _, fields := range t.structFields {
		for name, ft := range fields {
			fields[name] = t.nirTypeOfSource(ft)
		}
	}
	for _, f := range files {
		t.registerPackageDecls(resolved.Name, f)
	}
	t.currentPkg = savedPkg
	for _, f := range files {
		t.translatePackageFileBodies(resolved.Name, f)
	}
}

// packageFileAST 已解析的包源文件
type packageFileAST struct {
	path          string
	program       *parser.Program
	precompiledLL string // 非空表示存在预编译 .ll（跳过函数体翻译）
}

// parsePackageFile 解析单个包文件（含递归导入），不注册/翻译任何声明。
func (t *Translator) parsePackageFile(nsrFile string) (packageFileAST, bool) {
	// 优先复用语义分析阶段解析的同一份 AST（NodeID 与 markers 绑定）。
	if t.pkgFileASTs != nil {
		if prog := t.pkgFileASTs[nsrFile]; prog != nil {
			for _, imp := range prog.Imports {
				visible := packageNameFromPath(imp.Path)
				if imp.Alias != nil {
					visible = imp.Alias.Value
				}
				t.loadPackage(imp.Path, visible, nsrFile)
			}
			return packageFileAST{path: nsrFile, program: prog, precompiledLL: ""}, true
		}
	}
	src, err := os.ReadFile(nsrFile)
	if err != nil {
		return packageFileAST{}, false
	}

	tokens := lexer.Tokenize(string(src), nsrFile)
	program, _ := parser.Parse(tokens, nsrFile)
	if program == nil {
		return packageFileAST{}, false
	}

	// 递归加载该文件导入的包（import 语句存储在 program.Imports，不在 Stmts）。
	// 以当前包文件作为导入方，嵌套导入可解析到各自最近的项目/包清单。
	for _, imp := range program.Imports {
		visible := packageNameFromPath(imp.Path)
		if imp.Alias != nil {
			visible = imp.Alias.Value
		}
		t.loadPackage(imp.Path, visible, nsrFile)
	}

	return packageFileAST{path: nsrFile, program: program, precompiledLL: ""}, true
}

// resolveImport 解析导入（优先使用注入的 Loader）。
func (t *Translator) resolveImport(importPath, importerFile string) (*module.ResolvedPackage, error) {
	if t.pkgLoader != nil {
		return t.pkgLoader.ResolveImport(importPath, importerFile)
	}
	return module.Resolve(importPath, t.modName, importerFile)
}

// packageSourceFiles 返回包内参与编译的源文件。
func (t *Translator) packageSourceFiles(resolved *module.ResolvedPackage) ([]string, error) {
	if t.pkgLoader != nil {
		return t.pkgLoader.SourceFiles(resolved)
	}
	return findNsrFiles(resolved.Dir), nil
}

// packageNameFromPath 取导入路径末段作为默认可见包名。
func packageNameFromPath(path string) string {
	path = strings.TrimSuffix(path, "/")
	if idx := strings.LastIndex(path, "/"); idx >= 0 {
		return path[idx+1:]
	}
	return path
}

// registerVisiblePackageTypes 为已加载的包补登记别名前缀的类型表。
func (t *Translator) registerVisiblePackageTypes(canonical, visible string) {
	for _, f := range t.pkgFiles[canonical] {
		t.registerPackageTypes(canonical, visible, f)
	}
}

// registerPackageTypes 注册包文件的类型声明（结构体/枚举/错误类型/别名/接口）。
// 同时登记包限定类型名 pkg.Type：包外的类型注解与调用返回类型经
// nirTypeOfSource 归一化（枚举 → i64、别名 → 底层类型）。
func (t *Translator) registerPackageTypes(pkgName, visibleName string, f packageFileAST) {
	// aliasPrefix 为每类声明登记“可见名.类型”映射（别名导入端到端）。
	// 空串或与规范名相同时不重复登记。
	aliased := visibleName != "" && visibleName != pkgName
	for _, stmt := range f.program.Stmts {
		switch s := stmt.(type) {
		case *parser.StructStmt:
			if s.Name == nil {
				continue
			}
			// 跨包泛型结构体：登记为单态化模板（键 = 规范包名.短名），
			// 不扁平化进 structFields（字段在 specializeStruct 时按实例填充）。
			if len(s.TypeParams) > 0 {
				canonical := pkgName + "." + s.Name.Value
				t.genericStructs[canonical] = s
				t.typeNames[canonical] = canonical
				if aliased {
					t.typeNames[visibleName+"."+s.Name.Value] = canonical
				}
				continue
			}
			t.typeNames[s.Name.Value] = s.Name.Value
			fields := make(map[string]string)
			fieldIndices := make(map[string]int)
			for i, field := range s.Fields {
				fieldType := "i64"
				if field.Type != nil {
					fieldType = t.qualifyTolerant(field.Type.Value)
				}
				fields[field.Name.Value] = fieldType
				fieldIndices[field.Name.Value] = i
			}
			t.structFields[s.Name.Value] = fields
			t.structFieldIndices[s.Name.Value] = fieldIndices
			// 跨包引用一律写限定名（pkg.Type / alias.Type）：登记一份**独立的**
			// 包限定布局键，避免两个包的同名结构体共享 structFields 短名键。
			// 包自身翻译仍用短名（加载期间短名键属于当前包）。
			qualified := pkgName + "." + s.Name.Value
			t.structFields[qualified] = fields
			t.structFieldIndices[qualified] = fieldIndices
			t.typeNames[pkgName+"."+s.Name.Value] = qualified
			t.structPkg[s.Name.Value] = pkgName
			if aliased {
				t.typeNames[visibleName+"."+s.Name.Value] = qualified
			}
		case *parser.EnumStmt:
			if s.Name == nil {
				continue
			}
			// 泛型枚举（D380）：登记为模板，使用处单态化；不能在此用未替换
			// 的 T 直接建布局（否则 `Maybe` 被当成具体枚举，字段类型残留 T，
			// 跨包解构得到错误类型）。与主包 collectDeclarations 分支一致。
			if len(s.TypeParams) > 0 {
				canonical := pkgName + "." + s.Name.Value
				if t.genericEnums[canonical] == nil {
					t.genericEnums[canonical] = s
				}
				t.typeNames[s.Name.Value] = canonical
				t.typeNames[canonical] = canonical
				if aliased {
					t.typeNames[visibleName+"."+s.Name.Value] = canonical
				}
				continue
			}
			variantIndices := make(map[string]int)
			for i, v := range s.Variants {
				variantIndices[v.Value] = i
			}
			t.typeNames[s.Name.Value] = s.Name.Value
			t.structFieldIndices[s.Name.Value] = variantIndices
			// 包限定名必须指向本包自己的变体表：不同包可以有同名枚举，
			// 若映射到共享短名，后加载的包会覆盖先加载包的变体索引。
			qualified := pkgName + "." + s.Name.Value
			t.typeNames[qualified] = qualified
			t.structFieldIndices[qualified] = variantIndices
			// 带载荷枚举（D331/D333）：必须登记标签结构体布局，否则跨包使用时
			// 该枚举被当成 i64 标签 → 函数返回类型错、构造/解构全失效。
			// 短名与包限定名各登记一份（载荷槽表按枚举名索引）。
			t.registerEnumPayloadLayout(s)
			t.registerEnumPayloadLayoutAs(s, qualified)
			if aliased {
				vq := visibleName + "." + s.Name.Value
				t.typeNames[vq] = vq
				t.structFieldIndices[vq] = variantIndices
				t.registerEnumPayloadLayoutAs(s, vq)
			}
		case *parser.ErrorStmt:
			if s.Name == nil {
				continue
			}
			tagIndices := make(map[string]int)
			for i, tag := range s.Tags {
				tagIndices[tag.Value] = i
			}
			t.typeNames[s.Name.Value] = s.Name.Value
			t.structFieldIndices[s.Name.Value] = tagIndices
			t.typeNames[pkgName+"."+s.Name.Value] = s.Name.Value
			t.structFieldIndices[pkgName+"."+s.Name.Value] = tagIndices
			if aliased {
				t.typeNames[visibleName+"."+s.Name.Value] = s.Name.Value
				t.structFieldIndices[visibleName+"."+s.Name.Value] = tagIndices
			}
		case *parser.InterfaceStmt:
			if s.Name != nil {
				t.interfaceDefs[s.Name.Value] = s.Methods
			}
		}
	}
}

// registerPackageAliases 登记包级别名（全部类型注册完毕后统一解析）。
// 目标的短名优先解析到本包自己的枚举（限定名），避免同名枚举跨包串味。
func (t *Translator) registerPackageAliases(pkgName, visibleName string, files []packageFileAST, f packageFileAST) {
	localEnums := make(map[string]string)
	for _, other := range files {
		for _, stmt := range other.program.Stmts {
			if s, ok := stmt.(*parser.EnumStmt); ok && s.Name != nil {
				localEnums[s.Name.Value] = pkgName + "." + s.Name.Value
			}
		}
	}
	for _, stmt := range f.program.Stmts {
		s, ok := stmt.(*parser.TypeAliasStmt)
		if !ok || s.Name == nil || s.Target == nil {
			continue
		}
		target := s.Target.Value
		if !strings.Contains(target, ".") {
			if qualified, ok := localEnums[target]; ok {
				target = qualified
			} else {
				target = t.qualifyTolerant(target)
			}
		} else {
			target = t.qualifyTolerant(target)
		}
		t.typeNames[s.Name.Value] = target
		t.typeNames[pkgName+"."+s.Name.Value] = target
		if visibleName != "" && visibleName != pkgName {
			t.typeNames[visibleName+"."+s.Name.Value] = target
		}
	}
}

// registerPackageDecls 注册包文件的函数与 impl 方法签名（不翻译函数体）。
func (t *Translator) registerPackageDecls(pkgName string, f packageFileAST) {
	program := f.program
	nsrFile := f.path
	// 第二遍：注册函数和 impl 方法
	for _, stmt := range program.Stmts {
		switch s := stmt.(type) {
		case *parser.FnStmt:
			// extern 声明：符号名就是声明名，不做包限定（文档 01_语法/20_extern.md §2）
			if s.IsExtern {
				t.registerExternFunction(s)
				continue
			}
			qualifiedName := pkgName + "." + s.Name.Value
			if core.IsFilePrivateName(s.Name.Value) {
				// 本文件私有：不同文件允许同名，内部符号按文件区分
				qualifiedName = core.FilePrivateQualifiedName(pkgName, nsrFile, s.Name.Value)
			}
			origName := s.Name.Value
			s.Name = &parser.Identifier{Value: qualifiedName}
			t.registerFunction(s)
			// 声明处上下文：泛型特化在调用点递归翻译时用它还原包/文件窗口
			// （特化体内以短名调用同包的辅助函数）。
			t.fnFiles[qualifiedName] = nsrFile
			t.fnPkgs[qualifiedName] = pkgName
			// 注意：不恢复泛型函数的名称，因为 genericFuncs 存储的是指针
			if len(s.TypeParams) == 0 {
				s.Name = &parser.Identifier{Value: origName}
			}
		case *parser.ImplStmt:
			// 跨包泛型 impl 块：登记为模板（键 = 规范包名.基础名），
			// 具体方法在单态化时生成，不在此扁平化注册。
			if s.StructName != nil && (len(s.TypeParams) > 0 || strings.Contains(s.StructName.Value, "<")) {
				base, _ := parseGenericName(s.StructName.Value)
				canonical := pkgName + "." + base
				t.genericImpls[canonical] = s
				t.genericImplBlocks[canonical] = append(t.genericImplBlocks[canonical], s)
				continue
			}
			// 注册接口实现
			if s.Interface != nil && s.StructName != nil {
				typeName := s.StructName.Value
				if mapped, ok := t.typeNames[typeName]; ok {
					typeName = mapped
				}
				ifaceName := s.Interface.Value
				if t.typeImplements[typeName] == nil {
					t.typeImplements[typeName] = make(map[string]bool)
				}
				for _, key := range interfaceNameAliases(ifaceName) {
					t.typeImplements[typeName][key] = true
				}
			}

			// 对于内置类型，使用映射后的类型名（如 int → i64）
			structName := s.StructName.Value
			if mapped, ok := t.typeNames[structName]; ok {
				structName = mapped
			}
			for _, method := range s.Methods {
				fullName := pkgName + "." + structName + "." + method.Name.Value
				origName := method.Name.Value
				method.Name = &parser.Identifier{Value: fullName}
				// 修正接收者类型：self → 实际结构体类型
				origRecvType := ""
				if method.Receiver != nil && method.Receiver.TypeName != nil && method.Receiver.TypeName.Value == "self" {
					origRecvType = method.Receiver.TypeName.Value
					method.Receiver.TypeName = &parser.Identifier{Value: structName}
				}
				t.registerFunction(method)
				method.Name = &parser.Identifier{Value: origName}
				// 恢复接收者类型
				if origRecvType != "" && method.Receiver != nil && method.Receiver.TypeName != nil {
					method.Receiver.TypeName = &parser.Identifier{Value: origRecvType}
				}
			}
		}
	}

}

// translatePackageFileBodies 翻译包文件中的非 intrinsic 函数体与 impl 方法体。
func (t *Translator) translatePackageFileBodies(pkgName string, f packageFileAST) {
	// 如果有预编译文件，跳过函数体翻译（由链接器解析）
	if f.precompiledLL != "" {
		t.module.PrecompiledFiles = append(t.module.PrecompiledFiles, f.precompiledLL)
		return
	}
	program := f.program
	nsrFile := f.path

	// 翻译非 intrinsic 函数体和 impl 块
	// 保存/恢复 currentPkg：程序自身是包时（nsoar std），外层前缀不能被清掉
	prevPkg := t.currentPkg
	prevFile := t.currentFile
	t.currentPkg = pkgName
	t.currentFile = nsrFile
	for _, stmt := range program.Stmts {
		switch s := stmt.(type) {
		case *parser.FnStmt:
			if s.IsExtern {
				// extern 无函数体，符号名不做包限定（注册阶段已处理）
				continue
			}
			if len(s.TypeParams) > 0 {
				// 泛型函数按需特化翻译（此处再加包前缀会双重限定污染 def.Name，
				// 进而污染特化名与包上下文推导；注册阶段已限定过一次）
				continue
			}
			if !s.IsIntrinsic {
				qualifiedName := pkgName + "." + s.Name.Value
				if core.IsFilePrivateName(s.Name.Value) {
					qualifiedName = core.FilePrivateQualifiedName(pkgName, nsrFile, s.Name.Value)
				}
				origName := s.Name.Value
				s.Name = &parser.Identifier{Value: qualifiedName}
				t.fnFiles[qualifiedName] = nsrFile
				t.fnPkgs[qualifiedName] = pkgName
				t.translateFunction(s)
				// 恢复名称（保留泛型函数的限定名称）
				if len(s.TypeParams) == 0 {
					s.Name = &parser.Identifier{Value: origName}
				}
			}
		case *parser.ImplStmt:
			// 跨包泛型 impl 块：方法按需单态化翻译，此处跳过。
			if s.StructName != nil && (len(s.TypeParams) > 0 || strings.Contains(s.StructName.Value, "<")) {
				continue
			}
			// 对于内置类型，使用映射后的类型名（如 int → i64）
			structName := s.StructName.Value
			if mapped, ok := t.typeNames[structName]; ok {
				structName = mapped
			}
			for _, method := range s.Methods {
				fullName := pkgName + "." + structName + "." + method.Name.Value
				origName := method.Name.Value
				method.Name = &parser.Identifier{Value: fullName}
				// 修正接收者类型：self → 实际结构体类型（与主程序翻译路径一致，
				// 否则 varTypes["self"]="self" → 字段类型推断失败 → ArrGet 元素类型丢失）
				origRecvType := ""
				if method.Receiver != nil && method.Receiver.TypeName != nil && method.Receiver.TypeName.Value == "self" {
					origRecvType = method.Receiver.TypeName.Value
					method.Receiver.TypeName = &parser.Identifier{Value: s.StructName.Value}
				}
				t.translateFunction(method)
				method.Name = &parser.Identifier{Value: origName}
				if origRecvType != "" && method.Receiver != nil && method.Receiver.TypeName != nil {
					method.Receiver.TypeName = &parser.Identifier{Value: origRecvType}
				}
			}
		}
	}
	t.currentPkg = prevPkg
	t.currentFile = prevFile
}

// findNsrFiles 查找目录中的所有 .nsr 文件
func findNsrFiles(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}

	var files []string
	for _, entry := range entries {
		if !entry.IsDir() && len(entry.Name()) > 4 && entry.Name()[len(entry.Name())-4:] == ".nsr" {
			files = append(files, dir+"/"+entry.Name())
		}
	}
	return files
}

// nirTypeOfSource 源码类型名 → NIR 类型串（与参数/返回值注册一致）
func (t *Translator) nirTypeOfSource(src string) string {
	// 特化上下文中的类型参数
	if t.currentTypeParams != nil {
		if concrete, ok := t.currentTypeParams[src]; ok {
			src = concrete
		}
	}
	// 定长数组源码写法 [N]T → NIR "[N]elem"（元素递归映射）。
	if n, elem, ok := core.ParseFixedArrayType(src); ok {
		return fixedArrayNIRType(n, t.nirTypeOfSource(elem))
	}
	// 动态数组/Map 的元素类型递归映射到 NIR 类型名（[]int → []i64、
	// map[string][]int → map[string][]i64）。内建并发泛型实参
	// （Chan<[]int>）依赖这里得到正确的元素描述符。
	if strings.HasPrefix(src, "[]") {
		return "[]" + t.nirTypeOfSource(src[2:])
	}
	if strings.HasPrefix(src, "map[string]") {
		return "map[string]" + t.nirTypeOfSource(strings.TrimPrefix(src, "map[string]"))
	}
	// 平台字长整数（D313）：按目标平台解析成 i64/i32，与 core.ResolveTypeName
	// 保持一致（语义层已把它当 int64/int32，这里必须同宽）。
	if src == "isize" || src == "usize" {
		if core.TargetWordBits == 32 {
			if src == "isize" {
				return "i32"
			}
			return "u32"
		}
		if src == "isize" {
			return "i64"
		}
		return "u64"
	}
	// 裸指针：裸 `ptr` → "ptr"（按字节）；ptr<T> → "ptr_<elem>"。
	// 指针元素类型只决定 load/store 的读写宽度，不参与单态化。
	if src == "ptr" {
		return "ptr"
	}
	// C 的 char*（FFI 回程类型）：NIR 层就是一个 i8*（与 ptr 同宽同表示）。
	if src == "cstr" {
		return "cstr"
	}
	if strings.HasPrefix(src, "ptr<") && strings.HasSuffix(src, ">") {
		return "ptr_" + t.nirTypeOfSource(src[len("ptr<"):len(src)-1])
	}
	// 泛型结构体实例：实例化并返回源码规范名（规范 generics.md §3.2/§5）
	if base, args := parseGenericName(src); len(args) > 0 {
		if base = t.resolveGenericBase(base); t.genericStructs[base] != nil {
			t.specializeStruct(base, args)
			return t.genericCanonicalName(base, args)
		}
	}
	// 泛型枚举实例（D380）：单态化并返回归一化名（canonical）。
	if base, args := parseGenericName(src); len(args) > 0 {
		if b := t.resolveGenericEnumBase(base); t.genericEnums[b] != nil {
			if canon := t.specializeEnum(b, args); canon != "" {
				return canon
			}
		}
	}
	// 别名链（含跨包别名 pkg.ExportedID → int → i64）逐级解析
	typ := src
	// 跨包短名补包限定（D377）：泛型特化在包 `lib` 的窗口里解析字段类型，
	// 此时字段写的是短名 `Circle`，而 typeNames 登记的是 `lib.Circle`。
	// 不补前缀 → 查不到 → 落到最后返回 i64（结构体字段被当成整数，
	// 生成 `load i64` 再当指针用，LLVM 报类型不匹配）。
	if _, ok := t.typeNames[typ]; !ok && t.currentPkg != "" &&
		!strings.Contains(typ, ".") && !strings.Contains(typ, "<") {
		if q := t.currentPkg + "." + typ; func() bool { _, e := t.typeNames[q]; return e }() {
			typ = q
		}
	}
	for i := 0; i < 16; i++ {
		mapped, ok := t.typeNames[typ]
		if !ok || mapped == typ {
			break
		}
		typ = mapped
	}
	_, isEnum := t.structFieldIndices[typ]
	_, isStruct := t.structFields[typ]
	if isEnum && !isStruct {
		// 带载荷枚举（D331）改用标签结构体表示；纯标签枚举仍是 i64。
		if t.isPayloadEnum(typ) {
			return enumTaggedTypeName(typ)
		}
		typ = "i64"
	}
	return t.normalizeConcurrencyType(typ)
}
