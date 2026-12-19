package codegen

import (
	"Nsoar/nir"
	"bytes"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
)

// ============================================================================
// 代码生成器 — Core NIR → LLVM IR
// 职责：纯翻译，不做任何推导
// ============================================================================

// Codegen 代码生成器
type Codegen struct {
	output   *bytes.Buffer
	platform *TargetPlatform
	// 以下四项原为包级变量，进程内并发生成 IR 时会数据竞争（D240）。
	// 移到 Codegen 实例上：每次 Generate 各自独立，可安全并行。
	pendingDecls  []string
	declaredFns   map[string]bool
	alreadyEmited map[string]bool
	linkNames     map[string]string
	strings       []nir.StringConst
	vars          map[string]string // 变量名 → LLVM 类型（alloca 的局部变量）
	params        map[string]string // 参数名 → LLVM 类型（函数参数，已经是值）
	// mutParams / mutParamOrder：可变借用参数（D309），形参是指针，
	// 入口 alloca 后按局部变量访问。值为元素的 LLVM 类型。
	mutParams     map[string]string
	mutParamOrder []string
	mutSlot       map[string]string // mut 参数 → 本地槽的 LLVM 名字（%name.slot）
	// paramArrPtr：只读数组/Map 参数的 direct_load 指针缓存（MAL §3.7.4）。
	// 参数名 → 保存数据段指针的局部槽 LLVM 名字（%name.dlp）。
	// 函数入口解析一次句柄写入该槽，函数体内 a[i] 直接读它，不再每次 deref。
	paramArrPtr map[string]string
	// paramArrCell mut 数组形参 → 身份单元缓存槽（MAL §3.7.4 可变数组扩展）
	paramArrCell map[string]string
	// paramArrLen 只读数组形参的长度缓存槽（MAL §3.7.4 区间静止的直接推论：
	// len 在函数体内不变）。边界检查直接读它，省掉每次的 gep+load。
	paramArrLen map[string]string
	// h2pCSE 块内句柄解析 CSE：句柄 SSA 名 → 已解析的 i8* 值名。
	// 每个基本块开头清空（跨块汇合保守放弃）。
	h2pCSE    map[string]string
	curParams []nir.Param
	// valRefNameByID VR ID → ValRefInst 的变量名（readOnlyParamPtr 沿链解形参名用）
	valRefNameByID map[int]string
	// constThrough VR ID → 该 VR 的「载体值」（trunc/sext/zext/bitcast 的
	// 操作数）。用于穿透窄整数的转换链判定常量：`u32(6)` 在 NIR 里是
	// `zext(trunc 6)`，直接看 `*nir.ConstInt` 会漏掉，导致移位的语义守卫
	// 无法消除（sha256 实测残留 88 处）。
	constThrough map[int]nir.Value
	// vrDefByID VR ID → 定义它的指令（常量二元表达式求值用，如 `32 - n`）
	vrDefByID      map[int]nir.Instruction
	vrMap          map[int]string // 虚拟寄存器 ID → LLVM 值名
	vrTypes        map[int]string // 虚拟寄存器 ID → LLVM 类型
	vrCount        int
	tmpCount       int                // 中间变量计数器（独立于 vrCount）
	shCount        int                // 守卫型指令（div/mod/shift/panic）临时名序号，与 tmpCount 分离
	currentFunc    string             // 当前正在生成的函数名
	isMainFunc     bool               // 当前函数是否是 main
	currentRetType string             // 当前函数的 LLVM 返回类型
	allocas        []*nir.ValDeclInst // 收集的 alloca 指令（移到入口块）
	// inlineSlots 当前函数内「槽即本体」的局部变量 → 本体字节数（P2b-2c）。
	inlineSlots map[string]int64
	// inlineSlotTypes 当前函数内联变量 → NIR 类型（释放函数查找用）。
	inlineSlotTypes map[string]string
	coreAllocas     []*nir.AllocaInst     // 核心 AllocaInst（同样提升到入口块，防止循环内栈增长）
	stackAllocas    []*nir.StackAllocInst // 逃逸分析判定的栈本体（提升到入口块，跨迭代复用同一槽）
	scratchAllocas  []scratchAlloca       // push/下标赋值的临时槽（提升到入口块，防长循环栈溢出）
	// 调试信息状态
	mod     *nir.Module // 当前模块（查行号）
	debugOn bool        // 是否生成调试信息
	// panic 位置追踪（D254）：当前函数源文件与已发射的行号，
	// 避免同一行重复发射全局写。
	curFile    string
	curPosLine int
	// curInstLine 当前正在发射的指令的源码行（emitArrayBoundsGuard 的
	// panic 路径用它写精确位置）。快路径不写 pos，所以只需记得"最近一条"。
	curInstLine     int
	curFnFile       string
	currentSubprog  int             // 当前函数的 DISubprogram ID（0 = 无）
	currentFnLine   int             // 当前函数起始行（行号回退值）
	mdOut           strings.Builder // 元数据定义文本
	mdNextID        int             // 下一个元数据 ID
	mdInvariantLoad int             // `!invariant.load` 的空 MD 节点（惰性创建）
	// mdLoopNoUnroll 是 `llvm.loop.unroll.disable` 的循环元数据 id（惰性创建）。
	// 用于「循环体含 64 位除法/取模」的循环：这类循环依赖链长，LLVM 的
	// 2x 展开反而更慢（C 对照实测 3.49s vs 3.34s）。
	mdLoopNoUnroll int
	// loopNoUnroll 当前函数里「需要禁用展开」的循环头块 ID → 元数据 id。
	loopNoUnroll map[int]int
	// blockPos 当前函数的块 ID → 顺序位置（判断回边：目标位置 <= 当前）。
	blockPos map[int]int
	// curBlock 正在发射的基本块（判断分支是否为回边）。
	curBlock *nir.BasicBlock
	// backendCfg 后端配置（MAL §3.7.1）：编译期常量，决定运行时原语
	// 走哪种物理实现。语义不变，只换生成形态。
	backendCfg Config
	mdFiles    map[string]int   // 源文件路径 → DIFile ID
	mdSubprogs map[string]int   // 函数名 → DISubprogram ID
	mdLocs     map[mdLocKey]int // (行, 作用域) → DILocation ID
	mdMainFile int              // 主文件 DIFile ID
	mdCU       int              // DICompileUnit ID
	mdSubType  int              // DISubroutineType ID
	mdIdent    int              // llvm.ident 字符串节点 ID
	// 变量调试信息（D315）
	mdBasicTypes       map[string]int // LLVM 标量类型 → DIBasicType ID
	mdVarCache         map[string]int // (变量名,类型,函数) → DILocalVariable ID
	dbgDeclareDeclared bool           // 是否已声明 llvm.dbg.declare
	mdCurFile          int            // 当前函数所在的 DIFile ID
	unimplemented      []string       // 未实现的 NIR 指令（Generate 返回错误）
	// 无栈状态机模式（backend=states）
	stateful   bool
	frameSlots map[string]int64 // "n:<name>" / "v:<id>" → 帧内偏移
	spill      map[int]bool     // 需要落槽的 VR（nir.Function.FrameSpill）
	// definedFns 本模块会真正定义的 LLVM 函数名（含 __resume）。
	// 前向调用只需要 declare 未定义的名字，否则 define 后再 declare 会被判重定义。
	definedFns map[string]bool
}

// 临时槽：push/下标赋值需要「值的地址」作为实参，但 alloca 不能放在
// 循环体内（每次迭代都涨栈，长循环栈溢出）。这里收集起来统一提升到函数
// 入口块：每条指令只会生成一次 IR 文本，循环体是同一段反复执行，故同一
// 槽位在迭代间复用是安全的（函数调用各帧独立，递归亦安全）。
type scratchAlloca struct {
	name string
	typ  string
}

// addScratchAlloca 登记一个入口块临时槽（不在此处 emit，由 flushScratchHole 统一输出）
func (cg *Codegen) addScratchAlloca(name, typ string) {
	cg.scratchAllocas = append(cg.scratchAllocas, scratchAlloca{name: name, typ: typ})
}

// bitcastIntOf 返回与给定字节数等宽的 LLVM 整型名（1→i8 … 16→i128）。
//
// 用于「临时槽按元素槽宽分配」的场景（D378）：槽宽是 8 或 16，
// 需要相应的整型类型来 alloca / store zeroinitializer / bitcast。
func bitcastIntOf(bytes int64) string {
	switch bytes {
	case 1:
		return "i8"
	case 2:
		return "i16"
	case 4:
		return "i32"
	case 16:
		return "i128"
	}
	return "i64"
}

// scratchHoleMarker 入口块中临时槽的插入点占位（函数生成后替换为真正的 alloca）。
const scratchHoleMarker = "  ;__NSOAR_SCRATCH_HOLE__\n"

// flushScratchHole 把本函数收集到的临时槽 alloca 插入到函数入口块的占位处。
// bodyStart 为本函数（不含签名行）在输出缓冲中的起始偏移。
func (cg *Codegen) flushScratchHole(bodyStart int) {
	full := cg.output.Bytes()
	marker := []byte(scratchHoleMarker)
	rel := bytes.Index(full[bodyStart:], marker)
	if rel < 0 {
		return // 无占位（非预期，安全跳过）
	}
	abs := bodyStart + rel
	var sb bytes.Buffer
	sb.Grow(len(full) + 64*len(cg.scratchAllocas))
	sb.Write(full[:abs])
	for _, s := range cg.scratchAllocas {
		fmt.Fprintf(&sb, "  %s = alloca %s\n", s.name, s.typ)
	}
	sb.Write(full[abs+len(marker):]) // 丢弃占位行本身
	cg.output.Reset()
	cg.output.Write(sb.Bytes())
	cg.scratchAllocas = nil
}

// Generate 把 NIR 模块编译成 LLVM IR。
//
// 而是记录并在返回时报告错误。
func Generate(module *nir.Module, platform *TargetPlatform) (string, error) {
	return GenerateWithConfig(module, platform, Config{})
}

// Config 代码生成的后端配置（MAL §3.7.1「后端配置是编译期常量」）。
//
// 这些开关只改变**物理实现的选择**，不改变任何可观测语义——同一份源码
// 换配置后行为完全一致，只是生成的热路径指令形态不同。
type Config struct {
	// RegionDirect 对应 MAL §3.7.1 的 `const REGION_DIRECT`：
	//   false（debug 后端）→ 每次 deref 都是一次运行时原语调用，
	//                        由运行时做全部查表与边界判断；
	//   true （release 后端）→ 运行时原语的实现切换为「间接块表直寻址」，
	//                        并由 alwaysinline 在调用点展开。
	//
	// **注意**：无论哪种取值，编译器都只发 `deref(h)` 一条语义原语，
	// 从不接触 chunks_base / 块头偏移等物理量（§9.8 铁律）。这个开关影响的是
	// 「运行时原语怎么实现」，而不是「编译器要不要自己算地址」。
	RegionDirect bool

	// Debug 调试构建：保留源码位置追踪、不做跨函数内联。
	Debug bool
}

// GenerateWithConfig 同 Generate，但允许指定后端配置。
func GenerateWithConfig(module *nir.Module, platform *TargetPlatform, cfg Config) (string, error) {
	if platform == nil {
		platform = DetectHostPlatform()
	}

	cg := &Codegen{
		output:     &bytes.Buffer{},
		platform:   platform,
		vars:       make(map[string]string),
		vrMap:      make(map[int]string),
		mod:        module,
		backendCfg: cfg,
	}

	ll := cg.generate(module)
	// 调试开关：把每个模块生成的 IR 落盘（默认关闭；排障时很有用）
	if f := os.Getenv("NSOAR_DUMP_IR"); f != "" {
		_ = os.WriteFile(f+"."+module.Name+".ll", []byte(ll), 0644)
	}
	if len(cg.unimplemented) > 0 {
		return ll, fmt.Errorf("codegen: 未实现的 NIR 指令: %s", strings.Join(cg.unimplemented, ", "))
	}
	return ll, nil
}

// generate 执行代码生成
func (cg *Codegen) generate(module *nir.Module) string {
	// 重置声明状态
	cg.resetDeclarationState()

	// 调试信息初始化（--debug）
	if module.DebugInfo {
		cg.initDebugMD()
	}

	// 模块头
	cg.output.WriteString("; ModuleID = 'Nsoar'\n")
	cg.output.WriteString(fmt.Sprintf("target datalayout = \"%s\"\n", cg.platform.GetDataLayout()))
	cg.output.WriteString(fmt.Sprintf("target triple = \"%s\"\n\n", cg.platform.GetTriple()))

	// libc 声明
	cg.emitDeclarations()

	// 全局变量
	for _, global := range module.Globals {
		cg.emitGlobalVar(global)
	}

	// linkname：先登记「Nsoar 函数名 → 显式符号名」，后续 mapFuncName 才能查到。
	// 每个模块重新填（包体内的 linkname 与主程序不共享全局状态）。
	var linkNameSyms []string
	for _, fn := range module.Functions {
		if fn.LinkName != "" {
			cg.linkNames[fn.Name] = fn.LinkName
			linkNameSyms = append(linkNameSyms, fn.LinkName)
		}
	}

	// 本模块定义的函数名（状态机另外定义 __resume）。
	// 注意必须在 cg.linkNames 建立**之后**：mapFuncName 依赖 cg.linkNames，
	// 否则拿到的不是 linkname 的真实符号名，`definedFns` 就查不到它们，
	// 后续 ensureRuntimeDecl 会为同一符号再发一条 declare（同文件内
	// define + declare → invalid redefinition，D233 暴露）。
	cg.definedFns = make(map[string]bool)
	for _, fn := range module.Functions {
		if fn.IsIntrinsic || len(fn.Blocks) == 0 {
			continue
		}
		ll := cg.mapFuncName(fn.Name)
		cg.definedFns[ll] = true
		if fn.IsStateMachine {
			cg.definedFns[ll+"__resume"] = true
		}
	}

	// linkname 函数是 ABI 实现，**没有 Nsoar 侧的调用者**（调用来自编译器生成的
	// IR 或 C 运行时）。clang -O2 会删除未被引用的全局函数，必须用
	// llvm.compiler.used 显式钉住（文档 20_extern.md §6.1）。
	usedSyms := append([]string{}, linkNameSyms...)

	// 自递归函数的前置对齐填充（性能布局，2026-11-27）。
	//
	// 实测（i9-13900 / clang 23）：朴素递归 fib 被 LLVM 改写成尾循环后，
	// 若循环首指令恰好落在新的 64B 行（函数入口 ≡ 0x30 mod 64，prologue+
	// 判定 0x10 字节），比「入口与循环同处一行」快约 15%（17.8ms → 15.2ms）。
	// 这是纯代码布局效应：两版循环的机器码逐字节相同。LLVM 的
	// -align-all-* 只能在循环前插入**会被执行**的 NOP（每次调用 4 周期，
	// 30M 次调用代价 25ms，反而更慢），因此这里改为在函数前放一个
	// **不会被调用**的 48 字节填充函数：它自己 64B 对齐，函数紧随其
	// 后 → 入口固定为 0x30 mod 64，填充位于函数标号之前、永不执行。
	//   NSOAR_FN_ALIGN_PAD=0 关闭（默认开启，仅作用于自递归函数）。
	alignPads := make(map[*nir.Function]string)
	if os.Getenv("NSOAR_FN_ALIGN_PAD") != "0" && strings.Contains(cg.platform.GetTriple(), "x86_64") {
		for _, fn := range module.Functions {
			if fn == nil || fn.IsIntrinsic || len(fn.Blocks) == 0 ||
				fn.IsStateMachine || fn.TaskEntry {
				continue
			}
			if !simpleSelfRecursiveFn(fn) {
				continue
			}
			// 链接器开启 --gc-sections 时，private 符号会被 LTO 内部化后
			// 连同 section 一起丢弃（即使列进 llvm.compiler.used），导致
			// fib 失去布局收益、慢 15%。这里用**外部**符号，由 build 阶段
			// 以 --undefined=<pad> 显式钉住；名字带函数名避免多模块链接时
			// 两个包都定义 __nsoar_align_pad_0 而重复定义。
			var b strings.Builder
			b.WriteString("__nsoar_align_pad_")
			for _, c := range fn.Name {
				if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
					(c >= '0' && c <= '9') || c == '_' {
					b.WriteRune(c)
				} else {
					b.WriteByte('_')
				}
				if b.Len() > 80 {
					break
				}
			}
			name := b.String()
			alignPads[fn] = name
			usedSyms = append(usedSyms, name)
		}
	}

	if len(usedSyms) > 0 {
		ptrList := ""
		for i, sym := range usedSyms {
			if i > 0 {
				ptrList += ", "
			}
			ptrList += fmt.Sprintf("ptr @%s", sym)
		}
		cg.output.WriteString(fmt.Sprintf("\n@llvm.compiler.used = appending global [%d x ptr] [%s], section \"llvm.metadata\"\n",
			len(usedSyms), ptrList))
	}

	// 函数
	for _, fn := range module.Functions {
		if pad, ok := alignPads[fn]; ok {
			// 空操作的 48 字节函数：64B 对齐 + `.fill 47` + `ret`，
			// 目标函数紧随其后 → 入口 ≡ 0x30 mod 64。永不调用。
			// 必须为外部符号：--gc-sections 会回收 private 的填充段。
			cg.output.WriteString(fmt.Sprintf(
				"define void @%s() align 64 {\n  call void asm sideeffect \".fill 47,1,0x90\", \"\"()\n  ret void\n}\n\n", pad))
		}
		cg.emitFunction(fn)
	}

	// 输出待声明的运行时函数。
	// 跳过本模块**自己定义**的符号：linkname 函数既产出定义（上面的函数循环），
	// 又可能被调用点登记为"待声明"，两者同时出现会让 clang 报
	// "invalid redefinition of function"（D218）。
	if len(cg.pendingDecls) > 0 {
		seen := map[string]bool{}
		var emitted []string
		for _, decl := range cg.pendingDecls {
			if at := strings.Index(decl, "@"); at >= 0 {
				name := decl[at+1:]
				if i := strings.IndexAny(name, "( "); i >= 0 {
					name = name[:i]
				}
				if cg.definedFns[name] || seen[name] {
					continue
				}
				seen[name] = true
			}
			emitted = append(emitted, decl)
		}
		if len(emitted) > 0 {
			cg.output.WriteString("\n; 运行时函数声明\n")
			for _, decl := range emitted {
				cg.output.WriteString(decl + "\n")
			}
			cg.output.WriteString("\n")
		}
	}

	// 字符串常量
	cg.emitStringConstants()

	// 调试元数据
	if cg.debugOn {
		cg.emitDebugMD()
	} else if cg.mdOut.Len() > 0 {
		// 无调试信息，但仍有非调试用元数据（如 !invariant.load 的空节点）。
		// 必须输出，否则 IR 里引用了不存在的 !N → clang 报解析错误。
		cg.output.WriteString("\n; 元数据\n")
		cg.output.WriteString(cg.mdOut.String())
	}

	return cg.output.String()
}

// emitDeclarations 输出 LLVM IR 模块头
// 只声明 libc 函数，运行时函数由 emitFunction 自动生成
func (cg *Codegen) emitDeclarations() {
	cg.output.WriteString("; libc 函数声明\n")
	cg.output.WriteString("\n")
}

// emitGlobalVar 输出全局变量
func (cg *Codegen) emitGlobalVar(global *nir.GlobalVar) {
	if global.IsExternal {
		// 定义在预编译 .ll 里：这里只声明，不发 zeroinitializer（D240）
		fmt.Fprintf(cg.output, "@%s = external global %s\n", global.Name, cg.llvmType(global.Type))
		return
	}
	keyword := "global"
	if global.IsConst {
		keyword = "constant"
	}
	if global.IsThreadLocal {
		// 线程局部存储：LLVM 负责按目标平台选 TLS 模型（Windows/ELF/Mach-O）。
		keyword = "thread_local " + keyword
	}
	llType := cg.llvmType(global.Type)
	cg.output.WriteString(fmt.Sprintf("@%s = %s %s zeroinitializer, align 8\n", global.Name, keyword, llType))
}

// emitGlobalLoad 读取全局变量。
func (cg *Codegen) emitGlobalLoad(inst *nir.GlobalLoadInst) {
	llType := cg.llvmType(inst.Typ)
	name := cg.vrName(inst.Result)
	cg.output.WriteString(fmt.Sprintf("  %s = load %s, ptr @%s\n", name, llType, inst.Name))
	cg.vrTypes[inst.Result.ID] = llType
}

// emitGlobalStore 写入全局变量。
func (cg *Codegen) emitGlobalStore(inst *nir.GlobalStoreInst) {
	llType := cg.llvmType(inst.Typ)
	val := cg.resolve(inst.Val)
	cg.output.WriteString(fmt.Sprintf("  store %s %s, ptr @%s\n", llType, val, inst.Name))
}

// emitFunction 输出函数
// simpleSelfRecursiveFn 判定「单参数、无局部槽、只调用自身」的朴素自递归函数。
// 这类函数会被 LLVM 改写成「prologue(0x10) + 尾循环」的规整形状，前置 48B
// 填充恰好把循环首指令推到新 64B 行（见 Generate 中的说明）。参数多/有槽的
// 递归函数 prologue 长度不同，固定 0x30 偏移不再是循环对齐，故不填充。
func simpleSelfRecursiveFn(fn *nir.Function) bool {
	if len(fn.Params) != 1 {
		return false
	}
	selfCalls := 0
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for _, inst := range b.Instrs {
			switch x := inst.(type) {
			case *nir.CallInst:
				if x == nil || x.Func != fn.Name {
					return false // 调用了别的函数：prologue/循环形状不可预期
				}
				selfCalls++
			case *nir.ValDeclInst, *nir.AllocaInst, *nir.StackAllocInst,
				*nir.CallIndirectInst, *nir.StateCallInst:
				return false
			}
		}
	}
	return selfCalls > 0
}

func (cg *Codegen) emitFunction(fn *nir.Function) {
	cg.currentFunc = fn.Name
	cg.curFnFile = fn.File
	cg.curPosLine = 0
	cg.isMainFunc = fn.Name == "main"
	cg.currentSubprog = 0
	cg.currentFnLine = 0
	cg.blockPos = make(map[int]int, len(fn.Blocks))
	for i, b := range fn.Blocks {
		cg.blockPos[b.ID] = i
	}
	cg.loopNoUnroll = cg.computeNoUnrollLoops(fn)

	// intrinsic 函数或无函数体的标准库/extern 函数：输出 declare（由运行时或
	// 外部 C 库提供实现）。注意：**必须**为 extern 声明输出 declare——
	// 否则 .ll 里只有 call 没有 declare，LLVM 会报
	// "use of undefined value @strlen"（文档 01_语法/20_extern.md）。
	if fn.IsIntrinsic || len(fn.Blocks) == 0 {
		llName := cg.mapFuncName(fn.Name)
		// 检查是否已经声明。
		// **同时跳过本模块已定义的符号**：linkname 函数在注册阶段会留一个
		// 空骨架，若骨架没被清掉，这里会给它发 declare，而同名 define 已在
		// 别处输出 → 同一文件内 define + declare（D233 暴露）。
		if cg.isAlreadyDeclared(llName) || (cg.definedFns != nil && cg.definedFns[llName]) {
			return
		}
		params := ""
		for i, param := range fn.Params {
			if i > 0 {
				params += ", "
			}
			llType := cg.llvmType(param.Type)
			if param.IsMut {
				// extern 的 `mut` / `out` 形参：C 侧是 `T**`（指向指针槽）。
				// 与 define 分支同一 ABI 约定（文档 20_extern.md §15）。
				params += llType + "*"
				continue
			}
			params += llType
		}
		retType := cg.llvmType(fn.ReturnType)
		cg.output.WriteString(fmt.Sprintf("declare %s @%s(%s)\n", retType, llName, params))
		// 标记为已声明，避免重复声明
		cg.markAsDeclared(llName)
		return
	}

	// 检查是否是运行时函数（由运行时库提供实现）。
	// linkname 函数本身**就是**运行时实现（只是用 Nsoar 写的），必须走定义
	// 分支，不能因为符号名以 nsoar_ 开头被当成"外部提供"而只发 declare（D218）。
	llName := cg.mapFuncName(fn.Name)
	if isRuntimeFunc(llName) && fn.LinkName == "" {
		// 检查是否已经声明
		if cg.isAlreadyDeclared(llName) {
			return
		}
		params := ""
		for i, param := range fn.Params {
			if i > 0 {
				params += ", "
			}
			params += cg.llvmType(param.Type)
		}
		retType := cg.llvmType(fn.ReturnType)
		cg.output.WriteString(fmt.Sprintf("declare %s @%s(%s)\n", retType, llName, params))
		// 标记为已声明，避免重复声明
		cg.markAsDeclared(llName)
		return
	}

	cg.vars = make(map[string]string)
	cg.params = make(map[string]string)
	cg.mutParams = make(map[string]string)
	cg.mutParamOrder = nil
	cg.paramArrCell = make(map[string]string)
	cg.mutSlot = make(map[string]string)
	cg.paramArrPtr = make(map[string]string)
	cg.paramArrLen = make(map[string]string)
	cg.h2pCSE = make(map[string]string)
	cg.valRefNameByID = make(map[int]string)
	cg.constThrough = make(map[int]nir.Value)
	cg.vrDefByID = make(map[int]nir.Instruction)
	// val_ref 索引：VR 名 → 变量名。readOnlyParamPtr 需要它把
	// `nsoar_array_get_h(%v123, ...)` 的 %v123 解回形参 `nodes`。
	//
	// 不能用 cg.vrName 预生成（它会给 VR 分配名字，破坏 emit 顺序），
	// 改按 ID 索引，在 readOnlyParamPtr 里现查。
	for _, b := range fn.Blocks {
		for _, inst := range b.Instrs {
			if vr, ok := inst.(*nir.ValRefInst); ok && vr.Result != nil {
				cg.valRefNameByID[vr.Result.ID] = vr.Name
			}
			switch x := inst.(type) {
			case *nir.TruncInst:
				if x.Result != nil {
					cg.constThrough[x.Result.ID] = x.Val
					cg.vrDefByID[x.Result.ID] = inst
				}
			case *nir.SExtInst:
				if x.Result != nil {
					cg.constThrough[x.Result.ID] = x.Val
					cg.vrDefByID[x.Result.ID] = inst
				}
			case *nir.ZExtInst:
				if x.Result != nil {
					cg.constThrough[x.Result.ID] = x.Val
					cg.vrDefByID[x.Result.ID] = inst
				}
			case *nir.BitcastInst:
				if x.Result != nil {
					cg.constThrough[x.Result.ID] = x.Val
					cg.vrDefByID[x.Result.ID] = inst
				}
			case *nir.SubInst:
				if x.Result != nil {
					cg.vrDefByID[x.Result.ID] = inst
				}
			case *nir.AddInst:
				if x.Result != nil {
					cg.vrDefByID[x.Result.ID] = inst
				}
			case *nir.MulInst:
				if x.Result != nil {
					cg.vrDefByID[x.Result.ID] = inst
				}
			}
		}
	}
	cg.curParams = fn.Params
	cg.vrMap = make(map[int]string)
	// 从 NIR 指令静态推导每个 VR 的 LLVM 类型（08_并发生命周期模型 §4.3）。
	//
	// 这是帧槽读写的**类型依据**：状态机把值按 i64 存槽，恢复时按此表还原
	// （指针 inttoptr、浮点 bitcast、窄整数 trunc）。此前该表只由 emit 函数
	// 逐条赋值，状态机变换后新建/克隆的指令可能没有覆盖 → 把 i8* 当 i64
	// 用，生成非法 IR（实测挂起函数内遍历结构体字段数组）。
	//
	// emit 函数仍会在发射时覆盖少数特殊情况（如内置函数的实际返回类型
	// 与 NIR 声明不同），这里的推导是**兜底基线**。
	cg.vrTypes = make(map[int]string)
	for id, t := range nir.BuildVRTypeMap(fn) {
		cg.vrTypes[id] = t
	}
	cg.vrCount = 0
	cg.tmpCount = 0

	if fn.IsStateMachine {
		cg.emitStateMachine(fn)
		return
	}

	llName = cg.mapFuncName(fn.Name)

	// 参数
	paramsStr := ""
	for i, param := range fn.Params {
		if i > 0 {
			paramsStr += ", "
		}
		llType := cg.llvmType(param.Type)
		if param.IsMut {
			// 可变借用参数（D309）：按引用传递 —— 形参是指向调用方槽的指针。
			// 函数入口把它 alloca 到本地槽并 store 进来（见下方 mutParamAllocas），
			// 于是函数体内所有访问都自然走 load/store，且写回对调用方可见。
			paramsStr += fmt.Sprintf("%s* %%%s", llType, param.Name)
			cg.params[param.Name] = llType // 仍记录**值**类型：函数体内按它 load/store
			cg.mutParams[param.Name] = llType
			cg.mutParamOrder = append(cg.mutParamOrder, param.Name)
			continue
		}
		paramsStr += fmt.Sprintf("%s %%%s", llType, param.Name)
		cg.params[param.Name] = llType
		// 身份单元伴生参数：登记「数组形参名 → cell 参数名」。
		// 函数体内该数组的每次访问用它直接取数据指针，不再重跑句柄解析
		// （MAL §3.7.4 的 `mut` 数组版，见 nir.Param.CellFor）。
		if param.CellFor != "" {
			cg.paramArrCell[param.CellFor] = param.Name
		}
	}
	// main 接收命令行参数（argc/argv）并存入运行时全局（os.ArgCount/os.Arg 使用）
	if cg.isMainFunc {
		paramsStr = "i32 %__main.argc, i8** %__main.argv"
		if !cg.declaredFns["@nsoar_saved_argc"] {
			// 定义在 runtime.c，.ll 侧仅外部声明
			cg.pendingDecls = append(cg.pendingDecls,
				"@nsoar_saved_argc = external global i32",
				"@nsoar_saved_argv = external global i8**")
			cg.declaredFns["@nsoar_saved_argc"] = true
		}
	}

	retType := cg.llvmType(fn.ReturnType)
	// main 函数特殊处理：返回 i32
	if cg.isMainFunc && retType == "void" {
		retType = "i32"
	}
	cg.currentRetType = retType

	// 调试信息：为函数创建 DISubprogram
	dbgAttr := ""
	if cg.debugOn {
		cg.currentSubprog = cg.subprogramMD(fn)
		// 当前函数的 DIFile（变量调试信息要引用它，D315）
		file := fn.File
		if file == "" {
			file = cg.mod.File
		}
		cg.mdCurFile = cg.fileMD(file)
		cg.currentFnLine = fn.Line
		if cg.currentFnLine <= 0 {
			cg.currentFnLine = 1
		}
		dbgAttr = fmt.Sprintf(" !dbg !%d", cg.currentSubprog)
	}
	linkage := ""
	if fn.Weak {
		// linkonce_odr「同一函数多个等价定义，链接器任选其一」——
		// 正是本场景语义（内置转发器每个编译单元各生成一份）。
		// 用 weak 不够：weak 在 COFF 下会生成按「符号+组」命名的 COMDAT，
		// 组名含目标符号，跨单元仍可能冲突。
		linkage = "linkonce_odr "
	}
	attrSuffix := ""
	if fn.AlwaysInline {
		// LLVM 函数属性：alwaysinline 强制内联 + inlinehint 提高优先级。
		// 写在 define 行 `{` 之前（与 !dbg 并列）。
		attrSuffix = " alwaysinline inlinehint"
	}
	cg.output.WriteString(fmt.Sprintf("\ndefine %s%s @%s(%s)%s%s {\n",
		linkage, retType, llName, paramsStr, attrSuffix, dbgAttr))
	bodyStart := cg.output.Len()

	// 第一遍：收集所有 alloca 指令（需要移到入口块；同名去重，首见优先）
	// 核心 AllocaInst（降级产生的临时槽）同样提升：否则循环体内每次迭代
	// 都会分配栈空间，长循环栈溢出
	cg.allocas = nil
	cg.coreAllocas = nil
	cg.stackAllocas = nil
	cg.scratchAllocas = nil
	cg.inlineSlots = make(map[string]int64)
	cg.inlineSlotTypes = make(map[string]string)
	seenAllocas := make(map[string]bool)
	for _, block := range fn.Blocks {
		for _, inst := range block.Instrs {
			if decl, ok := inst.(*nir.ValDeclInst); ok {
				if decl.InlineSlot && decl.InlineSize > 0 {
					cg.inlineSlots[decl.Name] = decl.InlineSize
					cg.inlineSlotTypes[decl.Name] = decl.Typ
				}
				if !seenAllocas[decl.Name] {
					seenAllocas[decl.Name] = true
					cg.allocas = append(cg.allocas, decl)
				}
			} else if alloc, ok := inst.(*nir.AllocaInst); ok {
				cg.coreAllocas = append(cg.coreAllocas, alloc)
			} else if salloc, ok := inst.(*nir.StackAllocInst); ok {
				cg.stackAllocas = append(cg.stackAllocas, salloc)
			}
		}
	}

	// 基本块
	for _, block := range fn.Blocks {
		cg.emitBlock(block)
	}

	// 把 push/下标赋值收集的临时槽 alloca 提升到入口块（长循环不再涨栈）
	cg.flushScratchHole(bodyStart)

	cg.output.WriteString("}\n")
}

// emitBlock 输出基本块
func (cg *Codegen) emitBlock(block *nir.BasicBlock) {
	cg.curBlock = block
	// 使用 bb.%d 格式作为标签，与分支指令一致
	cg.output.WriteString(fmt.Sprintf("\nbb.%d:\n", block.ID))
	// 块内句柄解析 CSE：同一句柄在同一基本块内解析一次即可。
	//
	// 前提：nsoar_handle_to_ptr 是**纯查表读**（只读 arena 表与块头，
	// 不分配、不改水位）。块内两次解析之间若发生了分配，句柄本身仍指向
	// 同一 slot（MAL：句柄是逻辑坐标，扩容/换块不改变它），因此解析结果
	// 恒等。跨块不做——块边界意味着控制流汇合，保守放弃。
	//
	// 收益：`nodes.len()` 与 `nodes.push(...)` 用同一句柄，原先各解析一次。
	// trees 的 build() 每节点 2 次解析 → 1 次。
	cg.h2pCSE = make(map[string]string)

	// 在入口块中输出所有 alloca 指令
	// 零初始化：提前退出（早 return）时变量可能尚未赋值，
	// 作用域结束的 drop 读到的是 null（释放函数均为 null 安全）
	if block.ID == 0 {
		// panic 位置信息（D254）：函数入口先写一次「文件:行」作兜底。
		// 更精确的语句行号由 emitPosUpdate 在可能 panic 的指令前更新。
		cg.emitPosUpdate(cg.curFnFile, cg.currentFnLine, true)
		// main 入口：初始化控制台（UTF-8）并保存命令行参数（os.ArgCount / os.Arg）
		if cg.isMainFunc {
			if !cg.isAlreadyDeclared("nsoar_init_console") {
				cg.pendingDecls = append(cg.pendingDecls, "declare void @nsoar_init_console()")
				cg.markAsDeclared("nsoar_init_console")
			}
			cg.output.WriteString("  call void @nsoar_init_console()\n")
			cg.output.WriteString("  store i32 %__main.argc, i32* @nsoar_saved_argc\n")
			cg.output.WriteString("  store i8** %__main.argv, i8*** @nsoar_saved_argv\n")
			// 全局变量先于任何依赖成员的初始化执行（nsr_init_globals 由
			// 运行时提供；没有全局初值时该符号不存在，跳过）。
			if cg.mod != nil && cg.mod.GetFunction("nsr_init_globals") != nil {
				cg.output.WriteString("  call void @nsr_init_globals()\n")
			}
			// 运行时初始化入口由运行时的 nsoar_runtime_init 提供，但**不在这里
			// 调用**：实测在 main 入口调用会让并发用例出现随机挂死（约 1/5），
			// 而运行时的全局并不依赖它（常量已内联、arena 上下文按执行流懒建）。
			// 该符号仍由 libruntime.a 导出，供将来需要时显式调用。
		}
		// mut 参数（D309）：把「指向调用方槽的指针」落到本地槽，
		// 之后函数体内的 ValRefInst/WriteInst 全部按局部变量处理。
		// mut 参数（D309）形参本身就是 `T**`（指向调用方槽），直接用，不建本地槽。
		for _, mp := range cg.mutParamOrder {
			cg.mutSlot[mp] = "%" + mp
			cg.vars[mp] = cg.mutParams[mp] // 值类型，供 emitWrite/emitValRef 取
		}
		for _, alloca := range cg.allocas {
			if size, ok := cg.inlineSlots[alloca.Name]; ok {
				// P2b-2c：槽本体直存——按字节分配并入口清零。
				cg.output.WriteString(fmt.Sprintf("  %%%s = alloca i8, i64 %d, align 8\n", alloca.Name, size))
				cg.output.WriteString(fmt.Sprintf("  call void @nsoar_memzero(i8* %%%s, i64 %d)\n", alloca.Name, size))
				cg.vars[alloca.Name] = "i8*"
				cg.declareLocalVar(alloca.Name, "i8*", alloca.Line)
				continue
			}
			llType := cg.llvmType(alloca.Typ)
			cg.output.WriteString(fmt.Sprintf("  %%%s = alloca %s\n", alloca.Name, llType))
			cg.output.WriteString(fmt.Sprintf("  store %s zeroinitializer, %s* %%%s\n", llType, llType, alloca.Name))
			cg.vars[alloca.Name] = llType
			// 变量调试信息（D315）：把名字/类型/行号绑定到这个 alloca，
			// 否则调试器只能显示「执行到第 N 行」，看不到变量值。
			cg.declareLocalVar(alloca.Name, llType, alloca.Line)
		}
		// 核心 AllocaInst 提升（降级产生的临时槽，无需零初始化：使用前必先 store）
		for _, alloc := range cg.coreAllocas {
			llType := cg.llvmType(alloc.Typ)
			name := cg.vrName(alloc.Result)
			cg.output.WriteString(fmt.Sprintf("  %s = alloca %s\n", name, llType))
			cg.vrTypes[alloc.Result.ID] = llType + "*"
		}
		// 逃逸分析的栈本体：提升到入口（跨迭代复用），入口清零
		// （声明点也会清零——循环复用槽位时残留上一轮的已释放指针必须擦除）
		if (len(cg.stackAllocas) > 0 || len(cg.inlineSlots) > 0) && !cg.isAlreadyDeclared("nsoar_memzero") {
			cg.pendingDecls = append(cg.pendingDecls, "declare void @nsoar_memzero(i8*, i64)")
			cg.markAsDeclared("nsoar_memzero")
		}
		for _, salloc := range cg.stackAllocas {
			name := cg.vrName(salloc.Result)
			cg.output.WriteString(fmt.Sprintf("  %s = alloca i8, i64 %d, align 8\n", name, salloc.Size))
			// 字面量覆盖全部字段的栈本体：入口清零可省（NoZero）。
			if !salloc.NoZero {
				cg.output.WriteString(fmt.Sprintf("  call void @nsoar_memzero(i8* %s, i64 %d)\n", name, salloc.Size))
			}
			cg.vrTypes[salloc.Result.ID] = "i8*"
		}
		// 只读数组/Map 参数的 direct_load 指针缓存（MAL §3.7.4）：
		// 区间静止成立（函数体内不写该参数、不转移所有权、无挂起点——
		// 语义层 paramEffects 的 EffectReadOnly 即该证明），于是在入口
		// 解析一次句柄得到数据段指针存进局部槽，函数体内每次 a[i] 直接
		// 用它，跳过 nsoar_handle_to_ptr 的整条解析链。
		for _, p := range cg.curParams {
			if !p.IsReadOnly {
				continue
			}
			name := p.Name
			// 直接发射成**纯 SSA 值**（不经 alloca）：
			//  - 指针缓存：`%<p>.dlv = call handle_to_ptr(...)`
			//  - 长度缓存：`%<p>.dlln = load ...`
			// 二者在函数入口求值一次，函数体内所有访问直接引用。
			//
			// 为什么不用 alloca：LLVM 对 alloca 的 load 做提升需要证明
			// 「循环内没有 store 且没有可能别名它的调用」。递归调用
			// `call @walk(...)` 会让它保守（实测 hot loop 每轮重读 len）。
			// 用 SSA 值则天然是循环不变量，LLVM 直接提到循环外。
			cg.ensureHandleToPtrDecl()
			cg.output.WriteString(fmt.Sprintf("  %%%s.dlv = call i8* @nsoar_handle_to_ptr(i64 %%%s)\n", name, name))
			cg.output.WriteString(fmt.Sprintf("  %%%s.dllv = getelementptr i8, i8* %%%s.dlv, i64 -16\n", name, name))
			// `!invariant.load`：告诉 LLVM 该地址在函数生命周期内内容不变。
			// 这是**语言层保证**（MAL §3.7.4 区间静止：只读形参不 push/remove/
			// 重绑定），LLVM 自己证不出来——递归调用 `call @walk(...)` 会让它
			// 保守地认为数组头可能被改写，于是在 hot loop 里每轮重新 load len
			// （实测 trees 的 walk 每节点多一次 load，占其耗时显著部分）。
			cg.output.WriteString(fmt.Sprintf("  %%%s.dlln = load i64, i8* %%%s.dllv, !invariant.load !%d\n", name, name, cg.invariantLoadMD()))
			cg.paramArrPtr[p.Name] = "%" + name + ".dlv"
			cg.paramArrLen[p.Name] = "%" + name + ".dlln"
		}
		// 临时槽占位：函数生成结束后在此插入 push/下标赋值所需的 scratch alloca
		// （避免在循环体内 emit alloca 导致长循环栈溢出）。
		cg.output.WriteString(scratchHoleMarker)
	}

	for _, inst := range block.Instrs {
		cg.emitInstructionDebug(inst)
	}
	if block.Terminator != nil {
		cg.emitInstructionDebug(block.Terminator)
	} else {
		// 空块需要一个终结指令
		if cg.isMainFunc {
			cg.output.WriteString("  ret i32 0\n")
		} else {
			cg.output.WriteString("  ret void\n")
		}
	}
}

// emitInstruction 输出指令
func (cg *Codegen) emitInstruction(inst nir.Instruction) {
	switch i := inst.(type) {
	// 核心指令
	case *nir.AddInst:
		cg.emitAdd(i)
	case *nir.SubInst:
		cg.emitSub(i)
	case *nir.MulInst:
		cg.emitMul(i)
	case *nir.DivInst:
		cg.emitDiv(i)
	case *nir.ModInst:
		cg.emitMod(i)
	case *nir.ICmpInst:
		cg.emitICmp(i)
	case *nir.FCmpInst:
		cg.emitFCmp(i)
	case *nir.AndInst:
		cg.emitAnd(i)
	case *nir.OrInst:
		cg.emitOr(i)
	case *nir.NotInst:
		cg.emitNot(i)
	case *nir.BitAndInst:
		cg.emitBitAnd(i)
	case *nir.BitOrInst:
		cg.emitBitOr(i)
	case *nir.BitXorInst:
		cg.emitBitXor(i)
	case *nir.BitNotInst:
		cg.emitBitNot(i)
	case *nir.ShlInst:
		cg.emitShl(i)
	case *nir.ShrInst:
		cg.emitShr(i)
	case *nir.AllocaInst:
		cg.emitAlloca(i)
	case *nir.StackAllocInst:
		cg.emitStackAlloc(i)
	case *nir.StateDispatchInst:
		cg.emitStateDispatch(i)
	case *nir.SuspendInst:
		cg.emitSuspend(i)
	case *nir.StateReturnInst:
		cg.emitStateReturn(i)
	case *nir.FrameAllocInst:
		cg.emitFrameAlloc(i)
	case *nir.FrameFreeInst:
		cg.emitFrameFree(i)
	case *nir.StateCallInst:
		cg.emitStateCall(i)
	case *nir.CancelDropsInst:
		cg.emitCancelDrop(i)
	case *nir.AssumeInst:
		// 编译期契约：只用于静态证明，不生成运行期检查。
	case *nir.CancelDeferInst:
		cg.emitCancelDefer(i)
	case *nir.CancelStateCallInst:
		cg.emitCancelStateCall(i)
	case *nir.CancelReturnInst:
		cg.emitCancelReturn(i)
	case *nir.LoadInst:
		cg.emitLoad(i)
	case *nir.StoreInst:
		cg.emitStore(i)
	case *nir.BranchInst:
		cg.emitBranch(i)
	case *nir.CondBranchInst:
		cg.emitCondBranch(i)
	case *nir.CallInst:
		cg.emitCall(i)
	case *nir.CallIndirectInst:
		cg.emitCallIndirect(i)
	case *nir.PtrToIntInst:
		cg.emitPtrToInt(i)
	case *nir.IntToPtrInst:
		cg.emitIntToPtr(i)
	case *nir.AtomicInst:
		cg.emitAtomic(i)
	case *nir.TupleSetInst:
		cg.emitTupleSet(i)
	case *nir.TupleGetInst:
		cg.emitTupleGet(i)
	case *nir.BitcastInst:
		cg.emitBitcast(i)
	case *nir.TruncInst:
		cg.emitTrunc(i)
	case *nir.SExtInst:
		cg.emitSExt(i)
	case *nir.ZExtInst:
		cg.emitZExt(i)
	case *nir.FPExtInst:
		cg.emitFPExt(i)
	case *nir.FPTruncInst:
		cg.emitFPTrunc(i)
	case *nir.SitToFpInst:
		cg.emitSitToFp(i)
	case *nir.FPToSiInst:
		cg.emitFPToSi(i)
	case *nir.ReturnInst:
		cg.emitReturn(i)
	case *nir.ValDeclInst:
		cg.emitValDecl(i)
	case *nir.ValRefInst:
		cg.emitValRef(i)
	case *nir.ValAddrInst:
		cg.emitValAddr(i)
	case *nir.ElemAddrInst:
		cg.emitElemAddr(i)
	case *nir.GlobalAddrInst:
		cg.emitGlobalAddr(i)
	case *nir.WriteInst:
		cg.emitWrite(i)
	case *nir.GlobalLoadInst:
		cg.emitGlobalLoad(i)
	case *nir.GlobalStoreInst:
		cg.emitGlobalStore(i)
	case *nir.ScopeBeginInst:
		// 词法作用域进入：记录 arena 水位（空栈/无 arena 操作时为零成本 TLS 写）
		cg.emitScopeBegin(i)
	case *nir.ScopeEndInst:
		// 不生成代码
	case *nir.CompactInst:
		cg.emitCompact(i)
	case *nir.ArrPushInst:
		cg.emitArrPush(i)
	case *nir.ArrAppendInst:
		cg.emitArrAppend(i)
	case *nir.ArrReserveInst:
		cg.emitArrReserve(i)
	case *nir.ArrPopInst:
		cg.emitArrPop(i)
	case *nir.ArrRemoveInst:
		cg.emitArrRemove(i)
	case *nir.MapDelInst:
		cg.emitMapDel(i)
	case *nir.MapHasInst:
		cg.emitMapHas(i)
	case *nir.MapLenInst:
		cg.emitMapLen(i)
	case *nir.MapKeysInst:
		cg.emitMapKeys(i)
	case *nir.MapValuesInst:
		cg.emitMapValues(i)
	case *nir.StructGetInst:
		cg.emitStructGet(i)
	case *nir.StructSetInst:
		cg.emitStructSet(i)
	default:
		// 不静默生成错误二进制：记录并在 Generate 返回错误
		cg.unimplemented = append(cg.unimplemented, fmt.Sprintf("%T", inst))
		cg.output.WriteString(fmt.Sprintf("  ; 未实现: %T\n", inst))
	}
}

// --- 核心指令发射 ---

func (cg *Codegen) emitAdd(inst *nir.AddInst) {
	result := cg.vrName(inst.Result)
	llType := cg.llvmType(inst.Typ)
	if llType == "double" || llType == "float" {
		cg.output.WriteString(fmt.Sprintf("  %s = fadd %s %s, %s\n", result, llType, cg.resolve(inst.LHS), cg.resolve(inst.RHS)))
	} else {
		cg.output.WriteString(fmt.Sprintf("  %s = add %s %s, %s\n", result, llType, cg.resolve(inst.LHS), cg.resolve(inst.RHS)))
	}
	cg.vrTypes[inst.Result.ID] = llType
}

func (cg *Codegen) emitSub(inst *nir.SubInst) {
	result := cg.vrName(inst.Result)
	llType := cg.llvmType(inst.Typ)
	if llType == "double" || llType == "float" {
		cg.output.WriteString(fmt.Sprintf("  %s = fsub %s %s, %s\n", result, llType, cg.resolve(inst.LHS), cg.resolve(inst.RHS)))
	} else {
		cg.output.WriteString(fmt.Sprintf("  %s = sub %s %s, %s\n", result, llType, cg.resolve(inst.LHS), cg.resolve(inst.RHS)))
	}
	cg.vrTypes[inst.Result.ID] = llType
}

func (cg *Codegen) emitMul(inst *nir.MulInst) {
	result := cg.vrName(inst.Result)
	llType := cg.llvmType(inst.Typ)
	if llType == "double" || llType == "float" {
		cg.output.WriteString(fmt.Sprintf("  %s = fmul %s %s, %s\n", result, llType, cg.resolve(inst.LHS), cg.resolve(inst.RHS)))
	} else {
		cg.output.WriteString(fmt.Sprintf("  %s = mul %s %s, %s\n", result, llType, cg.resolve(inst.LHS), cg.resolve(inst.RHS)))
	}
	cg.vrTypes[inst.Result.ID] = llType
}

func (cg *Codegen) emitDiv(inst *nir.DivInst) {
	result := cg.vrName(inst.Result)
	llType := cg.llvmType(inst.Typ)
	if llType == "double" || llType == "float" {
		cg.output.WriteString(fmt.Sprintf("  %s = fdiv %s %s, %s\n", result, llType, cg.resolve(inst.LHS), cg.resolve(inst.RHS)))
	} else if op, ok := nativeConstDivOp(inst.Typ, inst.RHS, "sdiv", "udiv"); ok {
		// 除数是编译期非零常量（且非 -1）：直接发原生 sdiv/udiv。
		// 非零 → 不可能除零 panic；非 -1 → 不触发 INT64_MIN/-1 溢出语义；
		// LLVM 可对常量除数做乘高位强度削减（Go/Rust 同款），热循环不再每步一次调用。
		cg.output.WriteString(fmt.Sprintf("  %s = %s i64 %s, %s\n", result, op, cg.resolve(inst.LHS), cg.resolve(inst.RHS)))
	} else {
		// 整数除法走运行时检查（sdiv 除零是硬件异常，无用户可见信息 → panic 带消息）。
		// 无符号 64 位使用 udiv 版本（高位为 1 时按有符号会得到错误结果）。
		cg.emitGuardedDivMod(inst.Result, inst.LHS, inst.RHS, inst.Typ, true, cg.instLine(inst))
	}
	cg.vrTypes[inst.Result.ID] = llType
}

// nativeConstDivOp 判断能否用原生 sdiv/srem（i64）替代运行时调用：
// 仅当结果类型为 i64 且除数是编译期常量，并且不会触发「除以零 panic」或
// 「INT64_MIN / -1 溢出」两条必须走运行时的语义。无符号除数只需非零。
func nativeConstDivOp(typ string, rhs nir.Value, signedOp, unsignedOp string) (string, bool) {
	if nir.MapTypeToLLVM(typ) != "i64" {
		return "", false
	}
	c, ok := rhs.(*nir.ConstInt)
	if !ok || c.Val == 0 {
		return "", false
	}
	if _, unsigned, ok := intTypeInfo(typ); ok && unsigned {
		return unsignedOp, true
	}
	if c.Val == -1 {
		return "", false // Go 语义：INT64_MIN/-1 与 % -1 特殊，交运行时
	}
	return signedOp, true
}

func (cg *Codegen) emitMod(inst *nir.ModInst) {
	result := cg.vrName(inst.Result)
	llType := cg.llvmType(inst.Typ)
	if llType == "double" || llType == "float" {
		cg.output.WriteString(fmt.Sprintf("  %s = frem %s %s, %s\n", result, llType, cg.resolve(inst.LHS), cg.resolve(inst.RHS)))
	} else if op, ok := nativeConstDivOp(inst.Typ, inst.RHS, "srem", "urem"); ok {
		// 除数是编译期非零常量（且非 -1）：直接发原生 srem/urem，LLVM 强度削减。
		cg.output.WriteString(fmt.Sprintf("  %s = %s i64 %s, %s\n", result, op, cg.resolve(inst.LHS), cg.resolve(inst.RHS)))
	} else {
		// 整数取模走运行时检查（srem 对零取模是硬件异常 → panic 带消息）
		cg.emitGuardedDivMod(inst.Result, inst.LHS, inst.RHS, inst.Typ, false, cg.instLine(inst))
	}
	cg.vrTypes[inst.Result.ID] = llType
}

func (cg *Codegen) emitICmp(inst *nir.ICmpInst) {
	result := cg.vrName(inst.Result)
	llType := cg.llvmType(inst.Typ)
	lhs := cg.resolve(inst.LHS)
	rhs := cg.resolve(inst.RHS)
	// 指针比较：两边都是 i8*，空指针必须写成 null 而不是整数 0
	// （`icmp eq i8* %p, 0` 非法）。`p == nil` / `p.isNull()` 走这里。
	if llType == "i8*" {
		if lhs == "0" || inst.LHS == nil {
			lhs = "null"
		}
		if rhs == "0" || inst.RHS == nil {
			rhs = "null"
		}
	}
	cg.output.WriteString(fmt.Sprintf("  %s = icmp %s %s %s, %s\n", result, inst.Cond, llType, lhs, rhs))
	cg.vrTypes[inst.Result.ID] = "i1"
}

func (cg *Codegen) emitFCmp(inst *nir.FCmpInst) {
	result := cg.vrName(inst.Result)
	llType := cg.llvmType(inst.Typ)
	cg.output.WriteString(fmt.Sprintf("  %s = fcmp %s %s %s, %s\n", result, inst.Cond, llType, cg.resolve(inst.LHS), cg.resolve(inst.RHS)))
	cg.vrTypes[inst.Result.ID] = "i1"
}

func (cg *Codegen) emitAnd(inst *nir.AndInst) {
	result := cg.vrName(inst.Result)
	cg.output.WriteString(fmt.Sprintf("  %s = and i1 %s, %s\n", result, cg.resolve(inst.LHS), cg.resolve(inst.RHS)))
	cg.vrTypes[inst.Result.ID] = "i1"
}

func (cg *Codegen) emitOr(inst *nir.OrInst) {
	result := cg.vrName(inst.Result)
	cg.output.WriteString(fmt.Sprintf("  %s = or i1 %s, %s\n", result, cg.resolve(inst.LHS), cg.resolve(inst.RHS)))
	cg.vrTypes[inst.Result.ID] = "i1"
}

func (cg *Codegen) emitNot(inst *nir.NotInst) {
	result := cg.vrName(inst.Result)
	cg.output.WriteString(fmt.Sprintf("  %s = xor i1 %s, 1\n", result, cg.resolve(inst.Val)))
	cg.vrTypes[inst.Result.ID] = "i1"
}

// bitOpLLType 位运算的操作数 LLVM 类型（Typ 为空时沿用历史的 i64）
func bitOpLLType(typ string) string {
	ll := nir.MapTypeToLLVM(typ)
	switch ll {
	case "i1", "i8", "i16", "i32", "i64", "i128":
		return ll
	}
	return "i64"
}

// intTypeInfo 返回 NIR 类型串的整数位宽与符号性（非整数类型返回 ok=false）
func intTypeInfo(typ string) (bits int, unsigned bool, ok bool) {
	switch typ {
	case "i8":
		return 8, false, true
	case "u8":
		return 8, true, true
	case "i16":
		return 16, false, true
	case "u16":
		return 16, true, true
	case "i32":
		return 32, false, true
	case "u32":
		return 32, true, true
	case "i64":
		return 64, false, true
	case "u64":
		return 64, true, true
	case "i128":
		return 128, false, true
	case "u128":
		return 128, true, true
	}
	return 0, false, false
}

// llvmIntWidth 返回整数 LLVM 类型的位宽（用于移位越界检查）
func llvmIntWidth(ll string) int {
	switch ll {
	case "i1":
		return 1
	case "i8":
		return 8
	case "i16":
		return 16
	case "i32":
		return 32
	case "i64":
		return 64
	case "i128":
		return 128
	}
	return 64
}

func (cg *Codegen) emitBitAnd(inst *nir.BitAndInst) {
	result := cg.vrName(inst.Result)
	ll := bitOpLLType(inst.Typ)
	cg.output.WriteString(fmt.Sprintf("  %s = and %s %s, %s\n", result, ll, cg.resolve(inst.LHS), cg.resolve(inst.RHS)))
	cg.vrTypes[inst.Result.ID] = ll
}

func (cg *Codegen) emitBitOr(inst *nir.BitOrInst) {
	result := cg.vrName(inst.Result)
	ll := bitOpLLType(inst.Typ)
	cg.output.WriteString(fmt.Sprintf("  %s = or %s %s, %s\n", result, ll, cg.resolve(inst.LHS), cg.resolve(inst.RHS)))
	cg.vrTypes[inst.Result.ID] = ll
}

func (cg *Codegen) emitBitXor(inst *nir.BitXorInst) {
	result := cg.vrName(inst.Result)
	ll := bitOpLLType(inst.Typ)
	cg.output.WriteString(fmt.Sprintf("  %s = xor %s %s, %s\n", result, ll, cg.resolve(inst.LHS), cg.resolve(inst.RHS)))
	cg.vrTypes[inst.Result.ID] = ll
}

func (cg *Codegen) emitBitNot(inst *nir.BitNotInst) {
	result := cg.vrName(inst.Result)
	ll := bitOpLLType(inst.Typ)
	cg.output.WriteString(fmt.Sprintf("  %s = xor %s %s, -1\n", result, ll, cg.resolve(inst.Val)))
	cg.vrTypes[inst.Result.ID] = ll
}

func (cg *Codegen) emitShl(inst *nir.ShlInst) {
	cg.emitGuardedShift(inst.Result, inst.LHS, inst.RHS, inst.Typ, "shl", cg.instLine(inst))
}

func (cg *Codegen) emitShr(inst *nir.ShrInst) {
	// 无符号：逻辑右移；有符号：算术右移
	op := "ashr"
	if _, unsigned, ok := intTypeInfo(inst.Typ); ok && unsigned {
		op = "lshr"
	}
	cg.emitGuardedShift(inst.Result, inst.LHS, inst.RHS, inst.Typ, op, cg.instLine(inst))
}

// emitGuardedDivMod 把整数除法/取模**直接发射成 IR 指令**，不再调用 C 运行时。
//   - 除零 → 分支到 nsoar_panic（消息与旧运行时一致）
//   - 有符号且除数为 -1 → Go 语义：商 = 0 - a（回绕，INT64_MIN 得自身），
//     余数 = 0；避免 sdiv/srem 在 INT64_MIN/-1 上的 UB
//
// 这些是**编译器语义底座**，用 IR 发射而非库函数：既消除自引用
// （Nsoar 的 `/` 不再依赖 C 函数），也让 LLVM 能做常量传播与强度削减。
func (cg *Codegen) emitGuardedDivMod(resultVR *nir.VirtualRegister, lhs, rhs nir.Value, typ string, isDiv bool, line int) {
	bits, unsigned, ok := intTypeInfo(typ)
	if !ok {
		bits = 64
	}
	// 操作数位宽：窄类型（i8/i16/i32）在 NIR 里已按 i64 存储，只有
	// i128/u128 是真正的 128 位。用 LLVM 类型串避免硬编码 i64——
	// 此前一律发 i64 指令，对 i128 会生成
	// `icmp eq i64 %x128, 0`（类型不匹配，LLVM 直接报错）。
	ll := "i64"
	if bits == 128 {
		ll = "i128"
	}
	op := "sdiv"
	msg := "整数除以零"
	if isDiv {
		if unsigned {
			op = "udiv"
		}
	} else {
		op = "srem"
		msg = "整数对零取模"
		if unsigned {
			op = "urem"
		}
	}

	lhsS, rhsS := cg.resolve(lhs), cg.resolve(rhs)
	result := cg.vrName(resultVR)

	// 除零路径的源码位置（D254）：常量除数已被语义层拒绝，这里只处理
	// 运行期除数；在守卫前写一次「文件:行」，panic 输出才不会是 ":0"。
	cg.emitPosUpdate(cg.curFnFile, line, false)

	// ---- 常量除数：直接发射裸指令（D269）----
	//
	// 除数在编译期已知时，除零与「除数为 -1」两种情况都能静态判定：
	//   · 除数 != 0 → 无需判零分支；
	//   · 除数 != -1 → 无需回绕分支。
	// 原先无条件发射这两套检查，导致 `x % 97` 这种最常见的写法在热循环里
	// 多出两个 icmp + 两个分支，还阻止了 LLVM 把它降成乘法逆元
	// （实测 workload 基准 n=100/it=50000 比 Go 慢 49%）。
	if ci, ok := rhs.(*nir.ConstInt); ok {
		// 128 位常量（BigVal）的 Val 字段无意义（字面量超 int64 时为 0），
		// 不能据此判定「除数为 0 / -1」。它必然非零（字面量），直接发射
		// 裸指令，除零/溢出由 LLVM 在 i128 上处理（D378）。
		if ci.BigVal != "" {
			cg.output.WriteString(fmt.Sprintf("  %s = %s "+ll+" %s, %s\n", result, op, lhsS, rhsS))
			return
		}
		if ci.Val == 0 {
			// 常量 0：语义层已报编译错误；这里仍发射 panic 是为了让任何
			// 绕过语义检查的路径在运行期明确失败。必须先给 result 一个定义：
			// 后续 reachable 块里的 store 会引用它，LLVM 对未定义 SSA 值
			// 直接拒绝（错误信息还会伪装成链接失败）。
			cg.output.WriteString(fmt.Sprintf("  %s = %s "+ll+" %s, 1\n", result, op, lhsS))
			cg.emitPanicCall(msg)
			cg.output.WriteString("  unreachable\n")
			return
		}
		if ci.Val == -1 && !unsigned {
			// 常量 -1：语义等价于内联的两种情况
			if isDiv {
				cg.output.WriteString(fmt.Sprintf("  %s = sub "+ll+" 0, %s\n", result, lhsS))
			} else {
				cg.output.WriteString(fmt.Sprintf("  %s = mul "+ll+" %s, 0\n", result, lhsS))
			}
			return
		}
		cg.output.WriteString(fmt.Sprintf("  %s = %s "+ll+" %s, %s\n", result, op, lhsS, rhsS))
		return
	}

	n := cg.shSeq()
	isZero := fmt.Sprintf("%%dm_zero.%d", n)
	okBB := fmt.Sprintf("%%dm_ok.%d", n)
	panicBB := fmt.Sprintf("%%dm_panic.%d", n)
	doneBB := fmt.Sprintf("%%dm_done.%d", n)
	negOneBB := fmt.Sprintf("%%dm_neg1.%d", n)
	calcBB := fmt.Sprintf("%%dm_calc.%d", n)

	cg.output.WriteString(fmt.Sprintf("  %s = icmp eq "+ll+" %s, 0\n", isZero, rhsS))
	cg.output.WriteString(fmt.Sprintf("  br i1 %s, label %s, label %s\n", isZero, panicBB, okBB))

	cg.output.WriteString(fmt.Sprintf("%s:\n", lblOf(panicBB)))
	cg.emitPanicCall(msg)
	cg.output.WriteString("  unreachable\n")

	cg.output.WriteString(fmt.Sprintf("%s:\n", lblOf(okBB)))
	if !unsigned {
		negOne := fmt.Sprintf("%%dm_neg.%d", n)
		cg.output.WriteString(fmt.Sprintf("  %s = icmp eq "+ll+" %s, -1\n", negOne, rhsS))
		cg.output.WriteString(fmt.Sprintf("  br i1 %s, label %s, label %s\n", negOne, negOneBB, calcBB))
		// 两个分支各写独立临时，done 块用 phi 合并（同一寄存器不能在两块赋值）
		negVal := fmt.Sprintf("%%dm_nv.%d", n)
		calcVal := fmt.Sprintf("%%dm_cv.%d", n)
		cg.output.WriteString(fmt.Sprintf("%s:\n", lblOf(negOneBB)))
		if isDiv {
			cg.output.WriteString(fmt.Sprintf("  %s = sub "+ll+" 0, %s\n", negVal, lhsS))
		} else {
			cg.output.WriteString(fmt.Sprintf("  %s = mul "+ll+" %s, 0\n", negVal, lhsS))
		}
		cg.output.WriteString(fmt.Sprintf("  br label %s\n", doneBB))
		cg.output.WriteString(fmt.Sprintf("%s:\n", lblOf(calcBB)))
		cg.output.WriteString(fmt.Sprintf("  %s = %s "+ll+" %s, %s\n", calcVal, op, lhsS, rhsS))
		cg.output.WriteString(fmt.Sprintf("  br label %s\n", doneBB))
		cg.output.WriteString(fmt.Sprintf("%s:\n", lblOf(doneBB)))
		// phi 的「来自哪个块」必须带 % 前缀（与标签定义处相反）
		cg.output.WriteString(fmt.Sprintf("  %s = phi "+ll+" [ %s, %s ], [ %s, %s ]\n",
			result, negVal, negOneBB, calcVal, calcBB))
		cg.vrTypes[resultVR.ID] = ll
		return
	} else {
		cg.output.WriteString(fmt.Sprintf("  %s = %s "+ll+" %s, %s\n", result, op, lhsS, rhsS))
		cg.output.WriteString(fmt.Sprintf("  br label %s\n", doneBB))
		cg.output.WriteString(fmt.Sprintf("%s:\n", lblOf(doneBB)))
	}
	cg.vrTypes[resultVR.ID] = ll
}

// constShiftAmount 判定移位量是不是编译期常量，穿透窄整数转换链。
//
// `rotr(e, u32(6))` 里的 6 在 NIR 中不是裸 ConstInt，而是
// `zext(trunc 6)`——直接判类型会漏掉，守卫因此无法消除。
// 这里沿 trunc/sext/zext/bitcast 一路回溯到常量。
func (cg *Codegen) constShiftAmount(v nir.Value) (int64, bool) {
	for depth := 0; depth < 16 && v != nil; depth++ {
		if ci, ok := v.(*nir.ConstInt); ok {
			return ci.Val, true
		}
		vr, ok := v.(*nir.VirtualRegister)
		if !ok {
			return 0, false
		}
		// 直接是常量载体（trunc/sext/zext/bitcast）
		if next, ok := cg.constThrough[vr.ID]; ok {
			v = next
			continue
		}
		// 常量二元表达式（`32 - n`）：两侧都能求值就当场算。
		// 这在 rotr 里是 `x << (32 - n)`，n 已被内联成常量后这里才能折叠。
		inst, ok := cg.vrDefByID[vr.ID]
		if !ok {
			return 0, false
		}
		switch d := inst.(type) {
		case *nir.SubInst:
			l, ok1 := cg.constShiftAmount(d.LHS)
			r, ok2 := cg.constShiftAmount(d.RHS)
			if ok1 && ok2 {
				return l - r, true
			}
		case *nir.AddInst:
			l, ok1 := cg.constShiftAmount(d.LHS)
			r, ok2 := cg.constShiftAmount(d.RHS)
			if ok1 && ok2 {
				return l + r, true
			}
		case *nir.MulInst:
			l, ok1 := cg.constShiftAmount(d.LHS)
			r, ok2 := cg.constShiftAmount(d.RHS)
			if ok1 && ok2 {
				return l * r, true
			}
		}
		return 0, false
	}
	return 0, false
}

// emitGuardedShift 把移位**直接发射成 IR 指令**；位数为负或 >= 位宽时 panic。
// 窄整数先按 64 位计算再截断（与旧运行时行为一致）。
func (cg *Codegen) emitGuardedShift(resultVR *nir.VirtualRegister, lhs, rhs nir.Value, typ, op string, line int) {
	ll := bitOpLLType(typ)
	width := llvmIntWidth(ll)
	lhsS, rhsS := cg.resolve(lhs), cg.resolve(rhs)
	result := cg.vrName(resultVR)

	// **常量移位量且已证明在界内** → 不发射任何守卫。
	//
	// 这是一条收益很大的短路：Nsoar 的移位语义要求在运行时检查「位数非负
	// 且小于位宽」，于是每个 `x << 7` 都会展开成 3 个基本块 + 2 条 panic
	// 路径。守卫一多，LLVM 就不肯把这个函数内联进调用点——实测 sha256 的
	// `rotr()`（一个三行的位运算）因此变成真实 callq，每轮压缩 6 次调用。
	//
	// 常量位数的合法性在编译期就能判定（非法应当在编译期报错），所以这里
	// 只对「合法常量」开捷径；非法常量保持原路径（运行时 panic），不改变
	// 任何可观测语义。
	//
	// `constShiftAmount` 会穿透 `trunc`/`zext`/`sext`/`bitcast` 链：
	// `rotr(e, u32(6))` 的位数在 NIR 里是 `zext(trunc(6))` 的形状，
	// 直接判 `*nir.ConstInt` 会漏掉（实测 sha256 有 88 处守卫因此残留）。
	if sv, ok := cg.constShiftAmount(rhs); ok && sv >= 0 && sv < int64(width) {
		shift := fmt.Sprintf("%d", sv)
		if ll == "i64" || ll == "i128" {
			cg.output.WriteString(fmt.Sprintf("  %s = %s %s %s, %s\n", result, op, ll, lhsS, shift))
		} else {
			// 窄整数在 NIR 中以 i64 承载：先移位再截断（与守卫路径一致）
			tmp := fmt.Sprintf("%%sh.v.%d", cg.shSeq())
			cg.output.WriteString(fmt.Sprintf("  %s = %s i64 %s, %s\n", tmp, op, lhsS, shift))
			cg.output.WriteString(fmt.Sprintf("  %s = trunc i64 %s to %s\n", result, tmp, ll))
		}
		cg.vrTypes[resultVR.ID] = ll
		return
	}

	n := cg.shSeq()
	neg := fmt.Sprintf("%%sh_neg.%d", n)
	big := fmt.Sprintf("%%sh_big.%d", n)
	okBB := fmt.Sprintf("%%sh_ok.%d", n)
	panicBB := fmt.Sprintf("%%sh_panic.%d", n)
	calcBB := fmt.Sprintf("%%sh_calc.%d", n)
	doneBB := fmt.Sprintf("%%sh_done.%d", n)

	negPanicBB := fmt.Sprintf("%%sh_np.%d", n)
	bigPanicBB := fmt.Sprintf("%%sh_bp.%d", n)

	// 负位数 → 「移位位数为负」；>= 位宽 → 「移位位数越界」（诊断与原运行时一致）
	cg.emitPosUpdate(cg.curFnFile, line, false)
	cg.output.WriteString(fmt.Sprintf("  %s = icmp slt i64 %s, 0\n", neg, rhsS))
	cg.output.WriteString(fmt.Sprintf("  br i1 %s, label %s, label %s\n", neg, negPanicBB, okBB))
	cg.output.WriteString(fmt.Sprintf("%s:\n", lblOf(okBB)))
	cg.output.WriteString(fmt.Sprintf("  %s = icmp sge i64 %s, %d\n", big, rhsS, width))
	cg.output.WriteString(fmt.Sprintf("  br i1 %s, label %s, label %s\n", big, bigPanicBB, calcBB))

	cg.output.WriteString(fmt.Sprintf("%s:\n", lblOf(negPanicBB)))
	cg.emitPanicCall("移位位数为负")
	cg.output.WriteString("  unreachable\n")

	cg.output.WriteString(fmt.Sprintf("%s:\n", lblOf(bigPanicBB)))
	cg.emitPanicCall("移位位数越界")
	cg.output.WriteString("  unreachable\n")
	_ = panicBB

	cg.output.WriteString(fmt.Sprintf("%s:\n", lblOf(calcBB)))
	// i64 与 i128 都按自身位宽直接移位；只有**窄于 64 位**的类型才
	// 「按 i64 算再 trunc」（NIR 里窄整数统一以 i64 存储）。
	// 此前只判 `ll == "i64"`，i128 落进 else 分支被 trunc i64→i128
	// → LLVM 报 invalid cast opcode（D377）。
	if ll == "i64" || ll == "i128" {
		// i128 的移位量在 NIR 里仍是 i64（位数本身很小）：LLVM 要求
		// 两个操作数同宽，必须先扩到 i128；否则 `shl i128 %x, i64 %n`
		// 直接是非法 IR（实测 i128/u128 变量移位编译失败）。
		amt := rhsS
		if ll == "i128" {
			amt = fmt.Sprintf("%%sh.amt.%d", n)
			cg.output.WriteString(fmt.Sprintf("  %s = sext i64 %s to i128\n", amt, rhsS))
		}
		cg.output.WriteString(fmt.Sprintf("  %s = %s %s %s, %s\n", result, op, ll, lhsS, amt))
	} else {
		tmp := fmt.Sprintf("%%sh.v.%d", n)
		cg.output.WriteString(fmt.Sprintf("  %s = %s i64 %s, %s\n", tmp, op, lhsS, rhsS))
		cg.output.WriteString(fmt.Sprintf("  %s = trunc i64 %s to %s\n", result, tmp, ll))
	}
	cg.output.WriteString(fmt.Sprintf("  br label %s\n", doneBB))
	cg.output.WriteString(fmt.Sprintf("%s:\n", lblOf(doneBB)))
	cg.vrTypes[resultVR.ID] = ll
}

// lblOf 把 %%name 形式的块名转成定义处使用的 name（LLVM 标签定义不带 %）。
// shSeq 返回一个只用于「守卫型指令」（div/mod/shift/panic）临时名的序号。
// 与 cg.tmpCount 分开，避免与 %tmp.N 命名空间冲突（LLVM 同一函数内名字唯一）。
func (cg *Codegen) shSeq() int {
	cg.shCount++
	return cg.shCount
}

func lblOf(v string) string {
	if len(v) > 0 && v[0] == '%' {
		return v[1:]
	}
	return v
}

// emitPanicCall 发射 nsoar_panic(消息) 调用（运行时内部 exit，故后续 unreachable）。
// emitCompact 发射 region 压实提示（MAL §3.6/§9.10，纯提示）。
// 运行时 S6-5a 为 no-op；不改变句柄/slot，也不影响 direct_load 语义。
func (cg *Codegen) emitCompact(inst *nir.CompactInst) {
	if !cg.isAlreadyDeclared("nsoar_region_compact") {
		cg.pendingDecls = append(cg.pendingDecls, "declare void @nsoar_region_compact(i64)")
		cg.markAsDeclared("nsoar_region_compact")
	}
	cg.output.WriteString(fmt.Sprintf("  call void @nsoar_region_compact(i64 %d)\n", inst.RegionID))
}

func (cg *Codegen) emitPanicCall(msg string) {
	if !cg.isAlreadyDeclared("nsoar_panic") {
		cg.pendingDecls = append(cg.pendingDecls, "declare void @nsoar_panic(i8*)")
		cg.markAsDeclared("nsoar_panic")
	}
	id := cg.addString(msg)
	tmp := fmt.Sprintf("%%panicmsg.%d", cg.shSeq())
	cg.output.WriteString(fmt.Sprintf("  %s = getelementptr [%d x i8], [%d x i8]* @.str.%d, i32 0, i32 0\n",
		tmp, len(msg)+1, len(msg)+1, id))
	cg.output.WriteString(fmt.Sprintf("  call void @nsoar_panic(i8* %s)\n", tmp))
}

func (cg *Codegen) emitAlloca(inst *nir.AllocaInst) {
	// 已在入口块统一输出（防止循环内 alloca 栈溢出），这里不再生成指令
}

func (cg *Codegen) emitLoad(inst *nir.LoadInst) {
	result := cg.vrName(inst.Result)
	llType := cg.llvmType(inst.Typ)
	if llType == "void" {
		llType = "i8*"
	}
	ptrVal := cg.resolve(inst.Ptr)
	// 使用 opaque pointer 语法 (LLVM 15+)
	if inst.Invariant {
		cg.output.WriteString(fmt.Sprintf("  %s = load %s, ptr %s, !invariant.load !%d\n",
			result, llType, ptrVal, cg.invariantLoadMD()))
	} else {
		cg.output.WriteString(fmt.Sprintf("  %s = load %s, ptr %s\n", result, llType, ptrVal))
	}
	cg.vrTypes[inst.Result.ID] = llType
}

func (cg *Codegen) emitStore(inst *nir.StoreInst) {
	valType := cg.resolveType(inst.Val)
	val := cg.resolve(inst.Val)
	if inst.Typ != "" && inst.Typ != valType {
		// 指针元素类型决定写入宽度（`ptr<byte>.store(i64)` 只写低 1 字节）。
		// LLVM 要求 store 的宽度与指针元素类型一致，因此先按目标宽度截断。
		val = cg.coerceToWidth(val, valType, inst.Typ)
		valType = inst.Typ
	}
	cg.output.WriteString(fmt.Sprintf("  store %s %s, %s* %s\n", valType, val, valType, cg.resolve(inst.Ptr)))
}

// isIntLLVMType 判断 LLVM 类型串是否为定宽整数。
func isIntLLVMType(t string) bool {
	switch t {
	case "i1", "i8", "i16", "i32", "i64", "i128":
		return true
	}
	return false
}

// llvmIntBits 返回定宽整数的位宽；非整数类型返回 0。
func llvmIntBits(t string) int {
	switch t {
	case "i1":
		return 1
	case "i8":
		return 8
	case "i16":
		return 16
	case "i32":
		return 32
	case "i64":
		return 64
	case "i128":
		return 128
	}
	return 0
}

// coerceToWidth 把整数值从 from 类型收窄/扩宽到 to 类型（指针写入用）。
// 只处理整数宽度；其它组合原样返回（调用方已保证类型匹配）。
func (cg *Codegen) coerceToWidth(val, from, to string) string {
	bits := func(t string) int {
		switch t {
		case "i1":
			return 1
		case "i8":
			return 8
		case "i16":
			return 16
		case "i32":
			return 32
		case "i64":
			return 64
		case "i128":
			return 128
		}
		return 0
	}
	fb, tb := bits(from), bits(to)
	if fb == 0 || tb == 0 || fb == tb {
		return val
	}
	out := fmt.Sprintf("%%cvt.%d", cg.tmpCount)
	cg.tmpCount++
	if tb < fb {
		cg.output.WriteString(fmt.Sprintf("  %s = trunc %s %s to %s\n", out, from, val, to))
	} else {
		cg.output.WriteString(fmt.Sprintf("  %s = zext %s %s to %s\n", out, from, val, to))
	}
	return out
}

func (cg *Codegen) emitBranch(inst *nir.BranchInst) {
	cg.output.WriteString(fmt.Sprintf("  br label %%bb.%d%s\n", inst.Target.ID, cg.loopMDFor(inst.Target)))
}

func (cg *Codegen) emitCondBranch(inst *nir.CondBranchInst) {
	suffix := ""
	if s := cg.loopMDFor(inst.ThenBlock); s != "" {
		suffix = s
	} else {
		suffix = cg.loopMDFor(inst.ElseBlock)
	}
	cg.output.WriteString(fmt.Sprintf("  br i1 %s, label %%bb.%d, label %%bb.%d%s\n",
		cg.resolve(inst.Cond), inst.ThenBlock.ID, inst.ElseBlock.ID, suffix))
}

// loopMDFor 若 target 是「需要禁用展开」的循环头**且本次分支是回边**，
// 返回分支上要附加的 `, !llvm.loop !N` 后缀；否则返回空串。
//
// 只对回边附加元数据：LLVM 只把循环元数据挂到 latch（回边）上，
// 挂在循环入口分支上是无效甚至告警的。
func (cg *Codegen) loopMDFor(target *nir.BasicBlock) string {
	if target == nil || cg.loopNoUnroll == nil || cg.curBlock == nil {
		return ""
	}
	if _, ok := cg.loopNoUnroll[target.ID]; !ok {
		return ""
	}
	cur, okCur := cg.blockPos[cg.curBlock.ID]
	tp, okT := cg.blockPos[target.ID]
	if !okCur || !okT || tp > cur {
		return "" // 前向边（循环入口），不是 latch
	}
	return fmt.Sprintf(", !llvm.loop !%d", cg.loopUnrollDisableMD())
}

// cg.pendingDecls 待声明的运行时函数（在模块开头输出）

// cg.declaredFns 已声明的函数集合（避免重复声明）

// resetDeclarationState 重置声明状态（每次编译时调用）
func (cg *Codegen) resetDeclarationState() {
	cg.pendingDecls = nil
	// 这三个 map 原本是包级变量（进程内唯一）；D240 移到实例上以支持
	// 并行编译多个模块。每次生成 IR 前重置为空。
	cg.declaredFns = make(map[string]bool)
	cg.alreadyEmited = make(map[string]bool)
	cg.linkNames = make(map[string]string)
}

func (cg *Codegen) emitCall(inst *nir.CallInst) {
	llRetType := cg.llvmType(inst.RetType)
	funcName := cg.mapFuncName(inst.Func)

	// 归一化实参：i1 传入 C 运行时（参数为 long long）时 zext 到 i64
	// （直接传 i1 只写低位，C 侧读整个寄存器 → 高位垃圾导致 bool 判断恒非零）
	runtimeFn := isRuntimeFunc(funcName)
	// Map 的键实参位：运行时统一按 i64（一个机器字）接收。
	// 字符串/指针键要做 ptrtoint，浮点要 bitcast，bool 要 zext。
	mapKeyArg := mapKeyArgIndex(funcName)
	// MAL 句柄编码：Map 与数组同为区域所有者，句柄是 i64。运行时内部实现
	// 仍按指针算术（mapFindString 等），因此 ABI 边界统一做一次
	// handleToPtr —— 与数组的 `_h` 入口同一处置。
	//
	// 只对**第一个实参**（Map 本体）做，且只在确实是 Map 运行时函数时。
	mapRecvArg := mapReceiverArgIndex(funcName)
	argTypes := make([]string, len(inst.Args))
	argStrs := make([]string, len(inst.Args))
	for i, arg := range inst.Args {
		argType := cg.resolveType(arg)
		argStr := cg.resolve(arg)
		if i == mapRecvArg {
			// Map 本体实参恒为 i64 句柄（MAL 形态 A）。不查 resolveType——
			// 它依赖 vrTypes 推导，而 MapNewInst 的结果在部分路径上还没
			// 被登记（实测报 "defined with type 'i64' but expected 'ptr'"）。
			argStr = cg.emitHandleToPtr(argStr, "mh")
			argType = "i8*"
		}
		if i == mapKeyArg {
			conv := cg.mapKeyOperand(arg)
			argType, argStr = "i64", conv
		} else if argType == "i1" && runtimeFn {
			ext := fmt.Sprintf("%%boolext.%d", cg.tmpCount)
			cg.tmpCount++
			cg.output.WriteString(fmt.Sprintf("  %s = zext i1 %s to i64\n", ext, argStr))
			argType, argStr = "i64", ext
		} else if runtimeFn && isNarrowIntLLVM(argType) {
			// 窄整数（i8/i16/i32）实参 → 运行时统一按 i64 形参接收。
			//
			// **必须显式扩展**：x86-64 SysV / Win64 ABI 对窄于 32 位的实参
			// 不保证寄存器高位。调用方只写低 16 位（实测 `movw %ax, %cx`），
			// 被调方读整个 64 位寄存器就是垃圾——LLVM 在 IR 层不检查这个。
			// 实测后果：`nsoar_scope_panic_if_err(i16 err)` 在没有错误时
			// 也会误报「未处理的任务错误」（debug 构建）。
			//
			// 用 sext（Nsoar 的窄整数默认是有符号；i8 也是 char/byte 混用，
			// 但运行时侧一律按 long long 读，符号扩展与 C 的整数提升一致）。
			ext := fmt.Sprintf("%%intext.%d", cg.tmpCount)
			cg.tmpCount++
			cg.output.WriteString(fmt.Sprintf("  %s = sext %s %s to i64\n", ext, argType, argStr))
			argType, argStr = "i64", ext
		}
		argTypes[i] = argType
		argStrs[i] = argStr
	}

	// 内联数组下标读写：nsoar_array_get/set 是热路径（每个 a[i] 一次调用），
	// 改为内联「边界检查 + 直接 load/store」，去掉调用开销并让 LLVM 能优化/向量化。
	if cg.tryInlineArrayOp(inst, funcName, argStrs) {
		return
	}

	// 内联循环回边的 safepoint 快路径（D284）。
	//
	// 问题（汇编实测）：每个循环回边有**两次跨单元函数调用** ——
	// `nsoar_safepoint` 和紧随其后的 `nsoar_suspend_take`。它们挡住 LLVM
	// 的内联与循环优化（帧槽无法提升到寄存器），使「任务里 push 2000 次」
	// 比 Rust 的等价 Vec 循环慢一个数量级。
	//
	// 快路径判定（两个条件都用**内联**的方式算，不调用任何函数）：
	//   a) 全局取消纪元 `nsoar_cancel_epoch` 与线程本地缓存相同
	//      ⟹ 自上次精确检查以来没有任何 cancel ⟹ 当前任务未被取消；
	//   b) 线程本地计数器未归零 ⟹ 还没到抢占让出的检查周期。
	// 两者都满足时两次调用都可以跳过。任一不满足就落进慢路径，
	// 由运行时做精确的取消/抢占判定并重置缓存。
	if funcName == "nsoar_safepoint" && len(inst.Args) == 0 {
		for _, d := range []string{
			"@nsoar_cancel_epoch = external global i64",
			"@nsoar_t_safepoint_epoch = external thread_local global i64",
			"@nsoar_t_safepoint_ctr = external thread_local global i64",
		} {
			name := strings.TrimPrefix(strings.SplitN(d, " ", 2)[0], "@")
			if !cg.isAlreadyDeclared(name) {
				cg.pendingDecls = append(cg.pendingDecls, d)
				cg.markAsDeclared(name)
			}
		}
		if !cg.isAlreadyDeclared("nsoar_safepoint_slow") {
			cg.pendingDecls = append(cg.pendingDecls, "declare void @nsoar_safepoint_slow()")
			cg.markAsDeclared("nsoar_safepoint_slow")
		}
		n := cg.tmpCount
		cg.tmpCount++
		cur := fmt.Sprintf("%%spe.%d", n)
		cached := fmt.Sprintf("%%spk.%d", n)
		epochDiff := fmt.Sprintf("%%spd.%d", n)
		ctr := fmt.Sprintf("%%spc.%d", n)
		nxt := fmt.Sprintf("%%spn.%d", n)
		ctrDone := fmt.Sprintf("%%spq.%d", n)
		need := fmt.Sprintf("%%spb.%d", n)
		cg.output.WriteString(fmt.Sprintf("  %s = load i64, i64* @nsoar_cancel_epoch\n", cur))
		cg.output.WriteString(fmt.Sprintf("  %s = load i64, i64* @nsoar_t_safepoint_epoch\n", cached))
		cg.output.WriteString(fmt.Sprintf("  %s = icmp ne i64 %s, %s\n", epochDiff, cur, cached))
		cg.output.WriteString(fmt.Sprintf("  %s = load i64, i64* @nsoar_t_safepoint_ctr\n", ctr))
		cg.output.WriteString(fmt.Sprintf("  %s = add i64 %s, -1\n", nxt, ctr))
		cg.output.WriteString(fmt.Sprintf("  store i64 %s, i64* @nsoar_t_safepoint_ctr\n", nxt))
		cg.output.WriteString(fmt.Sprintf("  %s = icmp slt i64 %s, 1\n", ctrDone, nxt))
		cg.output.WriteString(fmt.Sprintf("  %s = or i1 %s, %s\n", need, epochDiff, ctrDone))
		cg.output.WriteString(fmt.Sprintf("  br i1 %s, label %%spslow_%d, label %%spdone_%d\n", need, n, n))
		cg.output.WriteString(fmt.Sprintf("spslow_%d:\n", n))
		cg.output.WriteString("  call void @nsoar_safepoint_slow()\n")
		cg.output.WriteString(fmt.Sprintf("  br label %%spdone_%d\n", n))
		cg.output.WriteString(fmt.Sprintf("spdone_%d:\n", n))
		return
	}
	// 内联 suspend_take 快路径（D284）。
	//
	// state pass 在每个挂起点之后都插一次 `nsoar_suspend_take`。它读到的
	// 就是当前任务的 suspend_flag —— 直接读那个字段判断是否为零即可，
	// 不需要任何额外状态：
	//   · flag == 0 → 没有挂起请求，返回 0（绝大多数迭代走这条）；
	//   · flag != 0 → 调用运行时做完整处理（清零 + 取消判定）。
	if funcName == "nsoar_suspend_take" && len(inst.Args) == 0 && inst.Result != nil {
		for _, d := range []string{
			"@nsoar_t_cur_task = external thread_local global i8*",
			"@nsoar_task_suspend_off = external constant i64",
		} {
			name := strings.TrimPrefix(strings.SplitN(d, " ", 2)[0], "@")
			if !cg.isAlreadyDeclared(name) {
				cg.pendingDecls = append(cg.pendingDecls, d)
				cg.markAsDeclared(name)
			}
		}
		if !cg.isAlreadyDeclared("nsoar_suspend_take") {
			cg.pendingDecls = append(cg.pendingDecls, "declare i64 @nsoar_suspend_take()")
			cg.markAsDeclared("nsoar_suspend_take")
		}
		result := cg.vrName(inst.Result)
		n := cg.tmpCount
		cg.tmpCount++
		task := fmt.Sprintf("%%stt.%d", n)
		offv := fmt.Sprintf("%%sto.%d", n)
		fp := fmt.Sprintf("%%stp.%d", n)
		fv := fmt.Sprintf("%%stv.%d", n)
		nonzero := fmt.Sprintf("%%stn.%d", n)
		nullTask := fmt.Sprintf("%%stz.%d", n)
		slow := fmt.Sprintf("%%sts.%d", n)
		cg.output.WriteString(fmt.Sprintf("  %s = load i8*, i8** @nsoar_t_cur_task\n", task))
		cg.output.WriteString(fmt.Sprintf("  %s = icmp eq i8* %s, null\n", nullTask, task))
		// 先判空、再解引用：非任务上下文（main 线程）没有任务对象，
		// 无条件 load 会读 address 0 + suspend_off（未优化构建直接段错误）。
		cg.output.WriteString(fmt.Sprintf("  br i1 %s, label %%stslow_%d, label %%stchk_%d\n", nullTask, n, n))
		cg.output.WriteString(fmt.Sprintf("stchk_%d:\n", n))
		cg.output.WriteString(fmt.Sprintf("  %s = load i64, i64* @nsoar_task_suspend_off\n", offv))
		cg.output.WriteString(fmt.Sprintf("  %s = getelementptr i8, i8* %s, i64 %s\n", fp, task, offv))
		cg.output.WriteString(fmt.Sprintf("  %s = load i32, i8* %s\n", fv, fp))
		cg.output.WriteString(fmt.Sprintf("  %s = icmp ne i32 %s, 0\n", nonzero, fv))
		cg.output.WriteString(fmt.Sprintf("  br i1 %s, label %%stslow_%d, label %%stfast_%d\n", nonzero, n, n))
		cg.output.WriteString(fmt.Sprintf("stfast_%d:\n", n))
		cg.output.WriteString(fmt.Sprintf("  br label %%stdone_%d\n", n))
		cg.output.WriteString(fmt.Sprintf("stslow_%d:\n", n))
		cg.output.WriteString(fmt.Sprintf("  %s = call i64 @nsoar_suspend_take()\n", slow))
		cg.output.WriteString(fmt.Sprintf("  br label %%stdone_%d\n", n))
		cg.output.WriteString(fmt.Sprintf("stdone_%d:\n", n))
		cg.output.WriteString(fmt.Sprintf("  %s = phi i64 [ 0, %%stfast_%d ], [ %s, %%stslow_%d ]\n", result, n, slow, n))
		cg.vrTypes[inst.Result.ID] = "i64"
		return
	}

	args := ""
	for i := range argStrs {
		if i > 0 {
			args += ", "
		}
		args += fmt.Sprintf("%s %s", argTypes[i], argStrs[i])
	}

	// 内联 arena 分配快路径（MAL §3.7.2 分配侧）。
	//
	// `nsoar_struct_arena_nz(size)` 的慢路径在 `arenaAlloc` 里，体量远超
	// ThinLTO 的导入阈值，永远进不了调用点。但**最常见的那一种情况**——
	// 当前块还有空间——只需 6 条指令：
	//
	//   a = tArena（线程局部，region 上下文创建后永不清空 → 只需一次 guard）
	//   b = a->head ; null 检查
	//   used/cap 判定 → 两次 store（used、slot 水位）+ 一次 gep
	//
	// 判失败统一走冷路径 `nsoar_arena_alloc_cold`（仅做完整的 alloc，不含
	// 再次判定），因此热路径只有一条 guard 分支，且方向高度可预测。
	if cg.tryInlineArenaAlloc(inst, funcName, argStrs) {
		return
	}

	// 如果是运行时函数且未声明，则记录待声明。
	// **必须跳过本模块已定义的符号**（definedFns）：linkname 函数既产出
	// define（emitFunction）又可能被调用点登记为待声明，同一文件内
	// define + declare 会让 clang 报 "invalid redefinition"（D233）。
	if runtimeFn && !cg.definedFns[funcName] && !cg.isAlreadyDeclared(funcName) {
		declKey := funcName + ":" + llRetType
		if !cg.declaredFns[declKey] && !cg.isAlreadyDeclared(funcName) {
			// 构建参数类型列表（与实际调用一致，用归一化后的类型）
			paramTypes := ""
			for i, at := range argTypes {
				if i > 0 {
					paramTypes += ", "
				}
				paramTypes += at
			}
			cg.pendingDecls = append(cg.pendingDecls, fmt.Sprintf("declare %s @%s(%s)", llRetType, funcName, paramTypes))
			cg.declaredFns[declKey] = true
			cg.markAsDeclared(funcName)
		}
	}

	// 尾调用：发 `tail call` 让 LLVM 保证不增长栈帧（尾递归可任意深）。
	// LLVM 语法是 `tail call <retty> @f(...)` —— tail 在 call **之前**
	// （实测 `call tail i64` 报 "expected type"）。
	// LLVM 对不满足条件的 tail 会直接报错而非静默忽略，所以标记必须准确
	// （由 nir/opt/tailcall.go 保守判定：调用结果只被那条 return 使用）。
	callKw := "call"
	if inst.Tail {
		callKw = "tail call"
	}
	if inst.Result != nil && llRetType != "void" {
		result := cg.vrName(inst.Result)
		cg.output.WriteString(fmt.Sprintf("  %s = %s %s @%s(%s)\n", result, callKw, llRetType, funcName, args))
		cg.vrTypes[inst.Result.ID] = llRetType
	} else {
		cg.output.WriteString(fmt.Sprintf("  %s %s @%s(%s)\n", callKw, llRetType, funcName, args))
	}
}

// emitSlotCopy 按槽宽把 src 指向的数据按位拷贝到 dst（D378）。
// step 是 LLVM 立即数串（"8" / "16"）。8 字节一次 i64 搬运；
// 16 字节（128 位）拆成两次 i64 —— 保持无函数调用的零开销路径。
func (cg *Codegen) emitSlotCopy(dst, src, step, tmp string) {
	switch step {
	case "16":
		hi := fmt.Sprintf("%s.hi", tmp)
		lo := fmt.Sprintf("%s.lo", tmp)
		srcHi := fmt.Sprintf("%s.srchi", tmp)
		dstHi := fmt.Sprintf("%s.dsthi", tmp)
		cg.output.WriteString(fmt.Sprintf("  %s = getelementptr i8, i8* %s, i64 8\n", srcHi, src))
		cg.output.WriteString(fmt.Sprintf("  %s = getelementptr i8, i8* %s, i64 8\n", dstHi, dst))
		cg.output.WriteString(fmt.Sprintf("  %s = load i64, i8* %s\n", lo, src))
		cg.output.WriteString(fmt.Sprintf("  store i64 %s, i8* %s\n", lo, dst))
		cg.output.WriteString(fmt.Sprintf("  %s = load i64, i8* %s\n", hi, srcHi))
		cg.output.WriteString(fmt.Sprintf("  store i64 %s, i8* %s\n", hi, dstHi))
		return
	case "1", "2", "4", "8":
		// 密集元素布局：按元素真实宽度搬运（i8/i16/i32/i64）。
		t := bitcastIntOf(parseBytes(step))
		cg.output.WriteString(fmt.Sprintf("  %s = load %s, i8* %s\n", tmp, t, src))
		cg.output.WriteString(fmt.Sprintf("  store %s %s, i8* %s\n", t, tmp, dst))
		return
	default:
		// 内联值结构体（24/32/… 字节）：按 8 字节字槽展开拷贝。
		// 此前一律 call nsoar_mem_copy，trees 每节点一次真实调用；
		// 展开后 LLVM 能把字段构造与写入合并，实测热路径更接近 Rust Vec::push。
		// 超过 64 字节仍走运行时，避免 IR 膨胀。
		n, convErr := strconv.Atoi(step)
		if convErr == nil && n > 16 && n <= 64 && n%8 == 0 {
			for off := 0; off < n; off += 8 {
				s := fmt.Sprintf("%s.c%d", tmp, off)
				d := fmt.Sprintf("%s.d%d", tmp, off)
				v := fmt.Sprintf("%s.v%d", tmp, off)
				cg.output.WriteString(fmt.Sprintf("  %s = getelementptr i8, i8* %s, i64 %d\n", s, src, off))
				cg.output.WriteString(fmt.Sprintf("  %s = getelementptr i8, i8* %s, i64 %d\n", d, dst, off))
				cg.output.WriteString(fmt.Sprintf("  %s = load i64, i8* %s, align 8\n", v, s))
				cg.output.WriteString(fmt.Sprintf("  store i64 %s, i8* %s, align 8\n", v, d))
			}
			return
		}
		cg.ensureRuntimeDecl("void", "nsoar_mem_copy", "i8*, i8*, i64")
		cg.output.WriteString(fmt.Sprintf("  call void @nsoar_mem_copy(i8* %s, i8* %s, i64 %s)\n",
			dst, src, step))
	}
}

// parseBytes 把 "1"/"2"/"4"/"8"/"16" 转成字节数（其它值按 8 处理）。
func parseBytes(step string) int64 {
	switch step {
	case "1":
		return 1
	case "2":
		return 2
	case "4":
		return 4
	case "16":
		return 16
	}
	return 8
}

// tryInlineArrayOp 把数组读写内联展开（无 `_h` 旧名与 `_h` 句柄版都支持）。
//
// 旧名 `nsoar_array_get/set`：arr 已是数据段指针（i8*），直接算地址。
// 句柄名 `nsoar_array_get_h/set_h`：arr 是句柄 i64，需先 handle_to_ptr
// 解析成数据段指针，再走同一套边界检查与地址计算。
//
// 布局 [len:8][cap:8][data...]，data 指针指向 arr（len 在 arr-16）。
// 语义与运行时一致：arr 为空 / 下标越界 → 调用运行时函数 panic（崩溃路径复用原实现）。
// 成功路径：解析 + 边界检查后直接 getelementptr + load/store，
// 把「一次运行时调用」降为「一次句柄解析 + 几条算术指令」。
func (cg *Codegen) tryInlineArrayOp(inst *nir.CallInst, funcName string, argStrs []string) bool {
	// skipNull direct_load 缓存指针非空（入口已证明），边界检查可省略 null 判定。
	// NullProven：编译器已静态证明该数组不是 nil（句柄恒非零，见
	// nir/opt/nonnil.go），判空分支恒走 true 侧，直接省掉。
	skipNull := inst.NullProven
	// arrLenSlot 只读形参的长度缓存槽（非空时边界检查直接读它）
	arrLenSlot := ""
	// 句柄版归一化：先解析出数据段指针，之后与旧名走完全相同的逻辑。
	handleMode := false
	switch funcName {
	case "nsoar_array_get_h", "nsoar_array_set_h", "nsoar_array_len_h", "nsoar_array_cap_h":
		handleMode = true
		funcName = strings.TrimSuffix(funcName, "_h")
	}
	switch funcName {
	case "nsoar_array_get":
		if inst.Result == nil || len(argStrs) < 2 {
			return false
		}
		// 越界会 panic：先记录精确行号，panic 消息才能指到这一句。
		cg.curInstLine = cg.instLine(inst)
		arr, idx := argStrs[0], argStrs[1]
		// 元素步长由 lower 按真实槽宽传入（第 3 实参，D378）：
		// 128 位元素 16 字节，其余 8。硬编码 8 会让 []i128 读取偏移错位。
		step := "8"
		if len(argStrs) >= 3 {
			step = argStrs[2]
		}
		cg.ensureArrayRuntimeDecls()
		result := cg.vrName(inst.Result)
		// 句柄版：先把句柄解析成数据段指针（一次运行时调用），
		// 之后的边界检查与地址计算全在调用方内联完成。
		//
		// direct_load（MAL §3.7.4）：若该实参追溯得到「只读数组/Map 形参」，
		// 直接用函数入口缓存的指针（零解析）。区间静止由语义层
		// paramEffects 的 EffectReadOnly 保证：函数体内不写它、不转移、
		// 不逃逸，因此入口解析出的指针在整个函数体内恒有效。
		if handleMode {
			if slot, ok := cg.readOnlyParamPtrVR(arr, argVRID(inst, 0)); ok {
				arrLenSlot = cg.readOnlyParamLenVR(arr, argVRID(inst, 0))
				arr = cg.loadCachedArrPtr(slot)
				// direct_load 的指针来自只读形参入口缓存：null 检查已在
				// 入口那次解析里做过（若为空，首次访问即 panic），此处省略。
				skipNull = true
			} else {
				arr = cg.emitArrayDataPtrFor(inst.Args[0], arr, "agh")
			}
		}
		if inst.BoundsProven {
			// BCE 已证明 0 <= idx < len(arr)：跳过整个检查序列
			// （null 检查 + 读长度 + 无符号比较 + 两个分支）。
			// 只需算地址。注意：不发射 emitPosUpdate —— 无 panic 路径可指。
			off := fmt.Sprintf("%%agoffp.%d", cg.shSeq())
			cg.output.WriteString(fmt.Sprintf("  %s = mul i64 %s, %s\n", off, idx, step))
			cg.output.WriteString(fmt.Sprintf("  %s = getelementptr i8, i8* %s, i64 %s\n", result, arr, off))
			cg.vrTypes[inst.Result.ID] = "i8*"
			return true
		}
		// 越界会 panic：先记录精确行号，panic 消息才能指到这一句。
		cg.curInstLine = cg.instLine(inst)
		n := cg.emitArrayBoundsGuardOpt(arr, idx,
			fmt.Sprintf("  call i8* @nsoar_array_get(i8* %s, i64 %s, i64 %s)\n", arr, idx, step), skipNull, arrLenSlot)
		off := fmt.Sprintf("%%agoff.%d", n)
		cg.output.WriteString(fmt.Sprintf("  %s = mul i64 %s, %s\n", off, idx, step))
		cg.output.WriteString(fmt.Sprintf("  %s = getelementptr i8, i8* %s, i64 %s\n", result, arr, off))
		cg.vrTypes[inst.Result.ID] = "i8*"
		return true
	case "nsoar_array_set":
		if len(argStrs) < 3 {
			return false
		}
		arr, idx, vp := argStrs[0], argStrs[1], argStrs[2]
		// 元素步长由 lower 按真实槽宽传入（第 4 实参，D378）
		step := "8"
		if len(argStrs) >= 4 {
			step = argStrs[3]
		}
		cg.ensureArrayRuntimeDecls()
		// 句柄版：先把句柄解析成数据段指针，之后的检查与拷贝内联完成。
		if handleMode {
			if slot, ok := cg.readOnlyParamPtrVR(arr, argVRID(inst, 0)); ok {
				arrLenSlot = cg.readOnlyParamLenVR(arr, argVRID(inst, 0))
				arr = cg.loadCachedArrPtr(slot)
				skipNull = true
			} else {
				arr = cg.emitArrayDataPtrFor(inst.Args[0], arr, "ash")
			}
		}
		if inst.BoundsProven {
			// BCE 已证明下标在界内：直接算地址 + 按槽宽位拷贝。
			n := cg.shSeq()
			off := fmt.Sprintf("%%asoffp.%d", n)
			dst := fmt.Sprintf("%%asdstp.%d", n)
			v := fmt.Sprintf("%%asvp.%d", n)
			cg.output.WriteString(fmt.Sprintf("  %s = mul i64 %s, %s\n", off, idx, step))
			cg.output.WriteString(fmt.Sprintf("  %s = getelementptr i8, i8* %s, i64 %s\n", dst, arr, off))
			cg.emitSlotCopy(dst, vp, step, v)
			return true
		}
		cg.curInstLine = cg.instLine(inst)
		n := cg.emitArrayBoundsGuardOpt(arr, idx,
			fmt.Sprintf("  call void @nsoar_array_set(i8* %s, i64 %s, i8* %s, i64 %s)\n", arr, idx, vp, step), skipNull, arrLenSlot)
		off := fmt.Sprintf("%%asoff.%d", n)
		dst := fmt.Sprintf("%%asdst.%d", n)
		v := fmt.Sprintf("%%asv.%d", n)
		cg.output.WriteString(fmt.Sprintf("  %s = mul i64 %s, %s\n", off, idx, step))
		cg.output.WriteString(fmt.Sprintf("  %s = getelementptr i8, i8* %s, i64 %s\n", dst, arr, off))
		cg.emitSlotCopy(dst, vp, step, v)
		return true
	case "nsoar_array_len":
		// .len() 热路径（如 `for i < a.len()`）：内联读 [len] 头槽（arr-16），免函数调用。
		if inst.Result == nil || len(argStrs) < 1 {
			return false
		}
		arr := argStrs[0]
		if handleMode {
			if slot, ok := cg.readOnlyParamPtrVR(arr, argVRID(inst, 0)); ok {
				arrLenSlot = cg.readOnlyParamLenVR(arr, argVRID(inst, 0))
				arr = cg.loadCachedArrPtr(slot)
			} else {
				arr = cg.emitArrayDataPtrFor(inst.Args[0], arr, "alh")
			}
		}
		cg.emitHeaderLenInline(arr, -16, cg.vrName(inst.Result), skipNull, false)
		cg.vrTypes[inst.Result.ID] = "i64"
		return true
	case "nsoar_array_cap":
		// .cap()：内联读 [cap] 头槽（arr-8）。
		if inst.Result == nil || len(argStrs) < 1 {
			return false
		}
		arr := argStrs[0]
		if handleMode {
			if slot, ok := cg.readOnlyParamPtrVR(arr, argVRID(inst, 0)); ok {
				arrLenSlot = cg.readOnlyParamLenVR(arr, argVRID(inst, 0))
				arr = cg.loadCachedArrPtr(slot)
			} else {
				arr = cg.emitArrayDataPtrFor(inst.Args[0], arr, "ach")
			}
		}
		cg.emitHeaderLenInline(arr, -8, cg.vrName(inst.Result), skipNull, true)
		cg.vrTypes[inst.Result.ID] = "i64"
		return true
	case "nsoar_string_len":
		// .len() on string：内联读 [len] 头槽（s-8），与运行时一致。
		if inst.Result == nil || len(argStrs) < 1 {
			return false
		}
		cg.emitHeaderLenInline(argStrs[0], -8, cg.vrName(inst.Result), false, false)
		cg.vrTypes[inst.Result.ID] = "i64"
		return true
	}
	return false
}

// instLine 取指令的源码行号（模块级语句映射；0 = 未知）。
func (cg *Codegen) instLine(inst nir.Instruction) int {
	if cg.mod == nil || inst == nil {
		return 0
	}
	return cg.mod.GetLine(inst)
}

// emitPosUpdate 更新运行时的「当前源码位置」全局槽（D254）。
//
// 只在**可能 panic** 的指令前调用（数组越界、除零等），因此热循环里
// 通常每轮一次全局写——被 LLVM 提到循环外时零成本，提不出去也只是
// 一次 store，相比越界检查本身可忽略。
//
// force=true 时不管是否与上一行相同都发射（函数入口用）。
func (cg *Codegen) emitPosUpdate(file string, line int, force bool) {
	if line <= 0 {
		return
	}
	if !force && file == cg.curFile && line == cg.curPosLine {
		return
	}
	// 直接写运行时位置全局槽（D254/D259）：原先调用 nsoar_dbg_set_pos()，
	// 每次数组访问/赋值都是一次跨模块函数调用——热循环里每元素一次，
	// longlived 基准 64M 次调用即 ~2s。内联两条 store 后开销降到可忽略，
	// LTO 下就是两次全局写（或被 LLVM 合并/提升）。
	if !cg.isAlreadyDeclared("nsoar_dbg_cur_file") {
		cg.pendingDecls = append(cg.pendingDecls, "@nsoar_dbg_cur_file = external thread_local global i8*")
		cg.markAsDeclared("nsoar_dbg_cur_file")
	}
	if !cg.isAlreadyDeclared("nsoar_dbg_cur_line") {
		cg.pendingDecls = append(cg.pendingDecls, "@nsoar_dbg_cur_line = external thread_local global i64")
		cg.markAsDeclared("nsoar_dbg_cur_line")
	}
	id := cg.addString(file)
	tmp := fmt.Sprintf("%%posfile.%d", cg.shSeq())
	cg.output.WriteString(fmt.Sprintf("  %s = getelementptr [%d x i8], [%d x i8]* @.str.%d, i32 0, i32 0\n",
		tmp, len(file)+1, len(file)+1, id))
	cg.output.WriteString(fmt.Sprintf("  store i8* %s, i8** @nsoar_dbg_cur_file\n", tmp))
	cg.output.WriteString(fmt.Sprintf("  store i64 %d, i64* @nsoar_dbg_cur_line\n", line))
	cg.curFile = file
	cg.curPosLine = line
}

// ensureArrayRuntimeDecls 确保 oob/null 崩溃路径用到的运行时函数已声明。
func (cg *Codegen) ensureArrayRuntimeDecls() {
	if !cg.isAlreadyDeclared("nsoar_array_get") {
		cg.pendingDecls = append(cg.pendingDecls, "declare i8* @nsoar_array_get(i8*, i64, i64)")
		cg.markAsDeclared("nsoar_array_get")
	}
	if !cg.isAlreadyDeclared("nsoar_array_set") {
		cg.pendingDecls = append(cg.pendingDecls, "declare void @nsoar_array_set(i8*, i64, i8*, i64)")
		cg.markAsDeclared("nsoar_array_set")
	}
}

// ensureHandleToPtrDecl 确保 nsoar_handle_to_ptr 已声明（句柄内联路径用）。
func (cg *Codegen) ensureHandleToPtrDecl() {
	if !cg.isAlreadyDeclared("nsoar_handle_to_ptr") {
		cg.pendingDecls = append(cg.pendingDecls, "declare i8* @nsoar_handle_to_ptr(i64) memory(none)")
		cg.markAsDeclared("nsoar_handle_to_ptr")
	}
}

// argVRID 取调用实参的 VR ID（非 VR 返回 -1）。
func argVRID(inst *nir.CallInst, i int) int {
	if inst == nil || i < 0 || i >= len(inst.Args) {
		return -1
	}
	if vr, ok := inst.Args[i].(*nir.VirtualRegister); ok {
		return vr.ID
	}
	return -1
}

// readOnlyParamPtr 若实参表达式追溯得到「只读数组形参」，返回其
// direct_load 缓存槽（MAL §3.7.4）。
//
// 追溯范围刻意保守——只认**形参名本身**或**直接 val_ref 该形参的 VR**。
// 任何别名（`val b := a`）、字段、下标、调用结果都不缓存：那些位置的
// 句柄可能指向别处，或在区间内改变。区间静止的前提是「该句柄本身不变」，
// 只有形参直接满足。
func (cg *Codegen) readOnlyParamPtr(arg string) (string, bool) {
	return cg.readOnlyParamPtrVR(arg, -1)
}

// readOnlyParamPtrVR 同上，额外允许用 VR ID 沿 val_ref 链解析
// （argStr 是 `%tmp.N` 时无法反查 ID，调用方传 arg 的 VR ID）。
func (cg *Codegen) readOnlyParamPtrVR(arg string, vrID int) (string, bool) {
	if len(cg.paramArrPtr) == 0 {
		return "", false
	}
	raw := strings.TrimPrefix(strings.TrimSpace(arg), "%")
	if slot, ok := cg.paramArrPtr[raw]; ok {
		return slot, true
	}
	if vrID >= 0 {
		if name, ok := cg.valRefNameByID[vrID]; ok {
			if slot, ok2 := cg.paramArrPtr[name]; ok2 {
				return slot, true
			}
		}
	}
	return "", false
}

// readOnlyParamLenVR 只读数组形参的长度缓存槽（与 readOnlyParamPtrVR
// 同一追溯规则）。
func (cg *Codegen) readOnlyParamLenVR(arg string, vrID int) string {
	if len(cg.paramArrLen) == 0 {
		return ""
	}
	raw := strings.TrimPrefix(strings.TrimSpace(arg), "%")
	if slot, ok := cg.paramArrLen[raw]; ok {
		return slot
	}
	if vrID >= 0 {
		if name, ok := cg.valRefNameByID[vrID]; ok {
			if slot, ok2 := cg.paramArrLen[name]; ok2 {
				return slot
			}
		}
	}
	return ""
}

// invariantLoadMD 返回 `!invariant.load` 用的空元数据节点编号（按需创建一次）。//
// 语义：该 load 的地址在**函数生命周期内**内容不变。编译器据此可以把 load
// 提到循环外、跨调用复用。这是 MAL §3.7.4「区间静止」在 LLVM 层的表达。
func (cg *Codegen) invariantLoadMD() int {
	if cg.mdInvariantLoad == 0 {
		cg.mdInvariantLoad = cg.newMD("!{}")
	}
	return cg.mdInvariantLoad
}

// loopUnrollDisableMD 返回 `llvm.loop.unroll.disable` 的循环元数据 id。
//
// LLVM 要求循环元数据自引用：`!N = distinct !{!N, !prop}`。
func (cg *Codegen) loopUnrollDisableMD() int {
	if cg.mdLoopNoUnroll == 0 {
		prop := cg.newMD(`!{!"llvm.loop.unroll.disable"}`)
		id := cg.mdNextID
		cg.mdNextID++
		fmt.Fprintf(&cg.mdOut, "!%d = distinct !{!%d, !%d}\n", id, id, prop)
		cg.mdLoopNoUnroll = id
	}
	return cg.mdLoopNoUnroll
}

// computeNoUnrollLoops 找出「循环体含 64 位整数除法/取模」的循环头。
//
// 这类循环的依赖链长（商/余数参与下一步运算），LLVM 默认的展开反而更慢：
// int_loop 的 C 对照（同 clang）3.49s（2x 展开）vs 3.34s（不展开）。
// 对这些循环发 `llvm.loop.unroll.disable`，让后端保持单份循环体。
//
// 判定：回边目标 s（块顺序位置 <= 当前块）且 s 到当前块之间出现 i64 div/rem。
// 块按函数内顺序排列，区间即近似循环体；兄弟循环重叠时只会多禁展开
// （安全方向，不会算错语义）。
func (cg *Codegen) computeNoUnrollLoops(fn *nir.Function) map[int]int {
	out := map[int]int{}
	for i, b := range fn.Blocks {
		for _, s := range codegenBlockSuccs(b) {
			hi, ok := cg.blockPos[s.ID]
			if !ok || hi > i {
				continue // 前向边（循环入口），不是回边
			}
			hasWideDiv := false
			for j := hi; j <= i && j < len(fn.Blocks); j++ {
				for _, inst := range fn.Blocks[j].Instrs {
					switch x := inst.(type) {
					case *nir.DivInst:
						if x.Typ == "" || x.Typ == "i64" {
							hasWideDiv = true
						}
					case *nir.ModInst:
						if x.Typ == "" || x.Typ == "i64" {
							hasWideDiv = true
						}
					}
				}
			}
			if hasWideDiv {
				out[s.ID] = 1
			}
		}
	}
	return out
}

// codegenBlockSuccs 返回块的后继（分支目标）。
func codegenBlockSuccs(b *nir.BasicBlock) []*nir.BasicBlock {
	switch t := b.Terminator.(type) {
	case *nir.BranchInst:
		return []*nir.BasicBlock{t.Target}
	case *nir.CondBranchInst:
		return []*nir.BasicBlock{t.ThenBlock, t.ElseBlock}
	}
	return nil
}

// emitHandleToPtr 生成（或复用）一次句柄解析，返回 i8* 的 SSA 名。
//
// 块内 CSE：同一句柄 SSA 值在同一基本块内只解析一次。依据是
// `nsoar_handle_to_ptr` 为纯查表读（只读 arena 表与块头），且 MAL 的句柄
// 是**逻辑坐标**——块内发生的分配/扩容不改变句柄指向，因此两次解析结果
// 恒等。跨基本块不复用（控制流汇合处保守放弃）。
func (cg *Codegen) emitHandleToPtr(handle, hint string) string {
	return cg.emitHandleToPtrProven(handle, hint, false)
}

// emitHandleToPtrProven 同 emitHandleToPtr，但可在 MAL §3.3 证明成立时
// 选 release 后端形态（无检查）。CSE 键带上 proven 位：两者解析结果
// 地址相同，但既然 proven 的那条更短，命中它总是更好（用一个键即可，
// 因为同一基本块内很少先后出现两种形态）。
func (cg *Codegen) emitHandleToPtrProven(handle, hint string, proven bool) string {
	// CSE 只在**同一基本块内、同一 SSA 句柄值**上做。
	//
	// 曾尝试按「来源 alloca 槽名」做键（同一槽 load 两次视为同一句柄），
	// 把 `mut nodes []Node` 形参的重复解析合并掉。**这是不安全的**：
	// 数组扩容（无论是本帧还是递归子帧触发的）会把数据搬到新地址，而
	// 先前解析出的指针留在父帧的寄存器里，无法逐帧失效——实测 trees
	// 报「数组索引越界」。句柄本身确实不变（MAL 的逻辑坐标性质），
	// 但句柄→地址的映射会变，所以缓存键必须是「这一次解析」而非「这个槽」。
	if v, ok := cg.h2pCSE[handle]; ok {
		// 缓存里是带检查的形态，而本次请求已证明有效 → 不要复用旧结果，
		// 重新发一条无检查的（两者地址相同，后者更短）。
		if !proven {
			return v
		}
	}
	ptr := cg.emitHandleDeref(handle, hint, proven)
	cg.h2pCSE[handle] = ptr
	return ptr
}

// emitArrayDataPtr 把数组句柄解析成**数据段指针**。
//
// 数组句柄指向一个稳定的身份单元（cell），cell 里存数据段地址；
// 数组增长只改写 cell 内容，**句柄本身不变**（MAL §3.2）。
//
// 因此：
//   - `deref(cell)` 的地址在数组生命周期内恒定 → 可跨循环/递归复用；
//   - 但 cell **内容**会在 push/reserve/remove 时变 → 这些操作之后必须
//     让本函数的块内 CSE 失效（见 emitArrPush 末尾）。
func (cg *Codegen) emitArrayDataPtr(handle, hint string) string {
	return cg.emitArrayDataPtrFor(nil, handle, hint)
}

// paramCellForHandle 若该句柄来自「入口已缓存身份单元」的 mut 数组形参，
// 返回缓存槽名。用于 push 慢路径刷新单元。
func (cg *Codegen) paramCellForHandle(v nir.Value) (string, bool) {
	if v == nil || len(cg.paramArrCell) == 0 {
		return "", false
	}
	vr, ok := v.(*nir.VirtualRegister)
	if !ok {
		return "", false
	}
	name, ok := cg.valRefNameByID[vr.ID]
	if !ok {
		return "", false
	}
	slot, ok := cg.paramArrCell[name]
	return slot, ok
}

// emitArrayDataPtr 同上，但带上 NIR 句柄值以便识别「mut 数组形参」。
//
// 若句柄来自本函数的 mut 数组形参，且入口已缓存其**身份单元**，则走
// 「读单元缓存 → 读单元里的数据地址」两条 load，而不是重跑整条句柄解析
// 链（约 18 条指令 + 4 个分支）。单元地址恒定（MAL §3.2），数据地址会变
// 也无妨——每次都重新读。
func (cg *Codegen) emitArrayDataPtrFor(v nir.Value, handle, hint string) string {
	if v != nil && len(cg.paramArrCell) > 0 {
		if vr, ok := v.(*nir.VirtualRegister); ok {
			if name, ok2 := cg.valRefNameByID[vr.ID]; ok2 {
				if cellParam, ok3 := cg.paramArrCell[name]; ok3 {
					key := "cell:" + handle
					if cached, ok4 := cg.h2pCSE[key]; ok4 {
						return cached
					}
					cg.ensureArrayRuntimeDecls()
					if !cg.isAlreadyDeclared("nsoar_array_data_from_cell") {
						cg.pendingDecls = append(cg.pendingDecls,
							"declare i8* @nsoar_array_data_from_cell(i8*) memory(argmem: read)")
						cg.markAsDeclared("nsoar_array_data_from_cell")
					}
					out := fmt.Sprintf("%%%s.%d", hint, cg.shSeq())
					// cell 是**形参**（调用点解析一次、扩容不改它），直接读
					// 单元里的数据地址。物理层解引用留在运行时原语里
					// （§9.8：编译器不自行拆单元布局）。
					cg.output.WriteString(fmt.Sprintf("  %s = call i8* @nsoar_array_data_from_cell(i8* %%%s)\n", out, cellParam))
					cg.h2pCSE[key] = out
					return out
				}
			}
		}
	}
	if cached, ok := cg.h2pCSE[handle]; ok {
		return cached
	}
	if !cg.isAlreadyDeclared("nsoar_array_data_h") {
		cg.pendingDecls = append(cg.pendingDecls,
			"declare i8* @nsoar_array_data_h(i64) memory(read)")
		cg.markAsDeclared("nsoar_array_data_h")
	}
	p := fmt.Sprintf("%%%s.%d", hint, cg.shSeq())
	cg.output.WriteString(fmt.Sprintf("  %s = call i8* @nsoar_array_data_h(i64 %s)\n", p, handle))
	cg.h2pCSE[handle] = p
	return p
}

// invalidateArrayDataPtr 让某个数组句柄的数据指针缓存失效。
//
// push / reserve / remove 会改写身份单元里的数据地址（数组扩容换了地方），
// 之前缓存的指针随即过期。句柄本身没变，所以必须显式清理。
func (cg *Codegen) invalidateArrayDataPtr(handle string) {
	if handle == "" {
		return
	}
	delete(cg.h2pCSE, handle)
	// 身份单元缓存路径的键（见 emitArrayDataPtrFor）：单元里的数据地址
	// 变了，之前读出的数据指针同样过期。
	delete(cg.h2pCSE, "cell:"+handle)
}

// emitHandleToPtrInline 发射 MAL §3.7.3 的 `direct_load(h)` 原语。
//
// **编译器只发语义，不碰物理布局**（§9.8 铁律：「编译器从不拿物理地址——
// direct_load 仍以句柄为操作数，物理布局仍是运行时专属」）。
//
// 具体形态：发一次 `@nsoar_handle_to_ptr(h)` 调用。那个函数带
// `alwaysinline`，LLVM 在调用点把它展开成 §3.7.2 要求的
// 「一次数组索引 + 一次加法 + 一次 load」——块表、块头偏移、多块二分
// 全部留在运行时源码里，在这里看不到一个物理量。
func (cg *Codegen) emitHandleToPtrInline(handle, hint string) string {
	return cg.emitHandleDeref(handle, hint, false)
}

// emitHandleDeref 发射 deref 原语，按 MAL §3.3 的证明结论选后端形态。
//
//	proven == false → `nsoar_handle_to_ptr`：debug 后端，逐层检查，
//	                  非法句柄返回 nil（可观测、可诊断）。
//	proven == true  → `nsoar_handle_to_ptr_unchecked`：release 后端，
//	                  无检查直寻址。编译器已按 §5.1 证明 region 在使用点
//	                  存活，那几条判空不可能成立。
//
// **两者都是运行时原语**，物理布局只在 arena.nsr 里存在一份（§9.8）。
// 编译器这里做的唯一决定是「要不要检查」，不是「怎么算地址」。
func (cg *Codegen) emitHandleDeref(handle, hint string, proven bool) string {
	fn := "nsoar_handle_to_ptr"
	if proven {
		fn = "nsoar_handle_to_ptr_unchecked"
		if !cg.isAlreadyDeclared(fn) {
			cg.pendingDecls = append(cg.pendingDecls,
				fmt.Sprintf("declare i8* @%s(i64) memory(none)", fn))
			cg.markAsDeclared(fn)
		}
	} else {
		cg.ensureHandleToPtrDecl()
	}
	res := fmt.Sprintf("%%%s.%d", hint, cg.shSeq())
	cg.output.WriteString(fmt.Sprintf("  %s = call i8* @%s(i64 %s)\n", res, fn, handle))
	return res
}

// tryInlineArenaAlloc 把 arena 分配降级为运行时原语调用（MAL §9.8）。
//
// 早期版本在这里直接展开「取 TLS 上下文 → 读 head 块 → 比 used/cap →
// 推进 used 与 slot 水位」的全部步骤，并按运行时导出的 `nsoar_head_off()`
// 算块头偏移。那违反了 §3.7「编译器从不接触物理布局」，已撤回：
//
// 现在只发一条 `@nsoar_arena_alloc(size)` 调用。它是运行时的 `direct_alloc`
// 原语，带 `alwaysinline`，LLVM 在调用点展开成与原先完全相同的那几条指令
// ——热路径指令数不变，物理布局只在 arena.nsr 里存在一份。
func (cg *Codegen) tryInlineArenaAlloc(inst *nir.CallInst, funcName string, argStrs []string) bool {
	_, _, _ = inst, funcName, argStrs
	return false
}

// emitArrPushGrowInline 把「容量不足的 push」降级为运行时原语调用（MAL §9.8）。
//
// 早期版本在这里内联展开整套块尾判定与原地扩容：读当前块的 used / cap、
// 用 `nsoar_block_data_off()` 算块内数据偏移、比较 `arr + len*elemSize`
// 是否正好等于块尾。这些都是**物理布局知识**，§3.7 明文要求它们只在运行时
// 存在一份，编译期只发语义。
//
// 现在统一走 `@nsoar_array_push_h`（运行时原语，带 alwaysinline）。判「能否
// 原地扩容」的逻辑留在 arena.nsr 的 `arrayPushArena` 里，那里有完整的
// 块尾 / spare / 换块处理 —— 编译器不需要、也不应该知道这些。
func (cg *Codegen) emitArrPushGrowInline(n int, arrH, arr string, elemSize int64,
	lenp, ptrVar string, ptrElem bool, valType string, result string) bool {
	_, _, _, _, _, _, _, _, _, _ = n, arrH, arr, elemSize, lenp, ptrVar, ptrElem, valType, result, cg
	return false
}

// loadCachedArrPtr 取 direct_load 缓存的指针值。
//
// 缓存可能是两种形态：
//   - 纯 SSA 值（`%<p>.dlv`，只读形参的入口解析）：直接返回，无指令；
//   - alloca 槽（`%s.<p>.dlp`，兼容旧路径）：发射 load。
func (cg *Codegen) loadCachedArrPtr(slot string) string {
	if !strings.HasPrefix(slot, "%s.") {
		return slot // 已是 SSA 值名
	}
	v := fmt.Sprintf("%%dlp.%d", cg.shSeq())
	cg.output.WriteString(fmt.Sprintf("  %s = load i8*, i8** %s\n", v, slot))
	return v
}

// emitArrayBoundsGuard 生成内联边界检查：
//
//	arr==null || idx 越界（含负数）→ oobBlock（调用运行时 panic）
//	否则落入 okBlock，调用者可继续在该块内生成 getelementptr/load。
//
// 上界检查用**单个无符号比较** `idx < len`：负数下标按无符号解释必然巨大，
// 一并被拒（无需单独的 `idx>=0` 分支/and），每条下标访问少 2 条指令，且更
// 利于 LLVM 做循环向量化。
//
// 返回本次使用的唯一编号 n（供就地命名 SSA/标签）。
func (cg *Codegen) emitArrayBoundsGuard(arr, idx, oobLine string) int {
	return cg.emitArrayBoundsGuardOpt(arr, idx, oobLine, false, "")
}

// emitArrayBoundsGuardOpt 同 emitArrayBoundsGuard，skipNullCheck 为真时
// 省略 null 检查（调用方已证明 arr 非空）。
//
// 何时可以跳过：direct_load 的指针来自**只读形参的入口缓存**——入口处
// 已经用 nsoar_handle_to_ptr 解析过一次，而区间静止保证函数体内该指针
// 恒不变。若入口解析结果是 null，第一次访问就会在运行时 panic，语义与
// 逐次检查完全一致（都是「空数组下标 → panic」）。
//
// cachedLen 非空时用它作为上界（只读形参的入口缓存），省掉每次访问的
// `gep arr-16` + `load len` 两条指令。
func (cg *Codegen) emitArrayBoundsGuardOpt(arr, idx, oobLine string, skipNullCheck bool, cachedLen string) int {
	n := cg.tmpCount
	cg.tmpCount++
	inb := fmt.Sprintf("%%aginb.%d", n)
	if !skipNullCheck {
		nn := fmt.Sprintf("%%agnn.%d", n)
		cg.output.WriteString(fmt.Sprintf("  %s = icmp ne i8* %s, null\n", nn, arr))
		cg.output.WriteString(fmt.Sprintf("  br i1 %s, label %%agcalc_%d, label %%agoob_%d\n", nn, n, n))
	} else {
		cg.output.WriteString(fmt.Sprintf("  br label %%agcalc_%d\n", n))
	}
	// oob / null：交给运行时（panic）
	cg.output.WriteString(fmt.Sprintf("agoob_%d:\n", n))
	// **源码位置只在 panic 路径写**（D254 的精确报错需要它）：
	// 快路径上一次全局写都不要有。此前把 emitPosUpdate 放在分支之前，
	// 导致每次 a[i] 都写两个 thread_local 全局（trees 1.42 亿次访问 →
	// 2.84 亿次写，实测把该基准拖慢 50 倍）。
	cg.emitPosUpdate(cg.curFnFile, cg.curInstLine, false)
	cg.output.WriteString(oobLine)
	cg.output.WriteString("  unreachable\n")
	// 计算长度（此时保证 arr 非空），再做无符号上界检查（负数按巨大无符号被拒）
	cg.output.WriteString(fmt.Sprintf("agcalc_%d:\n", n))
	lv := fmt.Sprintf("%%aglv.%d", n)
	if cachedLen != "" {
		// 只读形参的长度缓存：len 在函数体内不变（区间静止）。
		// SSA 形态直接引用；alloca 槽形态需要 load。
		if strings.HasPrefix(cachedLen, "%s.") {
			cg.output.WriteString(fmt.Sprintf("  %s = load i64, i64* %s\n", lv, cachedLen))
		} else {
			lv = cachedLen
		}
	} else {
		lp := fmt.Sprintf("%%aglp.%d", n)
		cg.output.WriteString(fmt.Sprintf("  %s = getelementptr i8, i8* %s, i64 -16\n", lp, arr))
		cg.output.WriteString(fmt.Sprintf("  %s = load i64, i8* %s\n", lv, lp))
	}
	cg.output.WriteString(fmt.Sprintf("  %s = icmp ult i64 %s, %s\n", inb, idx, lv))
	cg.output.WriteString(fmt.Sprintf("  br i1 %s, label %%agok_%d, label %%agoob_%d\n", inb, n, n))
	cg.output.WriteString(fmt.Sprintf("agok_%d:\n", n))
	return n
}

// emitHeaderLenInline 内联「从容器本体头部读长度/容量」：arr==null → 0，
// 否则 load *(i64*)(arr + fieldOffset)。用分支而非 select 避免空指针时
// 仍执行 arr+off 的解引用。结果写入 result 并登记为 i64。
// skipNull 为真时省略判空分支与 phi（编译器已证明该容器非 nil）。
func (cg *Codegen) emitHeaderLenInline(arr string, fieldOffset int, result string, skipNull bool, maskCap bool) {
	n := cg.tmpCount
	cg.tmpCount++
	lp := fmt.Sprintf("%%ahlp.%d", n)
	lv := fmt.Sprintf("%%ahlv.%d", n)
	// 数组 cap 槽的高位可能带「数据段逃逸到静态 region」标记（运行时
	// STATIC_DATA_FLAG），用户可见的 .cap() 必须 mask。字符串的 -8 槽是
	// 长度，无此标记（调用方传 maskCap=false）。
	if skipNull {
		cg.output.WriteString(fmt.Sprintf("  %s = getelementptr i8, i8* %s, i64 %d\n", lp, arr, fieldOffset))
		if maskCap {
			cg.output.WriteString(fmt.Sprintf("  %s = load i64, i8* %s\n", lv, lp))
			cg.output.WriteString(fmt.Sprintf("  %s = and i64 %s, 4611686018427387903\n", result, lv))
		} else {
			cg.output.WriteString(fmt.Sprintf("  %s = load i64, i8* %s\n", result, lp))
		}
		return
	}
	isn := fmt.Sprintf("%%ahisn.%d", n)
	cg.output.WriteString(fmt.Sprintf("  %s = icmp eq i8* %s, null\n", isn, arr))
	cg.output.WriteString(fmt.Sprintf("  br i1 %s, label %%ahlnull_%d, label %%ahlload_%d\n", isn, n, n))
	cg.output.WriteString(fmt.Sprintf("ahlnull_%d:\n", n))
	cg.output.WriteString(fmt.Sprintf("  br label %%ahljoin_%d\n", n))
	cg.output.WriteString(fmt.Sprintf("ahlload_%d:\n", n))
	cg.output.WriteString(fmt.Sprintf("  %s = getelementptr i8, i8* %s, i64 %d\n", lp, arr, fieldOffset))
	cg.output.WriteString(fmt.Sprintf("  %s = load i64, i8* %s\n", lv, lp))
	cg.output.WriteString(fmt.Sprintf("  br label %%ahljoin_%d\n", n))
	cg.output.WriteString(fmt.Sprintf("ahljoin_%d:\n", n))
	if maskCap {
		// phi 到临时值，再 mask 到目标寄存器。
		phiv := fmt.Sprintf("%%ahlph.%d", n)
		cg.output.WriteString(fmt.Sprintf("  %s = phi i64 [ 0, %%ahlnull_%d ], [ %s, %%ahlload_%d ]\n", phiv, n, lv, n))
		cg.output.WriteString(fmt.Sprintf("  %s = and i64 %s, 4611686018427387903\n", result, phiv))
		return
	}
	cg.output.WriteString(fmt.Sprintf("  %s = phi i64 [ 0, %%ahlnull_%d ], [ %s, %%ahlload_%d ]\n", result, n, lv, n))
}

// emitCallIndirect 发射间接函数调用（通过函数指针调用）
func (cg *Codegen) emitCallIndirect(inst *nir.CallIndirectInst) {
	fnPtr := cg.resolve(inst.FnPtr)
	llRetType := cg.llvmType(inst.RetType)

	// 构建参数类型和值
	argTypes := ""
	argVals := ""
	for i, arg := range inst.Args {
		if i > 0 {
			argTypes += ", "
			argVals += ", "
		}
		argType := cg.resolveType(arg)
		argTypes += argType
		argVals += fmt.Sprintf("%s %s", argType, cg.resolve(arg))
	}

	// 构建函数类型签名: retType (argTypes)
	fnSig := fmt.Sprintf("%s (%s)", llRetType, argTypes)

	if inst.Result != nil && llRetType != "void" {
		result := cg.vrName(inst.Result)
		cg.output.WriteString(fmt.Sprintf("  %s = call %s %s(%s)\n", result, fnSig, fnPtr, argVals))
		cg.vrTypes[inst.Result.ID] = llRetType
	} else {
		cg.output.WriteString(fmt.Sprintf("  call %s %s(%s)\n", fnSig, fnPtr, argVals))
	}
}

// emitPtrToInt 发射指针转整数
func (cg *Codegen) emitPtrToInt(inst *nir.PtrToIntInst) {
	result := cg.vrName(inst.Result)
	ptr := cg.resolve(inst.Ptr)
	llType := cg.llvmType(inst.Typ)
	srcType := cg.resolveType(inst.Ptr)
	switch {
	case srcType == "i64" && llType == "i64":
		// 已经是句柄（P2b 区域所有者），ptrtoint i64→i64 非法。
		cg.output.WriteString(fmt.Sprintf("  %s = add i64 %s, 0\n", result, ptr))
	case srcType == "i64":
		// 句柄按整数处理：目标不是指针整数时保持位模式。
		cg.output.WriteString(fmt.Sprintf("  %s = add i64 %s, 0\n", result, ptr))
	default:
		cg.output.WriteString(fmt.Sprintf("  %s = ptrtoint %s %s to %s\n", result, srcType, ptr, llType))
	}
	cg.vrTypes[inst.Result.ID] = llType
}

// emitStackAlloc 栈本体分配已在入口块统一输出（防止循环内栈增长与槽位残留），此处不生成指令
func (cg *Codegen) emitStackAlloc(inst *nir.StackAllocInst) {
}

// emitScopeBegin 作用域进入：region.mark（MAL §3.4）。
//
// S3 阶段 2：mark 返回的 marker 存入作用域的具名局部变量（状态机里是帧槽），
// 退出点按该 marker 回退——不再依赖「弹几层」的计数语义。
func (cg *Codegen) emitScopeBegin(inst *nir.ScopeBeginInst) {
	// SADA：纯标量/堆作用域不发射 mark（热循环零 region 开销）
	if inst.RegionID <= 0 {
		return
	}
	// MAL §3：作用域对应一个 region（编译期编号 RegionID）。运行时仍是单
	// arena（tArena + mark 栈），region_id 暂不参与物理决策。
	regionID := inst.RegionID
	if regionID <= 0 {
		regionID = 0
	}
	if !cg.isAlreadyDeclared("nsoar_region_mark") {
		cg.pendingDecls = append(cg.pendingDecls, "declare i64 @nsoar_region_mark(i64)")
		cg.markAsDeclared("nsoar_region_mark")
	}
	tmp := fmt.Sprintf("%%rm.%d", cg.tmpCount)
	cg.tmpCount++
	cg.output.WriteString(fmt.Sprintf("  %s = call i64 @nsoar_region_mark(i64 %d)\n", tmp, regionID))
	// S3 阶段 2：marker 存进具名变量（状态机 → 帧槽，跨挂起点有效）。
	if inst.MarkSlot != "" {
		if typ, ok := cg.vars[inst.MarkSlot]; ok && typ != "" {
			cg.output.WriteString(fmt.Sprintf("  store i64 %s, ptr %%%s\n", tmp, inst.MarkSlot))
		} else {
			panic("codegen: region.mark 的 marker 槽未声明（" + inst.MarkSlot + "）")
		}
	}
}

func (cg *Codegen) emitTupleSet(inst *nir.TupleSetInst) {
	base := cg.resolve(inst.Buffer)
	ptr := fmt.Sprintf("%%ts.%d", cg.tmpCount)
	cg.tmpCount++
	cg.output.WriteString(fmt.Sprintf("  %s = getelementptr i8, i8* %s, i64 %d\n",
		ptr, base, inst.Offset))
	lt := cg.llvmType(inst.Typ)
	cg.output.WriteString(fmt.Sprintf("  store %s %s, ptr %s\n", lt, cg.resolve(inst.Val), ptr))
}

func (cg *Codegen) emitTupleGet(inst *nir.TupleGetInst) {
	base := cg.resolve(inst.Buffer)
	ptr := fmt.Sprintf("%%tg.%d", cg.tmpCount)
	cg.tmpCount++
	cg.output.WriteString(fmt.Sprintf("  %s = getelementptr i8, i8* %s, i64 %d\n",
		ptr, base, inst.Offset))
	lt := cg.llvmType(inst.Typ)
	result := cg.vrName(inst.Result)
	cg.output.WriteString(fmt.Sprintf("  %s = load %s, ptr %s\n", result, lt, ptr))
	cg.vrTypes[inst.Result.ID] = lt
}

func (cg *Codegen) emitBitcast(inst *nir.BitcastInst) {
	result := cg.vrName(inst.Result)
	// From 为空时按操作数的**实际** LLVM 类型推断（D378）：
	// AllocaInst 的结果在普通路径是 `i64*`、状态机路径是 `i8*`，
	// 硬编码 From 会让 bitcast 的源类型与实际值不符。
	from := cg.llvmType(inst.From)
	if inst.From == "" {
		from = cg.resolveType(inst.Val)
	}
	to := cg.llvmType(inst.To)
	cg.output.WriteString(fmt.Sprintf("  %s = bitcast %s %s to %s\n",
		result, from, cg.resolve(inst.Val), to))
	cg.vrTypes[inst.Result.ID] = to
}

func (cg *Codegen) emitTrunc(inst *nir.TruncInst) {
	result := cg.vrName(inst.Result)
	to := cg.llvmType(inst.To)
	from := cg.resolveType(inst.Val)
	cg.output.WriteString(fmt.Sprintf("  %s = trunc %s %s to %s\n",
		result, from, cg.resolve(inst.Val), to))
	cg.vrTypes[inst.Result.ID] = to
}

func (cg *Codegen) emitSExt(inst *nir.SExtInst) {
	result := cg.vrName(inst.Result)
	to := cg.llvmType(inst.To)
	from := cg.resolveType(inst.Val)
	cg.output.WriteString(fmt.Sprintf("  %s = sext %s %s to %s\n",
		result, from, cg.resolve(inst.Val), to))
	cg.vrTypes[inst.Result.ID] = to
}

func (cg *Codegen) emitZExt(inst *nir.ZExtInst) {
	result := cg.vrName(inst.Result)
	to := cg.llvmType(inst.To)
	from := cg.resolveType(inst.Val)
	cg.output.WriteString(fmt.Sprintf("  %s = zext %s %s to %s\n",
		result, from, cg.resolve(inst.Val), to))
	cg.vrTypes[inst.Result.ID] = to
}

func (cg *Codegen) emitFPExt(inst *nir.FPExtInst) {
	result := cg.vrName(inst.Result)
	to := cg.llvmType(inst.To)
	cg.output.WriteString(fmt.Sprintf("  %s = fpext float %s to %s\n", result, cg.resolve(inst.Val), to))
	cg.vrTypes[inst.Result.ID] = to
}

func (cg *Codegen) emitFPTrunc(inst *nir.FPTruncInst) {
	result := cg.vrName(inst.Result)
	to := cg.llvmType(inst.To)
	from := cg.resolveType(inst.Val)
	cg.output.WriteString(fmt.Sprintf("  %s = fptrunc %s %s to %s\n", result, from, cg.resolve(inst.Val), to))
	cg.vrTypes[inst.Result.ID] = to
}

func (cg *Codegen) emitSitToFp(inst *nir.SitToFpInst) {
	result := cg.vrName(inst.Result)
	from := inst.From
	if from == "" {
		from = "i64"
	} else {
		from = cg.llvmType(from)
	}
	to := inst.To
	if to == "" {
		to = "double"
	} else {
		to = cg.llvmType(to)
	}
	// 无符号源必须走 uitofp：sitofp 会把 u64 高半区当负数
	// （u64 最大值 → -1.0）。NIR 里 u8..u128 的类型串保留符号性。
	op := "sitofp"
	if _, unsigned, ok := intTypeInfo(inst.From); ok && unsigned {
		op = "uitofp"
	}
	cg.output.WriteString(fmt.Sprintf("  %s = %s %s %s to %s\n", result, op, from, cg.resolve(inst.Val), to))
	cg.vrTypes[inst.Result.ID] = to
}

func (cg *Codegen) emitFPToSi(inst *nir.FPToSiInst) {
	result := cg.vrName(inst.Result)
	from := inst.From
	if from == "" {
		from = "double"
	} else {
		from = cg.llvmType(from)
	}
	to := inst.To
	if to == "" {
		to = "i64"
	} else {
		to = cg.llvmType(to)
	}
	// 浮点 → 整数：LLVM 的 fptosi 在值超出目标整数范围时返回 **poison**
	// （未定义值），后续任何使用都会得到垃圾——实测 `i64(1e19)` 之后
	// 程序直接崩溃（exit 3）或死循环。规范只规定「向零截断」，没有授权
	// 越界产生垃圾，所以这里显式检查并 panic。
	//
	// 检查方式：把目标整数范围的两端转回浮点再比较。
	//   lo = 目标最小值（作为浮点）  hi = 目标最大值（作为浮点）
	//   x < lo 或 x > hi  → 越界 panic
	// NaN 与任何数比较都为 false，因此 NaN 也会落到 panic 分支
	// （用 `fcmp ord` 单独判 NaN，避免 `x < lo || x > hi` 对 NaN 全 false 的漏洞）。
	if bits, unsigned, ok := intTypeInfo(inst.To); ok && from != "" {
		cg.emitGuardedFPToInt(result, cg.resolve(inst.Val), from, to, bits, unsigned, cg.instLine(inst))
		cg.vrTypes[inst.Result.ID] = to
		return
	}
	cg.output.WriteString(fmt.Sprintf("  %s = fptosi %s %s to %s\n", result, from, cg.resolve(inst.Val), to))
	cg.vrTypes[inst.Result.ID] = to
}

// emitGuardedFPToInt 带越界检查的浮点→整数转换。
//
// 先把浮点值与「目标类型的可表示区间」比较，越界（含 NaN）就 panic，
// 否则才发 fptosi。区间端点用 double 常量表示——对于 64 位目标，
// i64 的 2^63 与 u64 的 2^64 在 double 下都精确可表示（2 的幂），
// 所以边界判定不会因舍入出错。
func (cg *Codegen) emitGuardedFPToInt(result, x, from, to string, bits int, unsigned bool, line int) {
	n := cg.shSeq()
	lo := fmt.Sprintf("%%fp2i_lo.%d", n)
	hi := fmt.Sprintf("%%fp2i_hi.%d", n)
	ltLo := fmt.Sprintf("%%fp2i_ltlo.%d", n)
	gtHi := fmt.Sprintf("%%fp2i_gthi.%d", n)
	isNan := fmt.Sprintf("%%fp2i_nan.%d", n)
	bad1 := fmt.Sprintf("%%fp2i_bad1.%d", n)
	bad2 := fmt.Sprintf("%%fp2i_bad2.%d", n)
	okBB := fmt.Sprintf("%%fp2i_ok.%d", n)
	panicBB := fmt.Sprintf("%%fp2i_panic.%d", n)

	// 区间端点（用 double 表示，再按 from 精度截取）
	var loVal, hiVal float64
	if unsigned {
		loVal = 0
		hiVal = math.Ldexp(1, bits) // 2^bits（上界开区间，见下）
	} else {
		loVal = -math.Ldexp(1, bits-1) // -2^(bits-1)
		hiVal = math.Ldexp(1, bits-1)  // 2^(bits-1)（上界开区间）
	}
	// fptosi 的合法区间是 [lo, hi)：上界 2^(bits-1) 本身已越界。
	// 用 `x >= hi` 判定越界更准确（x == hi 时 fptosi 是 poison）。
	cg.emitPosUpdate(cg.curFnFile, line, false)
	cg.output.WriteString(fmt.Sprintf("  %s = fcmp olt %s %s, %s\n", ltLo, from, x, llvmFPLit(loVal)))
	cg.output.WriteString(fmt.Sprintf("  %s = fcmp oge %s %s, %s\n", gtHi, from, x, llvmFPLit(hiVal)))
	cg.output.WriteString(fmt.Sprintf("  %s = fcmp uno %s %s, %s\n", isNan, from, x, x))
	cg.output.WriteString(fmt.Sprintf("  %s = or i1 %s, %s\n", bad1, ltLo, gtHi))
	cg.output.WriteString(fmt.Sprintf("  %s = or i1 %s, %s\n", bad2, bad1, isNan))
	cg.output.WriteString(fmt.Sprintf("  br i1 %s, label %s, label %s\n", bad2, panicBB, okBB))

	cg.output.WriteString(fmt.Sprintf("%s:\n", lblOf(panicBB)))
	cg.emitPanicCall("浮点转整数超出可表示范围")
	cg.output.WriteString("  unreachable\n")

	cg.output.WriteString(fmt.Sprintf("%s:\n", lblOf(okBB)))
	// 无符号目标必须 fptoui：fptosi 对 [2^63, 2^64) 的 u64 值会得到负数
	// （u64(1e19) 实测为 0）。区间检查已保证 [0, 2^bits)。
	toOp := "fptosi"
	if unsigned {
		toOp = "fptoui"
	}
	cg.output.WriteString(fmt.Sprintf("  %s = %s %s %s to %s\n", result, toOp, from, x, to))
	_ = lo
	_ = hi
}

// emitIntToPtr 发射整数转指针
func (cg *Codegen) emitIntToPtr(inst *nir.IntToPtrInst) {
	result := cg.vrName(inst.Result)
	val := cg.resolve(inst.IntVal)
	// Nsoar 的所有指针在 IR 里统一是 i8*。opaque pointer 下 ptr 与 i8* 等价，
	// 但类型串必须一致——否则后续 return/传参处会多插一条 bitcast，
	// 而 `bitcast ptr x to i8*` 在 opaque pointer 模式下非法。
	// inst.Typ 可能带的是 Nsoar 源码类型名（如 string / ptr_int8 / 容器名），
	// 一律经 mapTypeToLLVM 归一，否则会发出 `inttoptr ... to string` 这种
	// 非法 LLVM 类型。
	target := cg.llvmType(inst.Typ)
	if target == "" {
		target = "i8*"
	}
	srcType := cg.resolveType(inst.IntVal)
	switch {
	case target == "i64" && srcType == "i64":
		// 已经是句柄/整数（P2b：区域所有者结构体也映射 i64），
		// `inttoptr i64 to i64` 非法；用零加法保留一条具名 SSA 值。
		cg.output.WriteString(fmt.Sprintf("  %s = add i64 %s, 0\n", result, val))
	case target == "i8*" && srcType == "i8*":
		cg.output.WriteString(fmt.Sprintf("  %s = bitcast i8* %s to i8*\n", result, val))
	default:
		cg.output.WriteString(fmt.Sprintf("  %s = inttoptr %s %s to %s\n", result, srcType, val, target))
	}
	cg.vrTypes[inst.Result.ID] = target
}

// emitAtomic 发射原子读改写（文档 01_语法/19_unsafe.md §5.4）。
//
// 一律走 LLVM 的 atomic 指令（顺序一致 / seq_cst）：
//   - 目标槽按 i64* 处理（内存原语约定 8 字节对齐）
//   - load/store/add/sub 用 load atomic / store atomic / atomicrmw
//   - cas 用 cmpxchg（返回 {旧值, 成功位}，取 element 0 得到旧值）
//   - fence 用 fence seq_cst
//
// 全部 seq_cst：x86 上 add/sub/load/store 已天然有序，只有 store/cmpxchg
// 会带 lock 前缀，实测真实负载（引用计数、通道交接）差异 <3%（见规范 §5.4）。
func (cg *Codegen) emitAtomic(inst *nir.AtomicInst) {
	ptr := cg.resolve(inst.Ptr)
	result := ""
	if inst.Result != nil {
		result = cg.vrName(inst.Result) + " = "
	}
	switch inst.Op {
	case "load":
		cg.output.WriteString(fmt.Sprintf("  %sload atomic i64, i8* %s seq_cst, align 8\n", result, ptr))
	case "loadAcquire":
		cg.output.WriteString(fmt.Sprintf("  %sload atomic i64, i8* %s acquire, align 8\n", result, ptr))
	case "store":
		cg.output.WriteString(fmt.Sprintf("  store atomic i64 %s, i8* %s seq_cst, align 8\n", cg.atomicI64(inst.A), ptr))
	case "storeRelease":
		cg.output.WriteString(fmt.Sprintf("  store atomic i64 %s, i8* %s release, align 8\n", cg.atomicI64(inst.A), ptr))
	case "add", "sub":
		op := "add"
		if inst.Op == "sub" {
			op = "sub"
		}
		val := cg.atomicI64(inst.A)
		// atomicrmw 返回**更新前**的值；规范要求返回新值 → 手动加/减一次。
		old := fmt.Sprintf("%%atold.%d", cg.tmpCount)
		cg.tmpCount++
		cg.output.WriteString(fmt.Sprintf("  %s = atomicrmw %s i8* %s, i64 %s seq_cst, align 8\n",
			old, op, ptr, val))
		cg.output.WriteString(fmt.Sprintf("  %s%s i64 %s, %s\n", result, op, old, val))
	case "cas":
		// cmpxchg 的实参是 {i64, i1}：旧值在 element 0。
		tuple := fmt.Sprintf("%%atcmp.%d", cg.tmpCount)
		cg.tmpCount++
		cg.output.WriteString(fmt.Sprintf("  %s = cmpxchg i8* %s, i64 %s, i64 %s seq_cst seq_cst, align 8\n",
			tuple, ptr, cg.atomicI64(inst.A), cg.atomicI64(inst.B)))
		if inst.Result != nil {
			cg.output.WriteString(fmt.Sprintf("  %sextractvalue { i64, i1 } %s, 0\n", result, tuple))
		}
	case "fence":
		cg.output.WriteString("  fence seq_cst\n")
	}
	if inst.Result != nil {
		cg.vrTypes[inst.Result.ID] = "i64"
	}
}

// atomicI64 把原子指令的操作数归一到 i64（原子槽恒为 8 字节）。
// 窄整数（i1/i8/i16/i32）按有符号扩展；已是 i64 则原样返回。
func (cg *Codegen) atomicI64(v nir.Value) string {
	val := cg.resolve(v)
	t := cg.resolveType(v)
	switch t {
	case "i64":
		return val
	case "i1":
		out := fmt.Sprintf("%%atext.%d", cg.tmpCount)
		cg.tmpCount++
		cg.output.WriteString(fmt.Sprintf("  %s = zext i1 %s to i64\n", out, val))
		return out
	case "i8", "i16", "i32":
		out := fmt.Sprintf("%%atext.%d", cg.tmpCount)
		cg.tmpCount++
		cg.output.WriteString(fmt.Sprintf("  %s = sext %s %s to i64\n", out, t, val))
		return out
	}
	return val
}

// llvmType 把 NIR 类型映射为 LLVM 类型；区域所有者结构体在 P2b 句柄模式下
// 占 64 位句柄（MAL §6.1），纯值结构体/字符串/指针保持原映射。
func (cg *Codegen) llvmType(typ string) string {
	if cg.mod != nil && cg.mod.IsHandleType(typ) {
		return "i64"
	}
	return nir.MapTypeToLLVM(typ)
}

// isHandleVal 值在当前模块句柄模式下是否是 64 位句柄（区域所有者结构体）。
// 依据 codegen 已解析的 VR 类型：非句柄结构体是 i8*，句柄是 i64。
func (cg *Codegen) isHandleVal(v nir.Value) bool {
	if cg.mod == nil || !cg.mod.StructHandles {
		return false
	}
	vr, ok := v.(*nir.VirtualRegister)
	if !ok || vr == nil {
		return false
	}
	return cg.vrTypes[vr.ID] == "i64"
}

// elemStorageSize 数组元素物理宽度：可内联值结构体取递归大小。
func (cg *Codegen) elemStorageSize(typ string) int64 {
	if cg.mod != nil {
		return cg.mod.ElemStorageSize(typ)
	}
	return nir.ElemBytes(typ)
}

// isInlineElemType 元素类型是否按内联字节布局（P2b-2）。
func (cg *Codegen) isInlineElemType(typ string) bool {
	if cg.mod == nil {
		return false
	}
	_, ok := cg.mod.InlineValueSize(typ)
	return ok
}

// inlineFieldSize 字段类型在结构体字段位置是否内联（P2b-2），返回字节数。
// Option / 错误元组 / tagged 枚举 / 闭包对象使用专用布局，不参与内联。
func (cg *Codegen) inlineFieldSize(fieldType, objType string) (int64, bool) {
	if cg.mod == nil || !cg.mod.ValueInline || fieldType == "" {
		return 0, false
	}
	if strings.HasPrefix(objType, "Option_") || strings.HasPrefix(objType, "__tuple_") ||
		strings.HasSuffix(objType, "_tagged") || objType == "closure" {
		return 0, false
	}
	return cg.mod.InlineValueSize(fieldType)
}

// resolveType 推断 NIR Value 的 LLVM 类型
func (cg *Codegen) resolveType(val nir.Value) string {
	if val == nil {
		return "i64"
	}
	switch v := val.(type) {
	case *nir.ConstInt:
		// 128 位大字面量（BigVal）是 i128 常量：类型必须标成 i128，
		// 否则传参/存储时被当成 i64（`call i128 @f(i64 大数)` 截断成低 64 位）。
		if v.BigVal != "" {
			return "i128"
		}
		return "i64"
	case *nir.ConstFloat:
		return "double"
	case *nir.ConstBool:
		return "i1"
	case *nir.ConstString:
		return "i8*"
	case *nir.ConstCString:
		return "i8*"
	case *nir.ConstDesc:
		// 结构化描述未静态展开时（lower 保留运行时 clone），desc 实参按空串
		// 发射：运行时 nClone 对空 desc 是恒等，语义与未展开一致。
		return "i8*"
	case *nir.VarRef:
		return "i8*"
	case *nir.FunctionRef:
		return "ptr"
	case *nir.VirtualRegister:
		if t, ok := cg.vrTypes[v.ID]; ok {
			return t
		}
		return "i64"
	default:
		return "i64"
	}
}

func (cg *Codegen) emitReturn(inst *nir.ReturnInst) {
	if inst.Val != nil {
		// 使用函数声明的返回类型，而不是值的推断类型
		retType := cg.currentRetType
		if retType == "" {
			retType = cg.resolveType(inst.Val)
		}
		valType := cg.resolveType(inst.Val)
		val := cg.resolve(inst.Val)

		// 如果类型不匹配，添加转换
		if valType != retType {
			// 简单的类型转换处理
			switch {
			case (retType == "ptr" || retType == "i8*") && valType == "i64":
				// i64 → ptr/i8* (inttoptr)
				tmpVR := fmt.Sprintf("%%tmp.ret.%d", cg.tmpCount)
				cg.tmpCount++
				cg.output.WriteString(fmt.Sprintf("  %s = inttoptr i64 %s to %s\n", tmpVR, val, retType))
				val = tmpVR
				valType = retType
			case retType == "i64" && (valType == "ptr" || valType == "i8*"):
				// ptr/i8* → i64 (ptrtoint)
				tmpVR := fmt.Sprintf("%%tmp.ret.%d", cg.tmpCount)
				cg.tmpCount++
				cg.output.WriteString(fmt.Sprintf("  %s = ptrtoint %s %s to i64\n", tmpVR, valType, val))
				val = tmpVR
				valType = "i64"
			case retType == "i8*" && valType == "ptr":
				// ptr → i8* (bitcast)
				val = fmt.Sprintf("bitcast ptr %s to i8*", val)
				valType = "i8*"
			case retType == "ptr" && valType == "i8*":
				// i8* → ptr
				val = fmt.Sprintf("bitcast i8* %s to ptr", val)
				valType = "ptr"
			case retType == "i64" && valType == "double":
				// 任务闭包统一以 i64 返回：浮点结果按位传递
				tmpVR := fmt.Sprintf("%%tmp.ret.%d", cg.tmpCount)
				cg.tmpCount++
				cg.output.WriteString(fmt.Sprintf("  %s = bitcast double %s to i64\n", tmpVR, val))
				val = tmpVR
				valType = "i64"
			case retType == "i64" && valType == "float":
				tmpVR := fmt.Sprintf("%%tmp.ret.%d", cg.tmpCount)
				cg.tmpCount++
				cg.output.WriteString(fmt.Sprintf("  %s = bitcast float %s to i32\n", tmpVR, val))
				tmpVR2 := fmt.Sprintf("%%tmp.ret.%d", cg.tmpCount)
				cg.tmpCount++
				cg.output.WriteString(fmt.Sprintf("  %s = zext i32 %s to i64\n", tmpVR2, tmpVR))
				val = tmpVR2
				valType = "i64"
			case retType == "i64" && (valType == "i1" || valType == "i8" || valType == "i16" || valType == "i32"):
				tmpVR := fmt.Sprintf("%%tmp.ret.%d", cg.tmpCount)
				cg.tmpCount++
				cg.output.WriteString(fmt.Sprintf("  %s = zext %s %s to i64\n", tmpVR, valType, val))
				val = tmpVR
				valType = "i64"
			case retType == "double" && valType == "i64":
				tmpVR := fmt.Sprintf("%%tmp.ret.%d", cg.tmpCount)
				cg.tmpCount++
				cg.output.WriteString(fmt.Sprintf("  %s = bitcast i64 %s to double\n", tmpVR, val))
				val = tmpVR
				valType = "double"
			}
		}

		cg.output.WriteString(fmt.Sprintf("  ret %s %s\n", retType, val))
	} else if cg.isMainFunc {
		cg.output.WriteString("  ret i32 0\n")
	} else {
		cg.output.WriteString("  ret void\n")
	}
}

// --- 高级语义指令发射（安全网） ---

func (cg *Codegen) emitValDecl(inst *nir.ValDeclInst) {
	// alloca 已经在入口块中处理，这里只处理 store
	if size, ok := cg.inlineSlots[inst.Name]; ok {
		if inst.Init == nil {
			cg.output.WriteString(fmt.Sprintf("  call void @nsoar_memzero(i8* %%%s, i64 %d)\n", inst.Name, size))
			return
		}
		if ci, isZero := inst.Init.(*nir.ConstInt); isZero && ci.Val == 0 {
			cg.output.WriteString(fmt.Sprintf("  call void @nsoar_memzero(i8* %%%s, i64 %d)\n", inst.Name, size))
			return
		}
		// P2b-2c：初始化值的所有权随绑定转移 → 整块字节搬入槽
		// （字符串/闭包指针的引用一并转移，源本体不再被本作用域释放）。
		cg.ensureRuntimeDecl("void", "nsoar_mem_copy", "i8*, i8*, i64")
		cg.output.WriteString(fmt.Sprintf("  call void @nsoar_mem_copy(i8* %%%s, i8* %s, i64 %d)\n",
			inst.Name, cg.resolve(inst.Init), size))
		return
	}
	llType := cg.llvmType(inst.Typ)
	if inst.Init != nil {
		cg.output.WriteString(fmt.Sprintf("  store %s %s, %s* %%%s\n", llType, cg.resolve(inst.Init), llType, inst.Name))
	}
}

func (cg *Codegen) emitValRef(inst *nir.ValRefInst) {
	llType := cg.llvmType(inst.Typ)
	// P2b-2c：内联变量槽即本体 → 读取变量得到本体地址（不 load）。
	if _, ok := cg.inlineSlots[inst.Name]; ok {
		cg.vrMap[inst.Result.ID] = "%" + inst.Name
		cg.vrTypes[inst.Result.ID] = "i8*"
		return
	}
	// mut 参数（D309）在入口已 alloca 成局部槽 → 必须 load，不能当普通参数
	if _, isMut := cg.mutParams[inst.Name]; isMut {
		result := cg.vrName(inst.Result)
		cg.output.WriteString(fmt.Sprintf("  %s = load %s, %s* %%%s\n", result, llType, llType, inst.Name))
		cg.vrTypes[inst.Result.ID] = llType
		// 记录「这个 VR 是从哪个 alloca 槽 load 出来的」。句柄解析的块内
		// CSE 用它做键（见 emitHandleToPtr）：同一个槽在同一个基本块内
		// 被再次 load，读到的必然是同一个句柄——MAL 的句柄是逻辑坐标，
		// 只有 push 扩容才会换值，而换值必经一次 store（发生在别的块里，
		// 块边界已清空 CSE 表）。
		return
	}
	// 函数参数已经是值，不需要 load；局部变量需要从 alloca 加载
	if _, isParam := cg.params[inst.Name]; isParam {
		// 参数：直接映射 VR 到参数名，不生成指令
		cg.vrMap[inst.Result.ID] = "%" + inst.Name
		cg.vrTypes[inst.Result.ID] = llType
	} else {
		// 局部变量：从 alloca 加载
		result := cg.vrName(inst.Result)
		cg.output.WriteString(fmt.Sprintf("  %s = load %s, %s* %%%s\n", result, llType, llType, inst.Name))
		cg.vrTypes[inst.Result.ID] = llType
	}
}

// emitValAddr 取变量存储地址（mem.addressOf）：结果为变量 alloca 槽的 i8*。
// 变量离开作用域后该指针即悬垂——这是 unsafe 使用者的责任。
func (cg *Codegen) emitValAddr(inst *nir.ValAddrInst) {
	result := cg.vrName(inst.Result)
	llType := cg.vars[inst.Name]
	// P2b-2c：内联变量槽即本体，地址就是 %name。
	if _, ok := cg.inlineSlots[inst.Name]; ok {
		if inst.AsMutArg {
			// mut 形参 ABI 仍是 T**（指向「值槽」的指针）。内联变量的值槽
			// 就是本体，这里物化一个临时指针槽保持 ABI；字段级可变操作
			// 通过同一本体地址生效。
			tmp := fmt.Sprintf("%%iasm.%d", cg.tmpCount)
			cg.tmpCount++
			cg.addScratchAlloca(tmp, "i8*")
			cg.output.WriteString(fmt.Sprintf("  store i8* %%%s, i8** %s\n", inst.Name, tmp))
			cg.vrMap[inst.Result.ID] = tmp
			cg.vrTypes[inst.Result.ID] = "i8**"
			return
		}
		cg.vrMap[inst.Result.ID] = "%" + inst.Name
		cg.vrTypes[inst.Result.ID] = "i8*"
		return
	}
	if inst.AsMutArg {
		// mut 参数调用点取址（D309）：槽本身的类型就是 `T**`
		// （`%a = alloca T` → `%a` 是 `T*`，取地址得 `T**`）。
		// 所以直接给 `%a`，不需要 bitcast。
		cg.vrMap[inst.Result.ID] = "%" + inst.Name
		cg.vrTypes[inst.Result.ID] = llType + "*"
		return
	}
	if _, isMut := cg.mutParams[inst.Name]; isMut {
		// mut 参数是入口 alloca 出来的局部槽，地址就是 %name 本身
		cg.output.WriteString(fmt.Sprintf("  %s = bitcast %s* %%%s to i8*\n", result, llType, inst.Name))
		cg.vrTypes[inst.Result.ID] = "i8*"
		return
	}
	if _, isParam := cg.params[inst.Name]; isParam || llType == "" {
		// 不是局部 alloca 槽：可能是全局变量（没有 alloca，符号本身就是地址）。
		if g := cg.lookupGlobal(inst.Name); g != "" {
			cg.output.WriteString(fmt.Sprintf("  %s = bitcast %s* @%s to i8*\n", result, cg.llvmType(g), inst.Name))
			cg.vrTypes[inst.Result.ID] = "i8*"
			return
		}
		// 参数没有 alloca 槽（值传递），取址无合法语义；翻译层应已排除。
		cg.output.WriteString(fmt.Sprintf("  %s = bitcast i8* null to i8*\n", result))
		cg.vrTypes[inst.Result.ID] = "i8*"
		return
	}
	cg.output.WriteString(fmt.Sprintf("  %s = bitcast %s* %%%s to i8*\n", result, llType, inst.Name))
	cg.vrTypes[inst.Result.ID] = "i8*"
}

// emitGlobalAddr 发射全局变量的地址（模块级符号本身就是地址）。
func (cg *Codegen) emitGlobalAddr(inst *nir.GlobalAddrInst) {
	result := cg.vrName(inst.Result)
	llType := cg.llvmType(inst.Typ)
	if llType == "" {
		llType = "i64"
	}
	cg.output.WriteString(fmt.Sprintf("  %s = bitcast %s* @%s to i8*\n", result, llType, inst.Name))
	cg.vrTypes[inst.Result.ID] = "i8*"
}

// emitElemAddr 发射「子对象地址」：结构体字段 / 数组元素 / 全局变量。
//
// mut 参数按引用传递（D309）时调用点需要交出实参自身的槽地址。字段与元素// 的槽都位于宿主本体里（结构体 = 连续 8 字节字段槽，数组 = 连续 8 字节元素槽），
// 所以「基地址 + 偏移」就是那个槽的地址，被调方的写入会直接落回宿主。
func (cg *Codegen) emitElemAddr(inst *nir.ElemAddrInst) {
	result := cg.vrName(inst.Result)
	// 全局变量：模块级符号本身就是地址，没有 alloca 槽
	if inst.Base == nil {
		llType := "i64"
		if g := cg.lookupGlobal(inst.Symbol); g != "" {
			llType = cg.llvmType(g)
		}
		cg.output.WriteString(fmt.Sprintf("  %s = bitcast %s* @%s to i8*\n", result, llType, inst.Symbol))
		cg.vrTypes[inst.Result.ID] = "i8*"
		return
	}
	base := cg.resolve(inst.Base)
	// MAL 句柄编码：数组对象是句柄 i64，取元素地址前先 deref 成数据段指针。
	// P2b：区域所有者结构体也是 i64 句柄，字段地址走通用 handle_to_ptr；
	// 区分依据是 Index（数组元素）还是常量 Offset（结构体字段）。
	if bt := cg.resolveType(inst.Base); bt == "i64" {
		if inst.Index == nil {
			base = cg.emitHandleToPtr(base, "")
		} else {
			if !cg.isAlreadyDeclared("nsoar_array_data_h") {
				cg.pendingDecls = append(cg.pendingDecls, "declare i8* @nsoar_array_data_h(i64) memory(read)")
				cg.markAsDeclared("nsoar_array_data_h")
			}
			ptr := fmt.Sprintf("%s.bp", result)
			cg.output.WriteString(fmt.Sprintf("  %s = call i8* @nsoar_array_data_h(i64 %s)\n", ptr, base))
			base = ptr
		}
	}
	// 数组元素：偏移 = 下标 × 槽宽（动态）
	if inst.Index != nil {
		elemSize := inst.ElemSize
		if elemSize <= 0 {
			elemSize = 8
		}
		idx := cg.resolve(inst.Index)
		off := fmt.Sprintf("%s.off", result)
		cg.output.WriteString(fmt.Sprintf("  %s = mul i64 %s, %d\n", off, idx, elemSize))
		cg.output.WriteString(fmt.Sprintf("  %s = getelementptr i8, i8* %s, i64 %s\n", result, base, off))
		cg.vrTypes[inst.Result.ID] = "i8*"
		return
	}
	cg.output.WriteString(fmt.Sprintf("  %s = getelementptr i8, i8* %s, i64 %d\n",
		result, base, inst.Offset))
	if inst.AsMutArg && inst.InlineBody {
		// 内联值结构体字段：字段地址就是本体指针，而 mut ABI 要 T**。
		// 把本体指针放进临时槽，再把槽地址交给被调方（写回落在本体上）。
		slot := fmt.Sprintf("%s.mslot", result)
		cg.addScratchAlloca(slot, "i8*")
		cg.output.WriteString(fmt.Sprintf("  store i8* %s, i8** %s\n", result, slot))
		addr := fmt.Sprintf("%s.maddr", result)
		cg.output.WriteString(fmt.Sprintf("  %s = bitcast i8** %s to i8*\n", addr, slot))
		cg.vrMap[inst.Result.ID] = addr
		cg.vrTypes[inst.Result.ID] = "i8*"
		return
	}
	cg.vrTypes[inst.Result.ID] = "i8*"
}

// lookupGlobal 在模块全局变量中查找名字，返回其 NIR 类型（未找到返回空串）。
func (cg *Codegen) lookupGlobal(name string) string {
	if cg.mod == nil {
		return ""
	}
	for _, g := range cg.mod.Globals {
		if g.Name == name {
			return g.Type
		}
	}
	return ""
}

func (cg *Codegen) emitWrite(inst *nir.WriteInst) {
	llType := cg.vars[inst.Name]
	// P2b-2c：内联变量槽重新赋值：先释放旧字段，再整块搬入新值
	// （翻译层已保证右值是独立副本/新对象，所有权随赋值转移）。
	if size, ok := cg.inlineSlots[inst.Name]; ok {
		if cg.mod != nil {
			if fn := cg.mod.InlineReleaseFuncs[cg.inlineSlotTypes[inst.Name]]; fn != "" {
				cg.output.WriteString(fmt.Sprintf("  call void @%s(i8* %%%s)\n", fn, inst.Name))
			}
		}
		if ci, isZero := inst.Val.(*nir.ConstInt); isZero && ci.Val == 0 {
			cg.output.WriteString(fmt.Sprintf("  call void @nsoar_memzero(i8* %%%s, i64 %d)\n", inst.Name, size))
			return
		}
		cg.ensureRuntimeDecl("void", "nsoar_mem_copy", "i8*, i8*, i64")
		cg.output.WriteString(fmt.Sprintf("  call void @nsoar_mem_copy(i8* %%%s, i8* %s, i64 %d)\n",
			inst.Name, cg.resolve(inst.Val), size))
		return
	}
	// mut 参数（D309）：名字绑定的是形参 `T**`（指向调用方槽的指针），
	// 写回必须落进调用方的槽 —— 否则被调方扩容后的新句柄留在自己的
	// 栈帧里，调用方仍然看到旧句柄（trees：build 扩容后 bench 拿到旧句柄，
	// total 按旧指针遍历 → 越界）。
	if _, isMut := cg.mutParams[inst.Name]; isMut {
		cg.output.WriteString(fmt.Sprintf("  store %s %s, %s** %%%s\n", llType, cg.resolve(inst.Val), llType, inst.Name))
		return
	}
	// nil 字面量（`NilLit` → i64 常量 0）写进指针槽（extern type / cstr 等 i8*）：
	// LLVM 的 `store i8* 0` 非法，改写为 null 常量（`f = nil` 清空空句柄，§15）。
	if ci, isZero := inst.Val.(*nir.ConstInt); isZero && ci.Val == 0 && (llType == "i8*" || llType == "ptr") {
		cg.output.WriteString(fmt.Sprintf("  store %s null, %s* %%%s\n", llType, llType, inst.Name))
		return
	}
	cg.output.WriteString(fmt.Sprintf("  store %s %s, %s* %%%s\n", llType, cg.resolve(inst.Val), llType, inst.Name))
}

// --- 高级语义指令发射 ---
func (cg *Codegen) emitArrPush(inst *nir.ArrPushInst) {
	// MAL 句柄编码：push 走句柄版运行时函数（数组身份 i64，数据段 slot 或
	// 堆句柄）。inline 快路径前先 handle_to_ptr 把句柄解析为 i8* 做指针算术。
	pushFunc := "nsoar_array_push_h"
	if !cg.isAlreadyDeclared(pushFunc) {
		cg.pendingDecls = append(cg.pendingDecls, fmt.Sprintf("declare i64 @%s(i64, i8*, i64)", pushFunc))
		cg.markAsDeclared(pushFunc)
	}
	if !cg.isAlreadyDeclared("nsoar_array_data_h") {
		cg.pendingDecls = append(cg.pendingDecls, "declare i8* @nsoar_array_data_h(i64) memory(read)")
		cg.markAsDeclared("nsoar_array_data_h")
	}
	result := cg.vrName(inst.Result)
	// 元素宽度：数组是密集存储，按元素真实宽度（i8=1/ i16=2/ i32,f32=4/
	// i64 等=8/ i128=16；可内联值结构体取递归大小）。
	elemSize := cg.elemStorageSize(inst.ElemType)
	inlineElem := cg.isInlineElemType(inst.ElemType)
	// 临时槽取「机器字」下限 8：值在寄存器/栈上仍按字存放，只有拷进
	// 数组时才按 elemSize 截取低字节（MAL §9.8：布局只由运行时拥有）。
	slotBytes := elemSize
	if slotBytes < 8 {
		slotBytes = 8
	}
	valType := cg.resolveType(inst.Val)

	// 句柄 → 数组数据段指针（后续 inline 逻辑仍按 i8* 做算术）。
	arrH := cg.resolve(inst.Arr)
	arr := cg.emitArrayDataPtrFor(inst.Arr, arrH, "aparr")

	// ────────────────────────────────────────────────────────────────────
	// 统一「元素槽内容」语义（关键）
	//
	// 数组元素的**槽宽恒为 elemSize**（8，i128 为 16），槽里存的是：
	//   - 标量：值本身；
	//   - 指针表示（struct / string / []T / map / chan / task / shared / ptr）：
	//     指向数据区的**指针值**（8 字节），不是数据本体。
	//
	// push 必须把一个「长这样的一槽内容」交给数组。做法是先把要写入的槽
	// 内容放进与 elemSize 同宽的临时槽 `tmpVar`，之后：
	//   - 快路径：从 tmpVar 读 elemSize 字节写进数组槽；
	//   - 慢路径：把 tmpVar 的地址交给 nsoar_array_push，由它 memcpy。
	//
	// **两条路径必须对同一份字节操作**。历史缺陷：曾让指针表示元素直接传
	// `inst.Val`（结构体本体地址）给慢路径，快路径却存指针值——于是扩容那
	// 一次把「结构体第一个字段」当元素写进槽（实测 `[]Inst` 第 5 个元素变成
	// 数值 4，后续当指针解引用 → 0xC0000005 / ASan read at 0x4）。
	//
	// 临时槽必须**精确等于 elemSize**：128 位元素要 16 字节空间，按 8 字节
	// 写会丢掉高 64 位（历史缺陷：`[]i128` push 后读回是低半）。
	// ────────────────────────────────────────────────────────────────────
	tmpVar := fmt.Sprintf("%%ap.%d", cg.tmpCount)
	cg.tmpCount++
	ptrElem := valType == "i8*" && elemSize == 8
	var ptrVar string
	if inlineElem {
		if inst.MoveInline {
			// P2b 优化：push 实参是新建/刚克隆的独立本体，所有权随
			// push 转移 → 直接搬参数字节，省掉字段级 retain 临时槽。
			ptrVar = cg.resolve(inst.Val)
			ptrElem = false
			valType = "i8*"
		} else {
			// 值结构体元素内联——临时槽按本体大小，字段级复制（ARC 感知）。
			cg.addScratchAlloca(tmpVar, fmt.Sprintf("[%d x i8]", elemSize))
			ptrVar = fmt.Sprintf("%%app.%d", cg.tmpCount)
			cg.tmpCount++
			cg.output.WriteString(fmt.Sprintf("  %s = bitcast [%d x i8]* %s to i8*\n", ptrVar, elemSize, tmpVar))
			fn := ""
			if cg.mod != nil {
				fn = cg.mod.InlineCopyFuncs[inst.ElemType]
			}
			if fn == "" {
				cg.unimplemented = append(cg.unimplemented,
					fmt.Sprintf("ArrPushInst(%s): 缺少内联复制函数", inst.ElemType))
			} else {
				cg.output.WriteString(fmt.Sprintf("  call void @%s(i8* %s, i8* %s)\n",
					fn, ptrVar, cg.resolve(inst.Val)))
			}
			ptrElem = false
			valType = "i8*"
		}
	} else {
		cg.addScratchAlloca(tmpVar, bitcastIntOf(slotBytes))
		// 清零：避免读取未初始化栈字节（窄类型只写低几位，高位是垃圾）。
		// 指针型元素（valType == "i8*" 且槽宽 8）直接存指针值，无需清零也
		// 无需 bitcast——这是 `[]Node` / `[]string` 等最常见的形态。
		if !ptrElem {
			cg.output.WriteString(fmt.Sprintf("  store %s zeroinitializer, %s* %s\n",
				bitcastIntOf(slotBytes), bitcastIntOf(slotBytes), tmpVar))
		}
		tmpTyped := fmt.Sprintf("%%apt.%d", cg.tmpCount)
		cg.tmpCount++
		storeType := valType
		storeVal := cg.resolve(inst.Val)
		// 槽宽由元素类型决定（u64 槽 8 字节），而大整数字面量被
		// resolveType 标成 i128。直接 store i128 会写出槽外（arm64 上
		// 覆盖相邻栈槽）。按槽宽截断：u64 元素能容纳 i128 常量，前端
		// 已做范围校验。
		if isIntLLVMType(valType) && llvmIntBits(valType) > int(slotBytes)*8 {
			tr := fmt.Sprintf("%%atr.%d", cg.tmpCount)
			cg.tmpCount++
			storeType = bitcastIntOf(slotBytes)
			cg.output.WriteString(fmt.Sprintf("  %s = trunc %s %s to %s\n", tr, valType, storeVal, storeType))
			storeVal = tr
		}
		if ptrElem {
			// 槽本身就是 i64 宽，i8* 与 i64 同宽：直接 bitcast 指针槽类型。
			cg.output.WriteString(fmt.Sprintf("  %s = bitcast %s* %s to i8**\n", tmpTyped, bitcastIntOf(slotBytes), tmpVar))
		} else {
			cg.output.WriteString(fmt.Sprintf("  %s = bitcast %s* %s to %s*\n", tmpTyped, bitcastIntOf(slotBytes), tmpVar, storeType))
		}
		cg.output.WriteString(fmt.Sprintf("  store %s %s, %s* %s\n", storeType, storeVal, storeType, tmpTyped))
		// 指向元素槽首的 i8*（供运行时 memcpy / 内联多字拷贝使用）
		ptrVar = fmt.Sprintf("%%app.%d", cg.tmpCount)
		cg.tmpCount++
		cg.output.WriteString(fmt.Sprintf("  %s = bitcast %s* %s to i8*\n", ptrVar, bitcastIntOf(slotBytes), tmpVar))
	}

	// 内联快路径：len < cap 时直接「写入元素 + len++」（无函数调用）；
	// 容量不足才调用运行时（可能扩容/换缓冲）。返回值经 phi 合并。
	//
	// **必须先判空**（同 emitArrGet / emitArrSet）：零值数组字段（结构体未提供
	// 该字段）是 nil，而 nil 没有 len/cap 头，`arr - 16` 会读到空指针前面
	// → 段错误。空数组的 push 语义是「分配后写入」，由运行时慢路径负责。
	n := cg.tmpCount
	cg.tmpCount++
	notnull := fmt.Sprintf("%%pnn.%d", n)
	lenp := fmt.Sprintf("%%plp.%d", n)
	lenv := fmt.Sprintf("%%plv.%d", n)
	capp := fmt.Sprintf("%%pcp.%d", n)
	capv := fmt.Sprintf("%%pcv.%d", n)
	fit := fmt.Sprintf("%%pfit.%d", n)
	off := fmt.Sprintf("%%poff.%d", n)
	dst := fmt.Sprintf("%%pdst.%d", n)
	fv := fmt.Sprintf("%%pfv.%d", n)
	len1 := fmt.Sprintf("%%pl1.%d", n)
	slowr := fmt.Sprintf("%%psr.%d", n)
	cg.output.WriteString(fmt.Sprintf("  %s = icmp ne i8* %s, null\n", notnull, arr))
	cg.output.WriteString(fmt.Sprintf("  br i1 %s, label %%apcalc_%d, label %%apslow_%d\n", notnull, n, n))
	cg.output.WriteString(fmt.Sprintf("apcalc_%d:\n", n))
	cg.output.WriteString(fmt.Sprintf("  %s = getelementptr i8, i8* %s, i64 -16\n", lenp, arr))
	cg.output.WriteString(fmt.Sprintf("  %s = load i64, i8* %s\n", lenv, lenp))
	cg.output.WriteString(fmt.Sprintf("  %s = getelementptr i8, i8* %s, i64 -8\n", capp, arr))
	cg.output.WriteString(fmt.Sprintf("  %s = load i64, i8* %s\n", capv, capp))
	// cap 高两位可能带「数据段已逃逸到静态 region」标记（见运行时
	// STATIC_DATA_FLAG），比较前必须 mask 掉，否则 len >= cap 永假。
	capvm := fmt.Sprintf("%%pcvm.%d", n)
	cg.output.WriteString(fmt.Sprintf("  %s = and i64 %s, 4611686018427387903\n", capvm, capv))
	cg.output.WriteString(fmt.Sprintf("  %s = icmp slt i64 %s, %s\n", fit, lenv, capvm))
	cg.output.WriteString(fmt.Sprintf("  br i1 %s, label %%appush_%d, label %%apslow_%d\n", fit, n, n))
	// 慢路径：容量不足。先尝试**内联扩容**（MAL §3.7.2 分配侧）——
	// 若数组恰好是当前 arena 块尾、且与当前 region 同 tag，扩容就是
	// 「原地长大 + len++」，全程无函数调用；否则交运行时完整实现
	// （可能换 region / 新分配 / 拷贝）。返回值经 phi 合并。
	cg.output.WriteString(fmt.Sprintf("apslow_%d:\n", n))
	slowOK := cg.emitArrPushGrowInline(n, arrH, arr, elemSize, lenp, ptrVar, ptrElem, valType, slowr)
	slowLabel := fmt.Sprintf("apslow_%d", n)
	if !slowOK {
		cg.output.WriteString(fmt.Sprintf("  %s = call i64 @%s(i64 %s, i8* %s, i64 %d)\n", slowr, pushFunc, arrH, ptrVar, elemSize))
		// P6：零值数组首次 push 会返回新句柄——直接写回调用方给的槽地址，
		// 不再需要独立的写回指令。非零数组的慢路径句柄不变，写入同值无害
		// 且只发生在冷路径。
		if inst.Cell != nil {
			cg.output.WriteString(fmt.Sprintf("  store i64 %s, i8* %s\n", slowr, cg.resolve(inst.Cell)))
		}
		// **刷新身份单元缓存**：mut 数组形参的单元缓存的是**数据段指针**，
		// 而 push 扩容后数据段会搬移（新句柄指向新缓冲）。不刷新的话，
		// 函数内后续 `arr.len()` / `arr[i]` 经 `nsoar_array_data_from_cell`
		// 读到的是**旧数据段**（已释放）→ 越界读/非法地址（实测 17-32 个
		// 元素触发扩容即崩溃）。这里把新句柄解析成数据指针写回单元。
		//
		// 注意单位语义：单元存数据指针（`nsoar_array_arena_h` 写入
		// `data+16`），不是句柄——这正是 `inst.Cell` 分支写 i64 的分支
		// 不适用于 mut 数组形参的原因（那些槽存的是句柄）。
		if cellParam, ok := cg.paramCellForHandle(inst.Arr); ok {
			upd := fmt.Sprintf("%%cu.%d", n)
			cg.output.WriteString(fmt.Sprintf("  %s = call i8* @nsoar_array_data_h(i64 %s)\n", upd, slowr))
			cg.output.WriteString(fmt.Sprintf("  store i8* %s, i8* %%%s\n", upd, cellParam))
		}
		// **作废数据指针 CSE**：`emitArrayDataPtrFor` 会把
		// `array_data_from_cell(cell)` 的结果缓存进 `h2pCSE`。扩容后单元
		// 内容变了，缓存的旧数据指针立即失效；不删除的话后续 `arr[i]` /
		// `arr.len()` 仍用旧段地址（已释放）→ 越界读。这正是「每次 push
		// 后只重读 cell」这一契约失效的地方。
		delete(cg.h2pCSE, "cell:"+arrH)
		cg.output.WriteString(fmt.Sprintf("  br label %%apjoin_%d\n", n))
	} else {
		// 内联扩容路径自带收尾块（gpdone）：慢路径结果放在 slowr。
		slowLabel = fmt.Sprintf("gpdone_%d", n)
	}
	// 快路径：直接写元素 + len++。按**元素真实宽度**拷贝（密集布局）：
	// 1/2/4/8 字节各一条 load+store，128 位拆成两次 i64 搬运，
	// 保持「无函数调用」的零开销快路径。
	cg.output.WriteString(fmt.Sprintf("appush_%d:\n", n))
	cg.output.WriteString(fmt.Sprintf("  %s = mul i64 %s, %d\n", off, lenv, elemSize))
	cg.output.WriteString(fmt.Sprintf("  %s = getelementptr i8, i8* %s, i64 %s\n", dst, arr, off))
	if inlineElem {
		// 内联值结构体元素：源临时槽已完成字段级复制（ARC retain），
		// 快路径只需按字节搬进数组槽。emitSlotCopy 会把 ≤64 字节的
		// 拷贝展开成 i64 搬运（trees 的 Node 24B 每节点省一次真实调用）。
		cg.emitSlotCopy(dst, ptrVar, strconv.FormatInt(elemSize, 10),
			fmt.Sprintf("%%apc.%d", n))
	} else {
		switch elemSize {
		case 1, 2, 4, 8:
			// 只做字节搬运，不解释类型（`load i64` 与 `load i8*` 位级相同）。
			t := bitcastIntOf(elemSize)
			cg.output.WriteString(fmt.Sprintf("  %s = load %s, i8* %s\n", fv, t, ptrVar))
			cg.output.WriteString(fmt.Sprintf("  store %s %s, i8* %s\n", t, fv, dst))
		default:
			// 两字槽：低位字 + 高位字各拷一次（按 8 字节对齐的连续布局）
			hiSrc := fmt.Sprintf("%%phi.%d", n)
			hiDst := fmt.Sprintf("%%phd.%d", n)
			cg.output.WriteString(fmt.Sprintf("  %s = getelementptr i8, i8* %s, i64 8\n", hiSrc, ptrVar))
			cg.output.WriteString(fmt.Sprintf("  %s = getelementptr i8, i8* %s, i64 8\n", hiDst, dst))
			cg.output.WriteString(fmt.Sprintf("  %s = load i64, i8* %s\n", fv, ptrVar))
			cg.output.WriteString(fmt.Sprintf("  store i64 %s, i8* %s\n", fv, dst))
			hiVal := fmt.Sprintf("%%phv.%d", n)
			cg.output.WriteString(fmt.Sprintf("  %s = load i64, i8* %s\n", hiVal, hiSrc))
			cg.output.WriteString(fmt.Sprintf("  store i64 %s, i8* %s\n", hiVal, hiDst))
		}
	}
	cg.output.WriteString(fmt.Sprintf("  %s = add i64 %s, 1\n", len1, lenv))
	cg.output.WriteString(fmt.Sprintf("  store i64 %s, i8* %s\n", len1, lenp))
	cg.output.WriteString(fmt.Sprintf("  br label %%apjoin_%d\n", n))
	cg.output.WriteString(fmt.Sprintf("apjoin_%d:\n", n))
	// **句柄稳定**（MAL §3.2「扩容不改句柄」）：对**已存在**的数组，push 前后
	// 句柄恒为 arrH——运行时只改写身份单元里的数据地址。
	//
	// 唯一例外是**零值数组**（arrH == 0）：push 必须先分配出一个新数组，
	// 句柄从 0 变成新值，调用方必须回写（`n.kids.push(1)` 里的 kids 字段）。
	// 因此这里仍需要一个 phi：快路径给 arrH，慢路径给运行时的返回值。
	// 已存在数组的慢路径返回的就是 arrH 本身，所以 phi 在热路径上通常
	// 可以直接被折叠，代价远小于旧模型「每次扩容都可能换句柄」。
	cg.output.WriteString(fmt.Sprintf("  %s = phi i64 [ %s, %%%s ], [ %s, %%appush_%d ]\n",
		result, slowr, slowLabel, arrH, n))
	cg.vrTypes[inst.Result.ID] = "i64"
	// 数据地址可能变了 → 本块内该句柄的数据指针缓存失效。
	cg.invalidateArrayDataPtr(arrH)
}

// emitArrAppend 发射批量追加循环的元素写入（设计见
// docs/开发流程/内存管理/设计-批量追加.md）。
//
// Base 是运行时 prepare 原语返回的**元素区起始指针**，Index 是相对它的
// 元素下标；循环前已保证容量，循环出口统一发布长度。因此这里没有判空、
// 边界检查、句柄解析，也不写长度——只有一次地址计算 + 一次定宽 store。
//
// 编译器不接触任何块头/物理布局：base 是不透明指针，元素宽度来自
// ElemType 的槽宽（MAL §9.8）。
func (cg *Codegen) emitArrAppend(inst *nir.ArrAppendInst) {
	elemSize := cg.elemStorageSize(inst.ElemType)
	inlineElem := cg.isInlineElemType(inst.ElemType)
	slotTyp := bitcastIntOf(elemSize)
	valType := cg.resolveType(inst.Val)
	val := cg.resolve(inst.Val)
	if !inlineElem && valType != slotTyp {
		// 与 push 的「清零槽 + 窄写」字节一致：窄整数零扩展到槽宽。
		val = cg.coerceToWidth(val, valType, slotTyp)
	}
	n := cg.tmpCount
	cg.tmpCount++
	off := fmt.Sprintf("%%aaoff.%d", n)
	ptr := fmt.Sprintf("%%aap.%d", n)
	cg.output.WriteString(fmt.Sprintf("  %s = mul i64 %s, %d\n", off, cg.resolve(inst.Index), elemSize))
	cg.output.WriteString(fmt.Sprintf("  %s = getelementptr i8, i8* %s, i64 %s\n",
		ptr, cg.resolve(inst.Base), off))
	if inlineElem {
		// 内联值结构体元素：目标槽是本体字节。
		if inst.MoveInline {
			cg.ensureRuntimeDecl("void", "nsoar_mem_copy", "i8*, i8*, i64")
			cg.output.WriteString(fmt.Sprintf("  call void @nsoar_mem_copy(i8* %s, i8* %s, i64 %d)\n",
				ptr, val, elemSize))
			return
		}
		fn := ""
		if cg.mod != nil {
			fn = cg.mod.InlineCopyFuncs[inst.ElemType]
		}
		if fn == "" {
			cg.unimplemented = append(cg.unimplemented,
				fmt.Sprintf("ArrAppendInst(%s): 缺少内联复制函数", inst.ElemType))
		} else {
			cg.output.WriteString(fmt.Sprintf("  call void @%s(i8* %s, i8* %s)\n", fn, ptr, val))
		}
		return
	}
	cg.output.WriteString(fmt.Sprintf("  store %s %s, i8* %s\n", slotTyp, val, ptr))
}

// emitArrReserve 发射数组预分配（D374）。
func (cg *Codegen) emitArrReserve(inst *nir.ArrReserveInst) {
	// MAL 句柄编码：reserve 走句柄版（数组身份 i64）。运行时内部按句柄
	// 解析出数据段指针后走原 arena/堆逻辑。
	fn := "nsoar_array_reserve_h"
	if !cg.isAlreadyDeclared(fn) {
		cg.pendingDecls = append(cg.pendingDecls,
			fmt.Sprintf("declare i64 @%s(i64, i64, i64)", fn))
		cg.markAsDeclared(fn)
	}
	result := cg.vrName(inst.Result)
	// elemSize 按真实元素槽宽传（D378）：`[]i128` 的元素占 16 字节。
	// 历史上写死 8，reserve 会按错误步长预留容量。
	cg.output.WriteString(fmt.Sprintf("  %s = call i64 @%s(i64 %s, i64 %d, i64 %s)\n",
		result, fn, cg.resolve(inst.Arr), cg.elemStorageSize(inst.ElemType), cg.resolve(inst.N)))
	cg.vrTypes[inst.Result.ID] = "i64"
}

func (cg *Codegen) emitArrPop(inst *nir.ArrPopInst) {
	// MAL 句柄编码：pop 返回「被弹出元素」——元素槽地址是 deref 后的临时
	// 指针（i8*），不需要句柄。数组本身 pop 后长度递减，句柄不变（除非
	// 空数组 panic）。因此 pop 只需句柄 → 指针解析后照旧返回元素指针。
	if !cg.isAlreadyDeclared("nsoar_array_data_h") {
		cg.pendingDecls = append(cg.pendingDecls, "declare i8* @nsoar_array_data_h(i64) memory(read)")
		cg.markAsDeclared("nsoar_array_data_h")
	}
	if !cg.isAlreadyDeclared("nsoar_array_pop") {
		cg.pendingDecls = append(cg.pendingDecls, "declare i8* @nsoar_array_pop(i8*, i64)")
		cg.markAsDeclared("nsoar_array_pop")
	}
	result := cg.vrName(inst.Result)
	elemSize := cg.elemStorageSize(inst.ElemType)
	// 句柄 → 数据段指针，再走现有 pop（pop 不改变数组身份）。
	arrPtr := fmt.Sprintf("%%apop.%d", cg.tmpCount)
	cg.tmpCount++
	cg.output.WriteString(fmt.Sprintf("  %s = call i8* @nsoar_array_data_h(i64 %s)\n",
		arrPtr, cg.resolve(inst.Arr)))
	// 运行时 pop：读取最后一个元素并递减长度（空数组 → panic）。
	// 返回指向被弹出元素槽的指针——数组未重新分配，槽仍在原处；
	// 长度已递减，数组析构不会再释放该元素（所有权转移给调用方）。
	elemPtr := fmt.Sprintf("%%ape.%d", cg.tmpCount)
	cg.tmpCount++
	cg.output.WriteString(fmt.Sprintf("  %s = call i8* @nsoar_array_pop(i8* %s, i64 %d)\n",
		elemPtr, arrPtr, elemSize))

	if cg.isInlineElemType(inst.ElemType) {
		// 内联值结构体元素：槽是本体字节，必须复制到独立 region blob 再
		// 返回（数组后续 push 会复用该槽）。所有权随弹出值转移，无需 retain。
		cg.ensureRuntimeDecl("i8*", "nsoar_arena_alloc", "i64")
		cg.ensureRuntimeDecl("void", "nsoar_mem_copy", "i8*, i8*, i64")
		blob := fmt.Sprintf("%%apob.%d", cg.tmpCount)
		cg.tmpCount++
		cg.output.WriteString(fmt.Sprintf("  %s = call i8* @nsoar_arena_alloc(i64 %d)\n",
			blob, elemSize))
		cg.output.WriteString(fmt.Sprintf("  call void @nsoar_mem_copy(i8* %s, i8* %s, i64 %d)\n",
			blob, elemPtr, elemSize))
		cg.output.WriteString(fmt.Sprintf("  %s = bitcast i8* %s to i8*\n", result, blob))
		cg.vrTypes[inst.Result.ID] = "i8*"
		return
	}

	elemType := inst.ElemType
	if elemType == "" {
		elemType = "i8*"
	}
	llElemType := cg.llvmType(elemType)
	if llElemType == "void" {
		llElemType = "i8*"
	}
	ptrType := llElemType + "*"
	cg.output.WriteString(fmt.Sprintf("  %s.bc = bitcast i8* %s to %s\n", result, elemPtr, ptrType))
	cg.output.WriteString(fmt.Sprintf("  %s = load %s, %s %s.bc\n", result, llElemType, ptrType, result))
	cg.vrTypes[inst.Result.ID] = llElemType
}

func (cg *Codegen) emitArrRemove(inst *nir.ArrRemoveInst) {
	// MAL 句柄编码：remove 走句柄版（返回新数组句柄 i64）。
	if !cg.isAlreadyDeclared("nsoar_array_remove_h") {
		cg.pendingDecls = append(cg.pendingDecls, "declare i64 @nsoar_array_remove_h(i64, i64, i64)")
		cg.markAsDeclared("nsoar_array_remove_h")
	}
	result := cg.vrName(inst.Result)
	cg.output.WriteString(fmt.Sprintf("  %s = call i64 @nsoar_array_remove_h(i64 %s, i64 %s, i64 %d)\n",
		result, cg.resolve(inst.Arr), cg.resolve(inst.Index), cg.elemStorageSize(inst.ElemType)))
	cg.vrTypes[inst.Result.ID] = "i64"
}

// mapReceiverArgIndex 返回该运行时函数的「Map 本体实参」下标（-1 = 不是）。
//
// Map 在 NIR 里是 i64 句柄（与数组一致），而运行时内部实现仍按指针算术，
// 因此 ABI 边界要做一次 handleToPtr。这里只列出**以 Map 为第一个实参**
// 的入口；`nsoar_map_new` 无实参，不在此列。
func mapReceiverArgIndex(funcName string) int {
	base := funcName
	for _, sfx := range []string{"_s", "_i", "_ws", "_wi"} {
		if strings.HasSuffix(base, sfx) && strings.HasPrefix(base, "nsoar_map_") {
			base = strings.TrimSuffix(base, sfx)
			break
		}
	}
	switch base {
	case "nsoar_map_len", "nsoar_map_del", "nsoar_map_keys", "nsoar_map_keys_int",
		"nsoar_map_values_int", "nsoar_map_keys_h", "nsoar_map_keys_int_h",
		"nsoar_map_values_int_h", "nsoar_map_values_desc_h", "nsoar_map_values_desc",
		"nsoar_map_get", "nsoar_map_has", "nsoar_map_set", "nsoar_map_set_desc",
		"nsoar_map_del_desc", "nsoar_map_get_slot":
		return 0
	}
	return -1
}

// mapKeyArgIndex 返回该运行时函数的「键实参」下标（-1 = 不是 Map 函数）。
//
// 这些函数的键形参统一是 i64（机器字），调用点必须把指针/浮点/bool
// 归一化过去，否则会生成 `i8* 0` 这类非法 IR。
func mapKeyArgIndex(funcName string) int {
	// 去掉单态化后缀再判（`nsoar_map_get_i` → `nsoar_map_get`）
	base := funcName
	for _, sfx := range []string{"_s", "_i"} {
		if strings.HasSuffix(base, sfx) && strings.HasPrefix(base, "nsoar_map_") {
			base = strings.TrimSuffix(base, sfx)
			break
		}
	}
	// 只列实际会发射的名字（单态化入口 `_s`/`_i` 已在上方剥掉）。
	switch base {
	case "nsoar_map_get", "nsoar_map_has", "nsoar_map_del",
		"nsoar_map_set_desc", "nsoar_map_del_desc", "nsoar_map_get_slot":
		return 1
	}
	return -1
}

// mapKeyOperand 把键统一成 i64（机器字）传给运行时。
//
// 运行时把键一律按「一个机器字」处理：字符串键是字符指针的位模式，
// 整数/浮点/bool/枚举 tag/裸指针就是值本身。所以这里：
//   - 指针型键（字符串、ptr<T>）→ ptrtoint；
//   - 浮点 → bitcast 到 i64（保持位模式，Map 键按位相等）；
//   - bool → zext；
//   - 数值型键 → 直接就是 i64（窄整数已由上游扩展）。
//
// 不转换会生成 `i8* 0` 这类非法 IR（常量 0 被当成空指针字面量）。
func (cg *Codegen) mapKeyOperand(key nir.Value) string {
	if key == nil {
		return "0"
	}
	expr := cg.resolve(key)
	typ := cg.resolveType(key)
	// 已经是 i64 的值不再转换（重复 ptrtoint 会生成 `ptrtoint i64 ... to i64`
	// 这种非法 IR）。resolveType 对部分临时 VR 会返回空，此时按 i64 处理。
	if typ == "i64" || typ == "" {
		return expr
	}
	switch typ {
	case "i8*", "ptr":
		tmp := fmt.Sprintf("%%kconv.%d", cg.tmpCount)
		cg.tmpCount++
		cg.output.WriteString(fmt.Sprintf("  %s = ptrtoint %s %s to i64\n", tmp, typ, expr))
		return tmp
	case "double", "float":
		tmp := fmt.Sprintf("%%kconv.%d", cg.tmpCount)
		cg.tmpCount++
		cg.output.WriteString(fmt.Sprintf("  %s = bitcast %s %s to i64\n", tmp, typ, expr))
		return tmp
	case "i1":
		tmp := fmt.Sprintf("%%kconv.%d", cg.tmpCount)
		cg.tmpCount++
		cg.output.WriteString(fmt.Sprintf("  %s = zext i1 %s to i64\n", tmp, expr))
		return tmp
	case "i8", "i16", "i32":
		// 窄整数键：Map 键槽是机器字（i64），按运行时约定做**符号扩展**
		// （与 emitCall 的窄整数实参提升一致）。get/set 用同一规则，
		// 哈希/相等判定一致；快照再按键宽取低字节还原原值。
		tmp := fmt.Sprintf("%%kconv.%d", cg.tmpCount)
		cg.tmpCount++
		cg.output.WriteString(fmt.Sprintf("  %s = sext %s %s to i64\n", tmp, typ, expr))
		return tmp
	}
	return expr
}

// mapPtrOperand 把 Map 句柄（i64）解析成运行时内部实现期望的指针（i8*）。
//
// MAL 句柄编码：Map 与数组同为区域所有者，NIR/LLVM 层是 i64 句柄。
// 运行时的 map 实现（mapFindString / mapBucketSlot …）仍按指针算术，
// 因此所有 ABI 边界统一在这里做一次 handleToPtr。
//
// 块内 CSE 由 emitHandleToPtr 负责——同一 Map 的多次操作只解析一次。
func (cg *Codegen) mapPtrOperand(m nir.Value) string {
	if m == nil {
		return "null"
	}
	h := cg.resolve(m)
	// 常量 0 = 空 Map：直接给 null，避免 handle_to_ptr(0) 的调用。
	if ci, ok := m.(*nir.ConstInt); ok && ci.Val == 0 {
		return "null"
	}
	return cg.emitHandleToPtr(h, "mp")
}

func (cg *Codegen) emitMapDel(inst *nir.MapDelInst) {
	delFn := "nsoar_map_del" + nir.MapEntrySuffix(inst.KeyType)
	// 节点 next 偏移依赖值槽宽（D378），所有删除入口都要传 valSize。
	// P2b-2b：内联值结构体的值槽宽取本体大小。
	valSize := cg.mod.TypeStorageSize(inst.ValType)
	if cg.mod == nil {
		valSize = nir.SlotBytes(inst.ValType)
	}
	if inst.DropFn != "" {
		// S2-E3：释放语义在编译期生成，运行时只收函数指针。
		delFn = "nsoar_map_del_desc" + nir.MapEntrySuffix(inst.KeyType)
		if !cg.isAlreadyDeclared(delFn) {
			cg.pendingDecls = append(cg.pendingDecls, "declare void @"+delFn+"(i8*, i64, i64, i64)")
			cg.markAsDeclared(delFn)
		}
		tmp := fmt.Sprintf("%%kconv.%d", cg.tmpCount)
		cg.tmpCount++
		cg.output.WriteString(fmt.Sprintf("  %s = ptrtoint ptr @%s to i64\n", tmp, inst.DropFn))
		cg.output.WriteString(fmt.Sprintf("  call void @%s(i8* %s, i64 %s, i64 %s, i64 %d)\n",
			delFn, cg.mapPtrOperand(inst.Map), cg.mapKeyOperand(inst.Key), tmp, valSize))
		return
	}
	if !cg.isAlreadyDeclared(delFn) {
		cg.pendingDecls = append(cg.pendingDecls, "declare void @"+delFn+"(i8*, i64, i64)")
		cg.markAsDeclared(delFn)
	}
	cg.output.WriteString(fmt.Sprintf("  call void @%s(i8* %s, i64 %s, i64 %d)\n",
		delFn, cg.mapPtrOperand(inst.Map), cg.mapKeyOperand(inst.Key), valSize))
}

func (cg *Codegen) emitMapHas(inst *nir.MapHasInst) {
	hasFn := "nsoar_map_has" + nir.MapEntrySuffix(inst.KeyType)
	if !cg.isAlreadyDeclared(hasFn) {
		cg.pendingDecls = append(cg.pendingDecls, "declare i64 @"+hasFn+"(i8*, i64, i64)")
		cg.markAsDeclared(hasFn)
	}
	// 节点 next 偏移依赖值槽宽（D378/P2b-2b）：内联值结构体按本体大小，
	// 与 map.set/get/del 及释放遍历保持一致。
	valSize := nir.SlotBytes(inst.ValType)
	if cg.mod != nil {
		valSize = cg.mod.TypeStorageSize(inst.ValType)
	}
	result := cg.vrName(inst.Result)
	cg.output.WriteString(fmt.Sprintf("  %s = call i64 @%s(i8* %s, i64 %s, i64 %d)\n",
		result, hasFn, cg.mapPtrOperand(inst.Map), cg.mapKeyOperand(inst.Key), valSize))
	cg.vrTypes[inst.Result.ID] = "i64"
}

func (cg *Codegen) emitMapLen(inst *nir.MapLenInst) {
	if !cg.isAlreadyDeclared("nsoar_map_len") {
		cg.pendingDecls = append(cg.pendingDecls, "declare i64 @nsoar_map_len(i8*)")
		cg.markAsDeclared("nsoar_map_len")
	}
	result := cg.vrName(inst.Result)
	cg.output.WriteString(fmt.Sprintf("  %s = call i64 @nsoar_map_len(i8* %s)\n",
		result, cg.mapPtrOperand(inst.Map)))
	cg.vrTypes[inst.Result.ID] = "i64"
}

func (cg *Codegen) emitMapKeys(inst *nir.MapKeysInst) {
	// 非 string 键的键是「值」（机器字），键快照不 retain → 走 _int 变体。
	// 键快照数组按**键的元素宽度**构造（[]u32 的键快照是 4 字节元素）。
	fn := "nsoar_map_keys_h"
	intKeys := inst.KeyType != "" && inst.KeyType != "string"
	if intKeys {
		fn = "nsoar_map_keys_int_h"
	}
	if !cg.isAlreadyDeclared(fn) {
		if intKeys {
			cg.pendingDecls = append(cg.pendingDecls, "declare i64 @"+fn+"(i8*, i64, i64)")
		} else {
			cg.pendingDecls = append(cg.pendingDecls, "declare i64 @"+fn+"(i8*, i64)")
		}
		cg.markAsDeclared(fn)
	}
	result := cg.vrName(inst.Result)
	// 节点 next 偏移依赖值槽宽（内联值结构体取本体大小）。
	valSize := nir.SlotBytes(inst.ValType)
	if cg.mod != nil {
		valSize = cg.mod.TypeStorageSize(inst.ValType)
	}
	if intKeys {
		cg.output.WriteString(fmt.Sprintf("  %s = call i64 @%s(i8* %s, i64 %d, i64 %d)\n",
			result, fn, cg.mapPtrOperand(inst.Map),
			valSize, nir.ElemBytes(inst.KeyType)))
	} else {
		cg.output.WriteString(fmt.Sprintf("  %s = call i64 @%s(i8* %s, i64 %d)\n",
			result, fn, cg.mapPtrOperand(inst.Map), valSize))
	}
	cg.vrTypes[inst.Result.ID] = "i64"
}

func (cg *Codegen) emitMapValues(inst *nir.MapValuesInst) {
	// MAL 句柄编码：Map 值快照是数组 → 句柄 i64。
	// 节点值槽仍是机器字（SlotBytes），快照数组元素按真实宽度（ElemBytes）。
	if !cg.isAlreadyDeclared("nsoar_map_values_int_h") {
		cg.pendingDecls = append(cg.pendingDecls, "declare i64 @nsoar_map_values_int_h(i8*, i64, i64)")
		cg.markAsDeclared("nsoar_map_values_int_h")
	}
	result := cg.vrName(inst.Result)
	// 节点值槽宽与快照元素宽都要按内联本体大小（P2b-2b）。
	valSize := nir.SlotBytes(inst.ValType)
	elemSize := nir.ElemBytes(inst.ValType)
	if cg.mod != nil {
		valSize = cg.mod.TypeStorageSize(inst.ValType)
		elemSize = cg.mod.ElemStorageSize(inst.ValType)
	}
	cg.output.WriteString(fmt.Sprintf("  %s = call i64 @nsoar_map_values_int_h(i8* %s, i64 %d, i64 %d)\n",
		result, cg.mapPtrOperand(inst.Map), valSize, elemSize))
	cg.vrTypes[inst.Result.ID] = "i64"
}

func (cg *Codegen) emitStructGet(inst *nir.StructGetInst) {
	result := cg.vrName(inst.Result)
	obj := cg.resolve(inst.Obj)
	if cg.isHandleVal(inst.Obj) {
		obj = cg.emitHandleToPtr(obj, "")
	}
	// 字段字节偏移（D378）：优先用编译期算好的前缀和（含 128 位字段时
	// 不再是 index*8）；未提供（-1）时回退旧行为。
	offset := inst.FieldIndex * 8
	if inst.FieldOffset > 0 {
		offset = int(inst.FieldOffset)
	}
	cg.output.WriteString(fmt.Sprintf("  %s.gep = getelementptr i8, i8* %s, i64 %d\n", result, obj, offset))

	// P2b-2：内联值结构体字段的读取结果是**字段地址**（指针 blob），
	// 不是 load 出来的指针；上层按值复制时走 clone/拷贝。
	if size, ok := cg.inlineFieldSize(inst.FieldType, inst.ObjType); ok && size > 0 {
		cg.output.WriteString(fmt.Sprintf("  %s = bitcast i8* %s.gep to i8*\n", result, result))
		cg.vrTypes[inst.Result.ID] = "i8*"
		return
	}

	// 根据字段类型确定 load 类型
	fieldLLType := cg.llvmType(inst.FieldType)
	if fieldLLType == "void" {
		fieldLLType = "i8*"
	}
	ptrType := fieldLLType + "*"
	cg.output.WriteString(fmt.Sprintf("  %s.bc = bitcast i8* %s.gep to %s\n", result, result, ptrType))
	cg.output.WriteString(fmt.Sprintf("  %s = load %s, %s %s.bc\n", result, fieldLLType, ptrType, result))
	cg.vrTypes[inst.Result.ID] = fieldLLType
}

func (cg *Codegen) emitStructSet(inst *nir.StructSetInst) {
	obj := cg.resolve(inst.Obj)
	if cg.isHandleVal(inst.Obj) {
		obj = cg.emitHandleToPtr(obj, "")
	}
	val := cg.resolve(inst.Val)
	// 字段字节偏移：唯一来源 FieldOffset（D378），非首字段漏填即报编译器 bug。
	if inst.FieldIndex > 0 && inst.FieldOffset == 0 {
		cg.unimplemented = append(cg.unimplemented,
			fmt.Sprintf("StructSetInst(%s.%s) 漏填 FieldOffset", inst.Field, inst.Field))
	}
	offset := int(inst.FieldOffset)
	tmp := cg.vrCount
	cg.vrCount++
	cg.output.WriteString(fmt.Sprintf("  %%tmp.%d.gep = getelementptr i8, i8* %s, i64 %d\n", tmp, obj, offset))

	// P2b-2：内联值结构体字段 = 把源 blob 按字节复制进字段本体。
	if size, ok := cg.inlineFieldSize(inst.FieldType, inst.ObjType); ok && size > 0 {
		if val == "0" {
			cg.ensureRuntimeDecl("void", "nsoar_memzero", "i8*, i64")
			cg.output.WriteString(fmt.Sprintf("  call void @nsoar_memzero(i8* %%tmp.%d.gep, i64 %d)\n", tmp, size))
			return
		}
		cg.ensureRuntimeDecl("void", "nsoar_mem_copy", "i8*, i8*, i64")
		cg.output.WriteString(fmt.Sprintf("  call void @nsoar_mem_copy(i8* %%tmp.%d.gep, i8* %s, i64 %d)\n", tmp, val, size))
		return
	}

	// 根据字段类型确定 store 类型
	fieldLLType := cg.llvmType(inst.FieldType)
	if fieldLLType == "void" {
		fieldLLType = "i8*"
	}
	// nil（NilLit → i64 常量 0）存入指针槽：改写为 LLVM null 常量
	// （`store i8* 0` 非法；结构体指针字段置空如 Node { left: nil }）
	if val == "0" && (fieldLLType == "i8*" || fieldLLType == "ptr") {
		val = "null"
	}
	ptrType := fieldLLType + "*"
	cg.output.WriteString(fmt.Sprintf("  %%tmp.%d.ptr = bitcast i8* %%tmp.%d.gep to %s\n", tmp, tmp, ptrType))
	cg.output.WriteString(fmt.Sprintf("  store %s %s, %s %%tmp.%d.ptr\n", fieldLLType, val, ptrType, tmp))
}

// --- 辅助函数 ---

func (cg *Codegen) vrName(vr *nir.VirtualRegister) string {
	if cg.stateful && cg.spill[vr.ID] {
		// 落槽的 VR 可能在不同状态块中重复定义（恢复路径重放指令），
		// 每次定义都取新的 SSA 名，真实值经帧槽传递。
		name := fmt.Sprintf("%%st.%d", cg.vrCount)
		cg.vrCount++
		cg.vrMap[vr.ID] = name
		return name
	}
	if name, ok := cg.vrMap[vr.ID]; ok {
		return name
	}
	name := fmt.Sprintf("%%tmp.%d", cg.vrCount)
	cg.vrCount++
	cg.vrMap[vr.ID] = name
	return name
}

func (cg *Codegen) resolve(val nir.Value) string {
	if val == nil {
		return "0"
	}
	switch v := val.(type) {
	case *nir.ConstInt:
		if v.BigVal != "" {
			return v.BigVal
		}
		return fmt.Sprintf("%d", v.Val)
	case *nir.ConstFloat:
		return llvmFPLit(v.Val)
	case *nir.ConstBool:
		if v.Val {
			return "1"
		}
		return "0"
	case *nir.ConstString:
		strLen := len(v.Val)
		strID := cg.addString(v.Val)
		// 按 ConstString **对象**缓存（非按字面量值）：
		// - 同一对象被多次发射（如拼接操作数 + 其释放点）→ 共享一个创建点，
		//   运行期是同一个 rc 引用，拼接与释放指向同一指针；
		// - 不同对象即使字面量相同（"a" + "a"）→ 各自独立创建 rc=1，
		//   各自释放，避免按值复用导致的重复释放。
		// 状态机模式：不能在块间复用已创建的 SSA 值（恢复块与首次执行块
		// 是两个基本块，复用会违反 dominance；且循环体内必须每次执行都
		// 重新创建，否则被 concat 消费的字面量第二次迭代即悬垂）。
		// 每个求值点创建独立对象；释放点创建的对象不同（泄漏方向，安全）。
		// 字符串字面量是**静态对象**：[rc=-1][len][bytes] 后接 NUL，程序期存活，
		// retain/release 对它空操作。取数据指针 = 对结构体常量字段 2 取地址
		// （纯 getelementptr，无分配、无调用）。同一字面量值全局只生成一个对象，
		// 可在所有函数/块/迭代中复用——这消除了「热循环里每次求值都 malloc +
		// 释放」的 17 倍开销（D216）。SSA 层面每次使用都重新发一条 gep 指令
		// （满足 dominance），但 gep 本身零成本，LLVM 会合并。
		nsrTmp := fmt.Sprintf("%%strlit.%d.%d", strID, cg.tmpCount)
		cg.tmpCount++
		cg.output.WriteString(fmt.Sprintf(
			"  %s = getelementptr { i64, i64, [%d x i8] }, { i64, i64, [%d x i8] }* @.strlit.%d, i32 0, i32 2, i32 0\n",
			nsrTmp, strLen+1, strLen+1, strID))
		_ = v
		return nsrTmp
	case *nir.ConstCString:
		// 原始 C 字符串：直接取全局常量地址，不经过 nsoar_string_new（只读元数据，如释放描述串）
		strLen := len(v.Val)
		strID := cg.addString(v.Val)
		tmp := fmt.Sprintf("%%cstr.%d", cg.tmpCount)
		cg.tmpCount++
		cg.output.WriteString(fmt.Sprintf("  %s = getelementptr [%d x i8], [%d x i8]* @.str.%d, i32 0, i32 0\n",
			tmp, strLen+1, strLen+1, strID))
		return tmp
	case *nir.ConstDesc:
		// 未静态展开的结构化描述：空 C 串（运行时 clone 恒等）。
		tmp := fmt.Sprintf("%%cstr.%d", cg.tmpCount)
		cg.tmpCount++
		cg.output.WriteString(fmt.Sprintf("  %s = getelementptr [1 x i8], [1 x i8]* @.str.%d, i32 0, i32 0\n",
			tmp, cg.addString("")))
		return tmp
	case *nir.VarRef:
		return fmt.Sprintf("%%%s", v.Name)
	case *nir.FunctionRef:
		// 函数引用必须与函数定义使用同一 LLVM 符号名（包限定名/泛型名
		// 中的 . < > , 由 mapFuncName 归一化）。
		return fmt.Sprintf("@%s", cg.mapFuncName(v.Name))
	case *nir.VirtualRegister:
		if cg.stateful && cg.spill[v.ID] {
			if loaded, ok := cg.loadVRState(v); ok {
				return loaded
			}
		}
		return cg.vrName(v)
	default:
		return val.String()
	}
}

func (cg *Codegen) addString(value string) int {
	for _, s := range cg.strings {
		if s.Value == value {
			return s.ID
		}
	}
	id := len(cg.strings)
	cg.strings = append(cg.strings, nir.StringConst{ID: id, Value: value})
	return id
}

func (cg *Codegen) emitStringConstants() {
	if len(cg.strings) == 0 {
		return
	}
	cg.output.WriteString("\n; 字符串常量\n")
	for _, s := range cg.strings {
		escaped := escapeStringForLLVM(s.Value)
		cg.output.WriteString(fmt.Sprintf("@.str.%d = private unnamed_addr constant [%d x i8] c\"%s\\00\", align 1\n",
			s.ID, len(s.Value)+1, escaped))
		// 静态字符串对象：[rc = -1][len][bytes]\0。
		// rc = -1 是「编译期常量、程序期存活」哨兵（retain/release 对它空操作），
		// 于是字面量求值不再 malloc/free —— 循环里反复求值时实测快 17 倍（D216）。
		// i64 与 i8 数组无法打包成一个 i8 常量，故用结构体常量：
		// 取数据指针 = 对字段 2（[N x i8]）取地址。
		cg.output.WriteString(fmt.Sprintf(
			"@.strlit.%d = private constant { i64, i64, [%d x i8] } { i64 -1, i64 %d, [%d x i8] c\"%s\\00\" }, align 8\n",
			s.ID, len(s.Value)+1, len(s.Value), len(s.Value)+1, escaped))
	}
}

// mapFuncName 将 Nsoar 函数名映射到 LLVM IR 函数名
// isRuntimeFunc 判断是否是运行时函数
// 运行时函数以 nsoar_ 开头，由运行时库提供实现
func isRuntimeFunc(name string) bool {
	return len(name) > 6 && name[:6] == "nsoar_"
}

// isNarrowIntLLVM 判断 LLVM 类型串是否是窄于 i64 的整数（i8/i16/i32）。
// 运行时调用点的实参必须显式扩展到 i64（见 emitCall 的说明）。
func isNarrowIntLLVM(t string) bool {
	switch t {
	case "i8", "i16", "i32":
		return true
	}
	return false
}

// cg.alreadyEmited 已经被 emitFunction 声明的函数集合

// isAlreadyDeclared 判断是否已经被 emitFunction 声明
func (cg *Codegen) isAlreadyDeclared(name string) bool {
	return cg.alreadyEmited[name]
}

// markAsDeclared 标记函数已被声明
func (cg *Codegen) markAsDeclared(name string) {
	cg.alreadyEmited[name] = true
}

// cg.linkNames 记录「Nsoar 函数名 → 显式链接符号名」（linkname 函数）。

// mapFuncName 把 Nsoar 函数名映射到 LLVM 符号名；linkname 命中时直接用其值。
func (cg *Codegen) mapFuncName(name string) string {
	if sym, ok := cg.linkNames[name]; ok {
		return sym
	}
	return mapFuncNameDefault(name)
}

func mapFuncNameDefault(name string) string {
	// 包限定的 intrinsic 函数：pkg.__xxx → nsoar_xxx
	// 例如 fmt.__print → nsoar_print
	if idx := strings.LastIndex(name, ".__"); idx >= 0 {
		unqualified := name[idx+3:] // 跳过 ".__"
		return "nsoar_" + unqualified
	}
	// 非包限定的 intrinsic 函数：__xxx → nsoar_xxx
	if strings.HasPrefix(name, "__") {
		return "nsoar_" + name[2:]
	}
	// 普通函数：包限定名中的 . 替换为 _
	// 例如 fmt.Println → fmt_Println
	// 泛型函数：Result<int>.ok → Result_int_ok
	result := strings.ReplaceAll(name, ".", "_")
	result = strings.ReplaceAll(result, "<", "_")
	result = strings.ReplaceAll(result, ">", "")
	result = strings.ReplaceAll(result, ",", "_")
	return result
}

// llvmFPLit 把 float64 格式化成 LLVM 浮点常量字面量。
//
// 统一使用 **十六进制双精度字面量** `0xXXXXXXXXXXXXXXXX`（16 位 = 位模式）：
//
//   - 精确：十进制经 `%.17g` 往返后再解析有双重舍入风险，十六进制是位精确；
//   - 无格式歧义：LLVM 的十进制浮点常量**不接受带符号指数**（`e+06`/`e-08`
//     都是语法错误），而 Go 的 `%g` 在 |v| < 1e-4 或 >= 1e6 时必然输出带符号
//     指数——此前补 `.0` 的写法对 `1e-7` 生成 `9.9999999999999995e-08`，
//     clang 直接报错；
//   - 覆盖全部特殊值：负零、NaN、±Inf、次正规数都由位模式原样表达。
//
// 十六进制浮点常量在 LLVM IR 中是合法的浮点常量（与十进制常量同一语法位置），
// 且不依赖目标平台浮点环境。仅供 float 常量使用；整数常量不走这里。
func llvmFPLit(v float64) string {
	return fmt.Sprintf("0x%016X", math.Float64bits(v))
}

func escapeStringForLLVM(s string) string {
	var result strings.Builder
	// 按 UTF-8 字节遍历，确保中文等多字节字符正确编码
	for i := 0; i < len(s); i++ {
		b := s[i]
		switch b {
		case '\n':
			result.WriteString("\\0A")
		case '\t':
			result.WriteString("\\09")
		case '\r':
			result.WriteString("\\0D")
		case '\\':
			result.WriteString("\\5C")
		case '"':
			result.WriteString("\\22")
		default:
			if b >= 32 && b < 127 {
				result.WriteByte(b)
			} else {
				result.WriteString(fmt.Sprintf("\\%02X", b))
			}
		}
	}
	return result.String()
}
