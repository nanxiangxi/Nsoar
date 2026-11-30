package codegen

import (
	"Nsoar/nir"
	"bytes"
	"fmt"
	"path/filepath"
	"strings"
)

// ============================================================================
// 调试信息 — LLVM 元数据（!dbg）生成
//
// 语句级行号映射：NIR 指令 → .nsr 源码行
// 产出的元数据结构（按依赖顺序编号）：
//   DIFile → DICompileUnit → DISubroutineType → DISubprogram → DILocation
// ============================================================================

// mdLocKey DILocation 去重键（行号 + 作用域）
type mdLocKey struct {
	line  int
	scope int
}

// initDebugMD 初始化调试元数据（在生成函数之前调用）
func (cg *Codegen) initDebugMD() {
	cg.debugOn = true
	cg.mdFiles = make(map[string]int)
	cg.mdSubprogs = make(map[string]int)
	cg.mdLocs = make(map[mdLocKey]int)

	// 主源文件（DICompileUnit 的 file）
	mainFile := cg.mod.File
	if mainFile == "" {
		for _, fn := range cg.mod.Functions {
			if fn.Name == "main" && fn.File != "" {
				mainFile = fn.File
				break
			}
		}
	}
	if mainFile == "" {
		mainFile = "unknown.nsr"
	}
	cg.mdMainFile = cg.fileMD(mainFile)

	cg.mdCU = cg.newMD(fmt.Sprintf(
		"distinct !DICompileUnit(language: DW_LANG_C11, file: !%d, producer: \"Nsoar\", isOptimized: false, runtimeVersion: 0, emissionKind: FullDebug)",
		cg.mdMainFile))
	cg.mdSubType = cg.newMD("!DISubroutineType(types: !{null})")
	cg.mdIdent = cg.newMD(`!{!"Nsoar"}`)
}

// newMD 分配一个元数据节点 ID 并写入定义
func (cg *Codegen) newMD(def string) int {
	id := cg.mdNextID
	cg.mdNextID++
	fmt.Fprintf(&cg.mdOut, "!%d = %s\n", id, def)
	return id
}

// fileMD 获取（或创建）DIFile 节点
func (cg *Codegen) fileMD(path string) int {
	if id, ok := cg.mdFiles[path]; ok {
		return id
	}
	// 绝对路径（D315）：`filepath.Dir("d1.nsr")` 是 "."，调试器从别的目录
	// 启动时找不到源文件 → 断点/单步全部失效。必须在生成元数据时就解析成
	// 绝对路径（此时工作目录就是用户执行 nsoar build 的目录）。
	absPath := path
	if a, err := filepath.Abs(path); err == nil {
		absPath = a
	}
	dir := filepath.Dir(absPath)
	base := filepath.Base(absPath)
	// 统一为正斜杠（LLVM 元数据惯例）
	dir = strings.ReplaceAll(dir, "\\", "/")
	id := cg.newMD(fmt.Sprintf(`!DIFile(filename: %q, directory: %q)`, base, dir))
	cg.mdFiles[path] = id
	return id
}

// subprogramMD 获取（或创建）函数的 DISubprogram 节点
func (cg *Codegen) subprogramMD(fn *nir.Function) int {
	if id, ok := cg.mdSubprogs[fn.Name]; ok {
		return id
	}
	file := fn.File
	if file == "" {
		file = cg.mdMainFilePath()
	}
	line := fn.Line
	if line <= 0 {
		line = 1
	}
	fileID := cg.fileMD(file)
	id := cg.newMD(fmt.Sprintf(
		"distinct !DISubprogram(name: %q, scope: !%d, file: !%d, line: %d, type: !%d, scopeLine: %d, spFlags: DISPFlagDefinition, unit: !%d)",
		fn.Name, fileID, fileID, line, cg.mdSubType, line, cg.mdCU))
	cg.mdSubprogs[fn.Name] = id
	return id
}

// locationMD 获取（或创建）DILocation 节点（行号级，列固定为 1）
func (cg *Codegen) locationMD(line, scope int) int {
	key := mdLocKey{line: line, scope: scope}
	if id, ok := cg.mdLocs[key]; ok {
		return id
	}
	if line <= 0 {
		line = 1
	}
	id := cg.newMD(fmt.Sprintf("!DILocation(line: %d, column: 1, scope: !%d)", line, scope))
	cg.mdLocs[key] = id
	return id
}

// mdMainFilePath 返回主文件路径
func (cg *Codegen) mdMainFilePath() string {
	for path, id := range cg.mdFiles {
		if id == cg.mdMainFile {
			return path
		}
	}
	return "unknown.nsr"
}

// emitDebugMD 输出全部调试元数据（在模块末尾）
func (cg *Codegen) emitDebugMD() {
	// Debug Info Version 标志（必需，否则 LLVM 忽略全部调试信息）
	flagsID := cg.newMD(`!{i32 2, !"Debug Info Version", i32 3}`)

	cg.output.WriteString("\n; 调试信息\n")
	cg.output.WriteString(cg.mdOut.String())
	fmt.Fprintf(cg.output, "!llvm.module.flags = !{!%d}\n", flagsID)
	fmt.Fprintf(cg.output, "!llvm.dbg.cu = !{!%d}\n", cg.mdCU)
	fmt.Fprintf(cg.output, "!llvm.ident = !{!%d}\n", cg.mdIdent)
}

// emitInstructionDebug 输出单条指令并附加 !dbg 位置
// 规则：函数有 DISubprogram 时，所有指令（尤其是调用）都必须有位置
// 行号未知时回退到函数起始行
func (cg *Codegen) emitInstructionDebug(inst nir.Instruction) {
	if !cg.debugOn || cg.currentSubprog == 0 {
		cg.emitInstruction(inst)
		return
	}

	line := cg.mod.GetLine(inst)
	if line <= 0 {
		line = cg.currentFnLine
	}
	locID := cg.locationMD(line, cg.currentSubprog)

	// 输出到临时缓冲区，再在最后一行末尾附加 !dbg
	saved := cg.output
	tmp := &bytes.Buffer{}
	cg.output = tmp
	cg.emitInstruction(inst)
	cg.output = saved

	text := tmp.String()
	if text == "" {
		return
	}
	// 注意：某些 emit* 会输出**多行块**（含基本块标签，如内联的 div/shift 守卫）。
	// LLVM 的基本块标签定义**不接受**元数据，所以只给最后一条真正的指令行
	// 追加 !dbg；若最后一行是标签（以 ':' 结尾），则跳过附加。
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	if len(lines) == 0 {
		return
	}
	last := lines[len(lines)-1]
	trimmed := strings.TrimSpace(last)
	isLabel := strings.HasSuffix(trimmed, ":")
	if !isLabel && !strings.Contains(last, "!dbg") {
		lines[len(lines)-1] = last + fmt.Sprintf(", !dbg !%d", locID)
	}
	cg.output.WriteString(strings.Join(lines, "\n") + "\n")
}

// ============================================================================
// 变量调试信息（D315）
//
// 只有行号没有变量，调试器能停在第 6 行却看不到 a/b/s 的值——基本等于没法调。
// 这里补上三件事：
//   DIBasicType（类型）→ DILocalVariable（变量）→ llvm.dbg.declare（绑定 alloca）
//
// 只覆盖**标量**（整数/浮点/布尔）与指针：容器/结构体要 DIType 递归描述
// 内存布局，工作量大且调试器对「指向堆的 i8*」本来也只能显示地址。
// 标量是 90% 的调试需求（循环计数、下标、标志位）。
// ============================================================================

// dibasicType 标量 LLVM 类型 → DIBasicType 的 MD ID（同一类型只建一次）
func (cg *Codegen) dibasicType(llType string) (int, bool) {
	if cg.mdBasicTypes == nil {
		cg.mdBasicTypes = make(map[string]int)
	}
	if id, ok := cg.mdBasicTypes[llType]; ok {
		return id, true
	}
	var name, enc string
	var size int
	switch llType {
	case "i1":
		name, enc, size = "bool", "DW_ATE_boolean", 8
	case "i8":
		name, enc, size = "i8", "DW_ATE_signed", 8
	case "i16":
		name, enc, size = "i16", "DW_ATE_signed", 16
	case "i32":
		name, enc, size = "i32", "DW_ATE_signed", 32
	case "i64":
		name, enc, size = "i64", "DW_ATE_signed", 64
	case "double":
		name, enc, size = "f64", "DW_ATE_float", 64
	case "float":
		name, enc, size = "f32", "DW_ATE_float", 32
	default:
		// 指针/容器/结构体：统一按 64 位无符号展示（调试器会显示地址）
		if strings.HasSuffix(llType, "*") || strings.HasPrefix(llType, "[]") ||
			strings.HasPrefix(llType, "map[") || strings.HasPrefix(llType, "chan_") ||
			llType == "string" || llType == "ptr" {
			name, enc, size = "ptr", "DW_ATE_unsigned", 64
		} else {
			return 0, false
		}
	}
	id := cg.newMD(fmt.Sprintf("!DIBasicType(name: %q, size: %d, encoding: %s)", name, size, enc))
	cg.mdBasicTypes[llType] = id
	return id, true
}

// declareLocalVar 为一个局部变量发射 llvm.dbg.declare。
// 必须在变量所在函数的入口块（alloca 之后）发射。
func (cg *Codegen) declareLocalVar(name, llType string, line int) {
	if !cg.debugOn || cg.currentSubprog == 0 {
		return
	}
	typeID, ok := cg.dibasicType(llType)
	if !ok {
		return
	}
	if line <= 0 {
		line = 1
	}
	// 变量作用域用当前函数的 DISubprogram
	key := name + "\x00" + llType + "\x00" + fmt.Sprint(cg.currentSubprog)
	if cg.mdVarCache == nil {
		cg.mdVarCache = make(map[string]int)
	}
	varID, ok := cg.mdVarCache[key]
	if !ok {
		varID = cg.newMD(fmt.Sprintf(
			"!DILocalVariable(name: %q, scope: !%d, file: !%d, line: %d, type: !%d)",
			name, cg.currentSubprog, cg.mdCurFile, line, typeID))
		cg.mdVarCache[key] = varID
	}
	// llvm.dbg.declare：把变量名绑定到 alloca 槽
	cg.ensureDbgDeclare()
	loc := cg.locationMD(line, cg.currentSubprog)
	cg.output.WriteString(fmt.Sprintf(
		"  call void @llvm.dbg.declare(metadata %s* %%%s, metadata !%d, metadata !DIExpression()), !dbg !%d\n",
		llType, name, varID, loc))
}

// ensureDbgDeclare 声明 llvm.dbg.declare 内建
func (cg *Codegen) ensureDbgDeclare() {
	if cg.dbgDeclareDeclared {
		return
	}
	cg.dbgDeclareDeclared = true
	cg.pendingDecls = append(cg.pendingDecls,
		"declare void @llvm.dbg.declare(metadata, metadata, metadata)")
}
