package nirlower

import (
	"Nsoar/core"
	"Nsoar/nir"
	"strconv"
	"strings"
)

// ============================================================================
// 降级：NIR3 → Core NIR
// 将高级语义指令（arr/map/struct/str）展开为核心指令
// ============================================================================

// Lower 将 NIR3 降级为核心 NIR
func Lower(module *nir.Module) *nir.Module {
	// 找到模块中最大的 VR ID，避免冲突
	maxVRID := 0
	for _, fn := range module.Functions {
		for _, block := range fn.Blocks {
			for _, inst := range block.Instrs {
				for _, def := range inst.Defs() {
					if vr, ok := def.(*nir.VirtualRegister); ok && vr.ID >= maxVRID {
						maxVRID = vr.ID + 1
					}
				}
			}
			if block.Terminator != nil {
				for _, def := range block.Terminator.Defs() {
					if vr, ok := def.(*nir.VirtualRegister); ok && vr.ID >= maxVRID {
						maxVRID = vr.ID + 1
					}
				}
			}
		}
	}

	lowerer := &lowerer{module: module, vrCounter: maxVRID, dropperFuncs: module.DropperFuncs, clonerFuncs: module.ClonerFuncs}
	// P2b-2c：内联变量槽（ValDecl.InlineSlot）→ 逐函数名字集合。
	// Drop/CancelDrop 的槽级函数必须按 inline 语义生成（不是指针语义）。
	lowerer.collectInlineVars()
	// S2-B：先为数组析构生成编译期函数（在降级之前，生成函数本身也会被降级）。
	lowerer.generateArrayDropFuncs()
	// S2-E2：克隆调用点改写为生成函数（同一套 desc 解析器）。
	lowerer.generateCloneFuncs()
	// S2-E3：携带 desc 的运行时调用点改写为编译期生成的函数指针。
	lowerer.generateValueFuncs()
	lowerer.lower()
	// 降级本身也会展开 DropInst（可能产生新的调用）：最终不变量必须在
	// 全部指令定稿后检查——运行时不得再有任何 desc 解释入口。
	lowerer.assertNoDescDispatch()
	return module
}

// lowerer 降级器
type lowerer struct {
	module    *nir.Module
	vrCounter int
	// derefVRs 当前函数内「值已是数据段指针」的 VR 集合（ArrDerefInst 结果，
	// 见 lowerFunction）。这些 VR 参与的数组访问走 i8* 路径，不再解析句柄。
	derefVRs map[int]bool
	// inlineVars 当前函数内**槽即本体**的局部变量名（ValDecl.InlineSlot）。
	inlineVars map[string]bool
	// inlineByFn 全模块的内联变量名集合（generateValueFuncs 规划取消清理时
	// 需要按所属函数查）。
	inlineByFn map[*nir.Function]map[string]bool
	// arrayDrops 数组析构函数（节点序列化 → 函数名；空串 = 无需释放）。
	arrayDrops map[string]string
	// enumDrops 枚举本体析构函数（序列化 → 函数名）。
	enumDrops map[string]string
	// structDrops 结构体本体析构函数（序列化 desc → 函数名）。
	structDrops map[string]string
	// mapDrops Map 析构规划（desc+table → 遍历回调名；空串 = 无需释放）。
	mapDrops map[string]string
	// mapCbs Map 遍历回调去重（键种类|值序列化 → 函数名）。
	mapCbs map[string]string
	// userDrops 用户析构包装函数（用户 drop 函数名 → 判空包装函数名）。
	userDrops map[string]string
	// fragDrops 递归类型表片段析构函数（表+片段序号 → 函数名；空串 = 不可展开）。
	// 片段函数先占名后生成，自引用字段直接调用这个名字（互递归同理）。
	fragDrops map[string]string
	// --- 「只释放字段、不回收本体」的析构变体（对应 nsoar_release_desc）---
	//
	// 为什么必须有独立一套：`nsoar_drop_desc`（连本体一起回收）与
	// `nsoar_release_desc`（只释放堆字段、保留本体）是**两种不同语义**，
	// S2-E3 运行时去 desc 时把它们合并成了同一个 valdrop_*，而 valdrop_*
	// 委托的 structdrop_* 末尾带 `nsoar_free_body`。
	//
	// release 语义的受体永远是「本体不归自己所有」的位置：栈上的内联值结构体、
	// **arena/静态区数组的元素槽**、只读形参的字段视图。这些位置的本体可能与
	// 宿主同处一个大块分配里，`nsoar_free_body` 内部只做
	// `regionPtrToHandle(staticRegion(), p)` 判「p 落在静态 region 内」——
	// 数组元素槽正好落在静态 region 的数据段里，于是被判成独立对象，
	// 把**块中间地址**（p-24 处是任意元素字节）当 size-class 块压回空闲链。
	// 之后 `allocStaticZeroed` 取到该腐坏块 → `handleToPtr` 得 null →
	// `memZero(null, n)` 段错误（实测 `stdlib/03_collections_generic`、
	// 最小用例：`fn work(mut arr []S2) { arr[1] = S2{...} }` 且 S2 含 string 字段）。
	//
	// 因此 release 路径必须走**不带本体回收**的生成函数。子字段仍用完整析构
	// （子字段本体是独立分配，该回收）——只有**根**这一层不回收本体。
	structRels map[string]string
	enumRels   map[string]string
	fragRels   map[string]string
	// --- S2-E2 克隆编译期化（见 clonefunc.go）---
	arrayClones  map[string]string
	structClones map[string]string
	enumClones   map[string]string
	mapClones    map[string]string
	mapCloneCbs  map[string]string
	userClones   map[string]string
	fragClones   map[string]string
	// inlineCopies 内联值结构体字段复制函数（序列化 desc → 函数名，P2b-2）。
	inlineCopies map[string]string
	// --- S2-E3 运行时去 desc（槽级原语，见 valfunc.go）---
	slotDrops  map[string]string
	slotClones map[string]string
	valDrops   map[string]string
	// dropperFuncs 用户析构 ID（FNV-1a 十六进制）→ 函数名（模块级，供 desc
	// 里的 'D' token 直接变成调用）。
	dropperFuncs map[string]string
	// clonerFuncs 用户克隆 ID → 函数名（'D' token 的 cloneID，S2-E2 克隆用）。
	clonerFuncs map[string]string
}

// descTables 组装解析期需要的函数表。
func (l *lowerer) descTables() descTables {
	return descTables{droppers: l.dropperFuncs, cloners: l.clonerFuncs}
}

// isDerefResult 判断该值是否已是数据段指针（direct_load 提升的产物）。
func (l *lowerer) isDerefResult(v nir.Value) bool {
	vr, ok := v.(*nir.VirtualRegister)
	return ok && l.derefVRs[vr.ID]
}

// nextVRID 生成新的虚拟寄存器 ID
func (l *lowerer) nextVRID() int {
	id := l.vrCounter
	l.vrCounter++
	return id
}

// collectInlineVars 扫描全模块 ValDecl，记录每个函数的「槽即本体」变量名。
func (l *lowerer) collectInlineVars() {
	l.inlineByFn = make(map[*nir.Function]map[string]bool, len(l.module.Functions))
	for _, fn := range l.module.Functions {
		var set map[string]bool
		for _, b := range fn.Blocks {
			for _, inst := range b.Instrs {
				if d, ok := inst.(*nir.ValDeclInst); ok && d.InlineSlot {
					if set == nil {
						set = make(map[string]bool)
					}
					set[d.Name] = true
				}
			}
		}
		if set != nil {
			l.inlineByFn[fn] = set
		}
	}
}

// lower 执行降级
func (l *lowerer) lower() {
	// P2b-2：先为所有可内联值结构体生成字段复制函数（数组元素/Map 值写入用）。
	l.generateInlineCopyFuncs()
	for _, fn := range l.module.Functions {
		l.lowerFunction(fn)
	}
}

// lowerFunction 降级单个函数
func (l *lowerer) lowerFunction(fn *nir.Function) {
	// 当前函数的内联变量集合（见 collectInlineVars）。
	l.inlineVars = l.inlineByFn[fn]
	if l.inlineVars == nil {
		l.inlineVars = map[string]bool{}
	}
	// 收集 direct_load 已提升的句柄解析结果（ArrDerefInst 的 Result）。
	// 这些 VR 的值**已经是数据段指针 i8***，因此引用它们的 ArrGet/ArrSet
	// 不能再走句柄路径（否则会拿指针位模式当句柄去查表，必然崩溃）。
	//
	// 必须整函数预扫描：ArrDerefInst 在 preheader（前面的块），
	// 而使用点在循环体（后面的块），逐块处理时看不到。
	l.derefVRs = make(map[int]bool)
	for _, block := range fn.Blocks {
		for _, inst := range block.Instrs {
			if d, ok := inst.(*nir.ArrDerefInst); ok && d.Result != nil {
				l.derefVRs[d.Result.ID] = true
			}
			// direct_load ABI 的只读数组形参：`%v = val_ref %<name>__dp`，
			// Typ 是 i8* —— 值本身就是数据段指针，走 i8* 版运行时函数。
			if vr, ok := inst.(*nir.ValRefInst); ok && vr.Result != nil && vr.Typ == "i8*" &&
				strings.HasSuffix(vr.Name, "__dp") {
				l.derefVRs[vr.Result.ID] = true
			}
		}
	}
	for _, block := range fn.Blocks {
		l.lowerBlock(block)
	}
	l.derefVRs = nil
}

// lowerBlock 降级单个基本块
func (l *lowerer) lowerBlock(block *nir.BasicBlock) {
	var newInstrs []nir.Instruction

	for _, inst := range block.Instrs {
		lowered := l.lowerInstruction(inst)
		// 行号传播：降级产生的新指令继承源指令的行号
		if line := l.module.GetLine(inst); line > 0 {
			for _, ni := range lowered {
				if l.module.GetLine(ni) == 0 {
					l.module.ForceLine(ni, line)
				}
			}
		}
		newInstrs = append(newInstrs, lowered...)
	}

	block.Instrs = newInstrs
}

// lowerInstruction 降级单个指令
func (l *lowerer) lowerInstruction(inst nir.Instruction) []nir.Instruction {
	switch i := inst.(type) {
	// 高级语义指令 → 展开为核心指令
	case *nir.ArrNewInst:
		return l.lowerArrNew(i)
	case *nir.ArrGetInst:
		return l.lowerArrGet(i)
	case *nir.ArrSetInst:
		return l.lowerArrSet(i)
	case *nir.ArrLenInst:
		return l.lowerArrLen(i)
	case *nir.ArrDerefInst:
		// arr.deref → call nsoar_array_data_h(句柄)：MAL direct_load 的
		// 显式形态。pass 已把它放在循环 preheader，循环体复用其结果。
		//
		// 必须用 `nsoar_array_data_h` 而不是 `nsoar_handle_to_ptr`：句柄
		// 现在指向稳定的身份单元，数据地址存在单元里；后者会返回单元
		// 自身的地址，把身份单元当元素区读（实测求和结果变成指针值）。
		return []nir.Instruction{
			&nir.CallInst{
				Result:  i.Result,
				Func:    "nsoar_array_data_h",
				Args:    []nir.Value{i.Arr},
				RetType: "i8*",
			},
		}
	case *nir.MapNewInst:
		return l.lowerMapNew(i)
	case *nir.MapGetInst:
		return l.lowerMapGet(i)
	case *nir.MapSetInst:
		return l.lowerMapSet(i)
	case *nir.StructNewInst:
		return l.lowerStructNew(i)
	case *nir.StructSetInst:
		return l.lowerStructSet(i)
	case *nir.StrNewInst:
		return l.lowerStrNew(i)
	case *nir.StrConcatInst:
		return l.lowerStrConcat(i)
	case *nir.StrLenInst:
		return l.lowerStrLen(i)
	case *nir.DropInst:
		return l.lowerDrop(i)
	case *nir.InlineCopyInst:
		return l.lowerInlineCopy(i)
	default:
		// 核心指令保持不变
		return []nir.Instruction{inst}
	}
}

// --- 数组降级 ---

func (l *lowerer) lowerArrNew(inst *nir.ArrNewInst) []nir.Instruction {
	// arr.new → call nsoar_array_arena_h(elem_size, count)（Arena=true，作用域 arena）
	//        或 call nsoar_array_new_h(elem_size, count)（堆分配）
	// Arena 标志必须贯穿降级——漏掉会导致 arena 数组被降级为堆分配，
	// 而 push/drop 仍按 arena 语义处理 → 堆损坏（ft.nsr 暴露的真实 bug）。
	//
	// elem_size 必须按**真实元素槽宽**传（D378）：128 位元素占 16 字节。
	// 历史上写死 8，`[]i128` 的元素只占半个槽 → 读取时高 64 位丢失。
	//
	// MAL 句柄编码（阶段 3b）：数组对象身份是句柄（i64，数据段 slot）。
	fn := "nsoar_array_new_h"
	if inst.RegionID > 0 {
		fn = "nsoar_array_arena_h"
	}
	return []nir.Instruction{
		&nir.CallInst{
			Result:  inst.Result,
			Func:    fn,
			Args:    []nir.Value{&nir.ConstInt{Val: l.module.ElemStorageSize(inst.ElemType)}, inst.Size},
			RetType: "i64",
		},
	}
}

// lowerArrGet 降级数组读取。
//
// RawArr（闭包对象等裸数组布局）与 direct_load 提升后的句柄解析结果
// 都已经是数据段指针 i8*，走旧版 nsoar_array_get；其余是 MAL 句柄 i64，
// 走句柄版（内部 deref）。
func (l *lowerer) lowerArrGet(inst *nir.ArrGetInst) []nir.Instruction {
	elemSize := l.module.ElemStorageSize(inst.ElemType)
	// RawArr（闭包对象等裸数组布局）固定按一字槽访问，不参与值内联。
	inlineElem := !inst.RawArr && l.isInlineValueType(inst.ElemType)
	if inst.RawArr {
		elemSize = 8
	}
	// RawArr 或 direct_load 结果：走旧版 i8* 函数。
	if inst.RawArr || l.isDerefResult(inst.Arr) {
		call := &nir.CallInst{
			Func:         "nsoar_array_get",
			Args:         []nir.Value{inst.Arr, inst.Index, &nir.ConstInt{Val: elemSize}},
			RetType:      "i8*",
			BoundsProven: inst.BoundsProven,
			NullProven:   inst.NullProven,
		}
		if inlineElem {
			call.Result = inst.Result
			return []nir.Instruction{call}
		}
		elemPtr := nir.NewVR(l.nextVRID())
		call.Result = elemPtr
		loadType := "i8*"
		if inst.ElemType != "" {
			loadType = inst.ElemType
		}
		return []nir.Instruction{
			call,
			&nir.LoadInst{Result: inst.Result, Typ: loadType, Ptr: elemPtr},
		}
	}
	// arr.get → elem_ptr = call nsoar_array_get_h(句柄, index, elem_size)
	//         → result = load elem_ptr（内联值结构体元素则直接返回地址）
	call := &nir.CallInst{
		Func:         "nsoar_array_get_h",
		Args:         []nir.Value{inst.Arr, inst.Index, &nir.ConstInt{Val: elemSize}},
		RetType:      "i8*",
		BoundsProven: inst.BoundsProven,
		NullProven:   inst.NullProven,
		HoistArrLoad: inst.HoistArrLoad,
	}
	if inlineElem {
		call.Result = inst.Result
		return []nir.Instruction{call}
	}
	elemPtr := nir.NewVR(l.nextVRID())
	call.Result = elemPtr
	loadType := "i8*"
	if inst.ElemType != "" {
		loadType = inst.ElemType
	}
	return []nir.Instruction{
		call,
		&nir.LoadInst{Result: inst.Result, Typ: loadType, Ptr: elemPtr},
	}
}

func (l *lowerer) lowerArrSet(inst *nir.ArrSetInst) []nir.Instruction {
	elemType := inst.ElemType
	if elemType == "" {
		elemType = "i64"
	}
	elemSize := l.module.ElemStorageSize(elemType)
	raw := inst.RawArr || l.isDerefResult(inst.Arr)
	funcName := "nsoar_array_set_h"
	if raw {
		funcName = "nsoar_array_set"
	}

	// P2b-2：内联值结构体元素 → 临时槽 + 字段级复制（ARC 感知）。
	// RawArr（闭包对象等裸数组）固定一字槽，不内联。
	if !raw && l.isInlineValueType(elemType) {
		slot := nir.NewVR(l.nextVRID())
		out := []nir.Instruction{
			&nir.StackAllocInst{Result: slot, Size: elemSize},
		}
		if ci, ok := inst.Val.(*nir.ConstInt); ok && ci.Val == 0 {
			out = append(out, &nir.CallInst{Func: "nsoar_memzero",
				Args: []nir.Value{slot, &nir.ConstInt{Val: elemSize}}, RetType: "void"})
		} else if fn := l.module.InlineCopyFuncs[elemType]; fn != "" {
			out = append(out, &nir.CallInst{Func: fn, Args: []nir.Value{slot, inst.Val}, RetType: "void"})
		} else {
			return []nir.Instruction{inst}
		}
		out = append(out, &nir.CallInst{
			Func:         funcName,
			Args:         []nir.Value{inst.Arr, inst.Index, slot, &nir.ConstInt{Val: elemSize}},
			RetType:      "void",
			BoundsProven: inst.BoundsProven,
			NullProven:   inst.NullProven,
		})
		return out
	}

	slotBytes := nir.SlotBytes(elemType)
	if slotBytes < 8 {
		slotBytes = 8
	}
	valPtr := nir.NewVR(l.nextVRID())
	if raw {
		return []nir.Instruction{
			&nir.AllocaInst{Result: valPtr, Typ: slotIntType(slotBytes)},
			&nir.StoreInst{Val: inst.Val, Ptr: valPtr},
			&nir.CallInst{
				Func:         "nsoar_array_set",
				Args:         []nir.Value{inst.Arr, inst.Index, valPtr, &nir.ConstInt{Val: nir.ElemBytes(elemType)}},
				RetType:      "void",
				BoundsProven: inst.BoundsProven,
				NullProven:   inst.NullProven,
			},
		}
	}
	bytePtr := nir.NewVR(l.nextVRID())
	return []nir.Instruction{
		&nir.AllocaInst{Result: valPtr, Typ: slotIntType(slotBytes)},
		&nir.StoreInst{Val: inst.Val, Ptr: valPtr},
		&nir.BitcastInst{Result: bytePtr, Val: valPtr, From: "", To: "i8*"},
		&nir.CallInst{
			Func:         "nsoar_array_set_h",
			Args:         []nir.Value{inst.Arr, inst.Index, bytePtr, &nir.ConstInt{Val: nir.ElemBytes(elemType)}},
			RetType:      "void",
			BoundsProven: inst.BoundsProven,
			NullProven:   inst.NullProven,
		},
	}
}

// lowerInlineCopy 把 NIR1 的值结构体字段级复制展开为预生成的复制函数调用
// （generateInlineCopyFuncs 在 lower 入口按同一 ValueSizes 表生成）。
func (l *lowerer) lowerInlineCopy(inst *nir.InlineCopyInst) []nir.Instruction {
	fn := ""
	if l.module != nil && l.module.InlineCopyFuncs != nil {
		fn = l.module.InlineCopyFuncs[inst.Type]
	}
	if fn == "" {
		// 类型进入 ValueSizes 就必有复制函数；缺失说明调用方与布局表不一致，
		// 属于编译器内部错误，不能静默按字节复制（会丢 ARC retain）。
		panic("lower: InlineCopyInst 缺少字段复制函数: " + inst.Type)
	}
	return []nir.Instruction{
		&nir.CallInst{Func: fn, Args: []nir.Value{inst.Result, inst.Src}, RetType: "void"},
	}
}

// slotIntType 返回与槽字节数等宽的 NIR 整型名（供 AllocaInst.Typ 使用，
// 与 codegen 的 bitcastIntOf 对应）。
func slotIntType(bytes int64) string {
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

func (l *lowerer) lowerArrLen(inst *nir.ArrLenInst) []nir.Instruction {
	// direct_load 结果已是数据段指针：走 i8* 版
	if l.isDerefResult(inst.Arr) {
		return []nir.Instruction{
			&nir.CallInst{
				Result:     inst.Result,
				Func:       "nsoar_array_len",
				Args:       []nir.Value{inst.Arr},
				RetType:    "i64",
				NullProven: inst.NullProven,
			},
		}
	}
	// arr.len → call nsoar_array_len_h(句柄)
	return []nir.Instruction{
		&nir.CallInst{
			Result:     inst.Result,
			Func:       "nsoar_array_len_h",
			Args:       []nir.Value{inst.Arr},
			RetType:    "i64",
			NullProven: inst.NullProven,
		},
	}
}

// --- Map 降级 ---

func (l *lowerer) lowerMapNew(inst *nir.MapNewInst) []nir.Instruction {
	// map.new → call nsoar_map_new()
	//
	// 控制块不存键类型：键类型是编译期信息，每处 get/set 由编译器选好
	// 专用入口（`_s` / `_i`），运行期不需要判断。
	return []nir.Instruction{
		&nir.CallInst{
			Result:  inst.Result,
			Func:    "nsoar_map_new",
			Args:    nil,
			RetType: "i64",
		},
	}
}

func (l *lowerer) lowerMapGet(inst *nir.MapGetInst) []nir.Instruction {
	// map.get → 运行期取「值」（一字槽）或「值槽地址」（128 位宽值）。
	//
	// 一字类型：运行时返回值本身（机器字/指针），这里按静态类型还原
	//   （浮点 bitcast、窄整数 trunc、bool 判非零）。
	// 128 位类型：运行时返回值槽地址，这里 load i128；未命中（空指针）
	//   返回零值。见 D378。
	getFn := "nsoar_map_get" + nir.MapEntrySuffix(inst.KeyType)
	valType := inst.ValType
	if valType == "" {
		valType = "i64"
	}
	valSize := nir.SlotBytes(valType)

	// ---- 内联值结构体：运行时返回节点值槽地址（未命中是零值块），
	// 调用方直接把它当本体指针使用（字段访问 / 上层值复制）。 ----
	if l.isInlineValueType(valType) {
		valSize = l.module.TypeStorageSize(valType)
		slotFn := "nsoar_map_get_slot" + nir.MapEntrySuffix(inst.KeyType)
		return []nir.Instruction{
			&nir.CallInst{Result: inst.Result, Func: slotFn,
				Args:    []nir.Value{inst.Map, inst.Key, &nir.ConstInt{Val: valSize}},
				RetType: "i8*"},
		}
	}

	// ---- 128 位宽值：运行时返回值槽地址（未命中是静态零值槽），load 即可 ----
	if nir.IsWideSlot(valType) {
		// mapEntrySuffix: "_s" → "ws" / "_i" → "wi"
		wideFn := "nsoar_map_get_wi"
		switch nir.MapEntrySuffix(inst.KeyType) {
		case "_s":
			wideFn = "nsoar_map_get_ws"
		case "_i":
			wideFn = "nsoar_map_get_wi"
		default:
			wideFn = "nsoar_map_get_wi"
		}
		addr := nir.NewVR(l.nextVRID())
		return []nir.Instruction{
			&nir.CallInst{Result: addr, Func: wideFn,
				Args:    []nir.Value{inst.Map, inst.Key, &nir.ConstInt{Val: valSize}},
				RetType: "i8*"},
			&nir.LoadInst{Result: inst.Result, Typ: valType, Ptr: addr},
		}
	}

	raw := nir.NewVR(l.nextVRID())
	out := []nir.Instruction{
		&nir.CallInst{
			Result:  raw,
			Func:    getFn,
			Args:    []nir.Value{inst.Map, inst.Key, &nir.ConstInt{Val: valSize}},
			RetType: "i8*",
		},
	}
	switch valType {
	case "f64":
		fw := nir.NewVR(l.nextVRID())
		out = append(out, &nir.PtrToIntInst{Result: fw, Ptr: raw, Typ: "i64"})
		out = append(out, &nir.BitcastInst{Result: inst.Result, Val: fw, From: "i64", To: "f64"})
	case "f32":
		fw := nir.NewVR(l.nextVRID())
		ft := nir.NewVR(l.nextVRID())
		out = append(out, &nir.PtrToIntInst{Result: fw, Ptr: raw, Typ: "i64"})
		out = append(out, &nir.TruncInst{Result: ft, Val: fw, To: "i32"})
		out = append(out, &nir.BitcastInst{Result: inst.Result, Val: ft, From: "i32", To: "f32"})
	case "i1", "bool":
		wide := nir.NewVR(l.nextVRID())
		out = append(out, &nir.PtrToIntInst{Result: wide, Ptr: raw, Typ: "i64"})
		out = append(out, &nir.ICmpInst{Result: inst.Result, Cond: "ne", LHS: wide,
			RHS: &nir.ConstInt{Val: 0}, Typ: "i64"})
	case "i64", "isize", "usize":
		out = append(out, &nir.PtrToIntInst{Result: inst.Result, Ptr: raw, Typ: "i64"})
	case "i8", "i16", "i32", "u8", "u16", "u32":
		wide := nir.NewVR(l.nextVRID())
		out = append(out, &nir.PtrToIntInst{Result: wide, Ptr: raw, Typ: "i64"})
		out = append(out, &nir.TruncInst{Result: inst.Result, Val: wide, To: valType})
	default:
		// MAL 句柄编码：数组与 Map 的值槽都存**句柄 i64**（位模式经
		// i8* 返回），需 ptrtoint 还原为 i64；字符串/结构体等仍按 i8* 原样。
		//
		// `nsoar_map_get_*` 的运行时形参/返回值都是 i8*（值本体或句柄
		// 位模式）。若值类型是句柄但 ABI 层已按 i64 处理（Map 走
		// MapTypeToLLVM → i64），这里再 ptrtoint 会生成
		// `ptrtoint i64 ... to i64` 非法 IR。用 CallInst 的 RetType 区分：
		// 必须先按 i8* 调用，再 ptrtoint。
		if isArrayNIRTypeForLower(valType) || strings.HasPrefix(valType, "map[") || valType == "map" ||
			l.module.IsHandleType(valType) {
			return []nir.Instruction{
				&nir.CallInst{Result: raw, Func: getFn,
					Args:    []nir.Value{inst.Map, inst.Key, &nir.ConstInt{Val: valSize}},
					RetType: "i8*"},
				&nir.PtrToIntInst{Result: inst.Result, Ptr: raw, Typ: "i64"},
			}
		}
		// 指针型：原样返回（把 Result 重定向到 raw）
		return []nir.Instruction{
			&nir.CallInst{Result: inst.Result, Func: getFn,
				Args:    []nir.Value{inst.Map, inst.Key, &nir.ConstInt{Val: valSize}},
				RetType: "i8*"},
		}
	}
	return out
}

// isArrayNIRTypeForLower 判断 NIR 类型串是否数组（含定长 [N]T）。
// lowerer 无 translator 上下文，用纯字符串判断。
func isArrayNIRTypeForLower(t string) bool {
	return strings.HasPrefix(t, "[]") || (len(t) > 0 && t[0] == '[')
}

func (l *lowerer) lowerMapSet(inst *nir.MapSetInst) []nir.Instruction {
	// map.set → 值存入临时槽 → call nsoar_map_set(map, key, &val, valSize)
	//
	// 运行时按 valSize 字节把值拷进节点值槽（D378）。值先落到栈临时槽，
	// 传地址过去——这样 128 位值能整块拷贝，运行期不关心值有多宽。
	valType := inst.ValType
	if valType == "" {
		valType = "i64"
	}
	if sz, ok := l.module.InlineValueSize(valType); ok {
		// P2b-2b：内联值结构体 → 字段级复制到临时本体（ARC retain），
		// 运行时再按 sz 字节拷入节点值槽。源对象仍归原所有者，不转移。
		slot := nir.NewVR(l.nextVRID())
		out := []nir.Instruction{
			&nir.StackAllocInst{Result: slot, Size: sz},
		}
		if ci, isZero := inst.Val.(*nir.ConstInt); isZero && ci.Val == 0 {
			out = append(out, &nir.CallInst{Func: "nsoar_memzero",
				Args: []nir.Value{slot, &nir.ConstInt{Val: sz}}, RetType: "void"})
		} else if fn := l.module.InlineCopyFuncs[valType]; fn != "" {
			out = append(out, &nir.CallInst{Func: fn,
				Args: []nir.Value{slot, inst.Val}, RetType: "void"})
		} else {
			panic("lower: Map 值内联缺少字段复制函数: " + valType)
		}
		out = append(out, &nir.CallInst{
			Func:    "nsoar_map_set" + nir.MapEntrySuffix(inst.KeyType),
			Args:    []nir.Value{inst.Map, inst.Key, slot, &nir.ConstInt{Val: sz}},
			RetType: "void",
		})
		return out
	}
	valSize := nir.SlotBytes(valType)
	slotBytes := valSize
	if slotBytes < 8 {
		slotBytes = 8
	}
	valPtr := nir.NewVR(l.nextVRID())
	bytePtr := nir.NewVR(l.nextVRID())
	// 同 emitMapSetDesc：窄整数/bool 必须写满 8 字节槽。直接 store i1/i8
	// 只写低字节，其余字节是栈垃圾 → Map 读回 false 变 true。
	// StoreInst.Typ 声明目标宽度，codegen 负责按需 zext。
	storeTyp := ""
	switch nir.MapTypeToLLVM(valType) {
	case "i1", "i8", "i16", "i32":
		storeTyp = "i64"
	}
	// 大整数字面量（BigVal）是 i128 常量；单字槽必须按 i64 落槽，
	// 否则 store i128 越界写相邻栈槽（arm64 上覆盖保存的 x30）。
	if ci, ok := inst.Val.(*nir.ConstInt); ok && ci.BigVal != "" && slotBytes == 8 {
		storeTyp = "i64"
	}
	return []nir.Instruction{
		&nir.AllocaInst{Result: valPtr, Typ: slotIntType(slotBytes)},
		&nir.StoreInst{Val: inst.Val, Ptr: valPtr, Typ: storeTyp},
		// 运行时形参是 i8*：bitcast 类型化指针过去
		&nir.BitcastInst{Result: bytePtr, Val: valPtr, From: "", To: "i8*"},
		&nir.CallInst{
			Func:    "nsoar_map_set" + nir.MapEntrySuffix(inst.KeyType),
			Args:    []nir.Value{inst.Map, inst.Key, bytePtr, &nir.ConstInt{Val: valSize}},
			RetType: "void",
		},
	}
}

// --- 结构体降级 ---

func (l *lowerer) lowerStructNew(inst *nir.StructNewInst) []nir.Instruction {
	// struct.new → nsoar_struct_new(size) / nsoar_struct_arena（区域继承：返回字面量）
	// 本体大小 = Σ SlotBytes(字段类型)（D378）。含 128 位字段时是
	// 「字段数 × 8 + 额外的 8 字节」，按字段数 × 8 分配会写越界。
	var size int64
	if len(inst.FieldTypes) > 0 {
		for _, ft := range inst.FieldTypes {
			size += l.module.TypeStorageSize(ft)
		}
	}
	if size <= 0 {
		// 无字段类型信息（旧路径）：回退「字段数 × 8」
		fieldCount := len(inst.Fields)
		if fieldCount == 0 {
			fieldCount = 1
		}
		size = int64(fieldCount * 8)
	}
	allocFunc := "nsoar_struct_new"
	if inst.RegionID > 0 {
		allocFunc = "nsoar_struct_arena"
		// 字面量提供了全部字段 → 后续 struct.set 写满整块，免 memZero。
		if inst.AllFieldsSet {
			allocFunc = "nsoar_struct_arena_nz"
		}
	}
	// P2b（MAL §6.1/§6.3.1）：区域所有者结构体以 64 位句柄表示。
	// 分配原语仍返回区域内的数据指针（物理实现细节）；编译器在边界处立即
	// 转成句柄，之后的字段访问/传参/存容器全部只看到句柄。
	if l.module.IsHandleType(inst.Name) {
		ptr := &nir.VirtualRegister{ID: l.nextVRID()}
		return []nir.Instruction{
			&nir.CallInst{
				Result:  ptr,
				Func:    allocFunc,
				Args:    []nir.Value{&nir.ConstInt{Val: size}},
				RetType: "i8*",
			},
			&nir.CallInst{
				Result:  inst.Result,
				Func:    "nsoar_ptr_to_handle",
				Args:    []nir.Value{ptr},
				RetType: "i64",
			},
		}
	}
	return []nir.Instruction{
		&nir.CallInst{
			Result:  inst.Result,
			Func:    allocFunc,
			Args:    []nir.Value{&nir.ConstInt{Val: size}},
			RetType: "i8*",
		},
	}
}

// --- 字符串降级 ---

func (l *lowerer) lowerStrNew(inst *nir.StrNewInst) []nir.Instruction {
	// str.new → call nsoar_string_new(lit, len)
	return []nir.Instruction{
		&nir.CallInst{
			Result:  inst.Result,
			Func:    "nsoar_string_new",
			Args:    []nir.Value{&nir.ConstString{Val: inst.Lit}, &nir.ConstInt{Val: int64(len(inst.Lit))}},
			RetType: "i8*",
		},
	}
}

func (l *lowerer) lowerStrConcat(inst *nir.StrConcatInst) []nir.Instruction {
	// str.concat → call nsoar_string_concat(lhs, rhs)
	return []nir.Instruction{
		&nir.CallInst{
			Result:  inst.Result,
			Func:    "nsoar_string_concat",
			Args:    []nir.Value{inst.LHS, inst.RHS},
			RetType: "i8*",
		},
	}
}

func (l *lowerer) lowerStrLen(inst *nir.StrLenInst) []nir.Instruction {
	// str.len → nsoar_string_len（读 [len] 头部槽：支持内嵌 NUL；
	// 直接调 strlen 还需要 libc 声明，且对非 NUL 结尾数据不安全）
	return []nir.Instruction{
		&nir.CallInst{
			Result:  inst.Result,
			Func:    "nsoar_string_len",
			Args:    []nir.Value{inst.Str},
			RetType: "i64",
		},
	}
}

// --- 所有权指令降级 ---

// descIsPlainFree 判断该堆结构体的深释放是否等价于一次 free(本体)：
// 描述串（顶层经 @N 展开）必须是「字段全为惰性 'i'」的结构体，如 Option<int>
// 的 {ok, value} 布局。字段为 string/容器/嵌套结构体时都要释放子对象，不适用。
func descIsPlainFree(desc, table string, depth int) bool {
	if depth > 8 || desc == "" {
		return false
	}
	if desc[0] == '@' {
		n, err := strconv.Atoi(desc[1:])
		if err != nil {
			return false
		}
		frag := descFragment(table, n)
		if frag == "" {
			return false
		}
		return descIsPlainFree(frag, table, depth+1)
	}
	if desc[0] != 'S' {
		return false
	}
	i := 1
	for i < len(desc) && desc[i] >= '0' && desc[i] <= '9' {
		i++
	}
	if i == 1 {
		return false
	}
	n, err := strconv.Atoi(desc[1:i])
	if err != nil || len(desc)-i != n {
		return false
	}
	for ; i < len(desc); i++ {
		if desc[i] != 'i' {
			return false
		}
	}
	return true
}

// descNode 编译期解析出的释放描述节点（仅覆盖可静态展开的子集）。
type descNode struct {
	kind   byte // 'i' | 'w' | 's' | 'S' | 'a' | 'A' | 'T' | 'D' | 'm' | 'f' | 'R'
	fields []descNode
	// 'T'（带载荷枚举）：本体槽数（含 tag）与每个变体的字段描述。
	bodySlots int
	variants  [][]descNode
	// 'D'（用户自定义析构）：drop 函数名（空 = ID 无法反查，回退 desc）。
	dropper string
	// 'D' 的 cloneID 反查结果（空 = 无用户 clone，克隆按内层描述回退）。
	cloner string
	// 'R'（递归表引用）：token 是 `@N-`，且片段 N 已在展开栈上（成环）。
	// 槽里是**主题指针**，析构时直接 `load i8* → 调片段析构函数`。
	frag  int
	table string
	// 'm'（Map）：键种类字符（'s' 字符串键需释放/深拷贝键本体）。
	keyKind byte
	// handle 该节点（S/T/D/R）运行时是 64 位句柄（区域所有者结构体/枚举，
	// MAL §6.1）。生成器据 load i64 + deref；false 时仍是 i8* 指针。
	handle bool
	// scalarSize 窄标量（数组元素密集布局）的字节宽度：1/2/4，0 = 普通 8 字节槽。
	// 只有数组元素（core.DescScalar1/2/4）会带这个值；结构体字段/槽恒为 8。
	// width() 必须据此返回，否则 []u8 的克隆/析构会按 8 字节步长越界读写。
	scalarSize int64
	// inlineVal 纯值结构体在父结构体**字段位置**内联；size 为字节大小。
	// 数组元素/Map 值/根位置仍按指针 blob（当前层）。
	inlineVal bool
	size      int64
	// pooled 内建 Option<T>：槽里是池对象指针 i8*，释放/克隆走
	// nsoar_option_free / nsoar_option_clone，不能按结构体字段展开。
	pooled bool
}

func (n descNode) width() int64 {
	// Option<T> 的容器槽是池对象指针（i8*），不是内联本体。
	if n.pooled {
		return 8
	}
	// 内联值结构体在容器槽（数组元素 / Map 值 / 字段）里占本体字节数。
	if n.inlineVal {
		return n.size
	}
	if n.kind == 'w' {
		return 16
	}
	if n.kind == 'i' && n.scalarSize > 0 {
		return n.scalarSize
	}
	return 8
}

// fieldWidth 该节点作为**结构体字段/容器槽**时的字节宽度：内联值结构体取
// 本体 size，其余仍是槽宽（与 width 同义，保留命名以表达调用点意图）。
func fieldWidth(n descNode) int64 {
	return n.width()
}

// rootValueNode 根位置（变量槽 / Shared / Chan / Task 结果 / 函数返回值）
// 的槽里存放的是「指向本体的指针/句柄」，inlineVal 只描述字段与容器元素
// 位置；根位置必须先去掉内联标记，再生成指针语义的析构/克隆。
func rootValueNode(n descNode) descNode {
	n.inlineVal = false
	n.size = 0
	return n
}

// descTables 解析期需要反查的函数表（语义层提供）。
type descTables struct {
	droppers map[string]string // 用户析构 ID → 函数名（'D' token 用）
	cloners  map[string]string // 用户克隆 ID → 函数名（'D' token 的 cloneID）
}

type descCursor struct {
	s     string
	i     int
	table string
	depth int
	seen  map[int]bool
	tbl   descTables
}

func isDecDigit(c byte) bool { return c >= '0' && c <= '9' }

func isHexDigit(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

// readHex16 读取连续的 16 个十六进制字符（desc 里 dropID/cloneID 的编码）。
func (p *descCursor) readHex16() (string, bool) {
	start := p.i
	for p.i < len(p.s) && p.i-start < 16 && isHexDigit(p.s[p.i]) {
		p.i++
	}
	if p.i-start != 16 {
		return "", false
	}
	return p.s[start:p.i], true
}

// parse 从游标处解析一个描述节点；无法静态展开的 tag（a/A/m/f/D/T）返回 false。
//
// '@N-' 引用递归类型表（'-' 是分隔符，防止索引与后续数字连读）；
// 表内出现环（自引用）时返回 false —— 本阶段交给 desc，后续阶段用
// 生成函数做递归展开。
func (p *descCursor) parse() (descNode, bool) {
	if p.depth > 16 || p.i >= len(p.s) {
		return descNode{}, false
	}
	c := p.s[p.i]
	p.i++
	switch c {
	case 'i':
		// 注意：旧 desc 字符串文法里 `i` 后紧跟的数字是**下一个字段/变体计数**
		// （如枚举变体 `1-i2-...`），不能当作窄标量后缀读取——否则解析错位
		// （实测 12 个枚举/JSON 用例 ICE「取消清理值类型无法在编译期展开」）。
		// 窄标量宽度只走结构化 DropType 路径（convDropNode 的 scalarSize）。
		return descNode{kind: 'i'}, true
	case 'H':
		// 句柄标记：后续节点在运行时是 64 位句柄（区域所有者结构体/枚举）。
		nd, ok := p.parse()
		if !ok {
			return descNode{}, false
		}
		nd.handle = true
		return nd, true
	case 'I':
		// 内联值结构体：`I<size>:` + 结构体本体。
		start := p.i
		for p.i < len(p.s) && isDecDigit(p.s[p.i]) {
			p.i++
		}
		if p.i == start || p.i >= len(p.s) || p.s[p.i] != ':' {
			return descNode{}, false
		}
		size, err := strconv.ParseInt(p.s[start:p.i], 10, 64)
		if err != nil {
			return descNode{}, false
		}
		p.i++
		nd, ok := p.parse()
		if !ok {
			return descNode{}, false
		}
		nd.inlineVal = true
		nd.size = size
		return nd, true
	case 'w':
		return descNode{kind: 'w'}, true
	case 's':
		return descNode{kind: 's'}, true
	case '@':
		start := p.i
		for p.i < len(p.s) && isDecDigit(p.s[p.i]) {
			p.i++
		}
		if p.i == start {
			return descNode{}, false
		}
		n, err := strconv.Atoi(p.s[start:p.i])
		if err != nil {
			return descNode{}, false
		}
		if p.i < len(p.s) && p.s[p.i] == '-' {
			p.i++
		}
		if p.seen[n] {
			// 成环（递归类型）：不展开，记成表引用节点。语义与运行时
			// ndrop 的 '@N' 分支一致——槽里是主题指针，调用片段析构函数。
			return descNode{kind: 'R', frag: n, table: p.table}, true
		}
		frag := descFragment(p.table, n)
		if frag == "" {
			return descNode{}, false
		}
		p.seen[n] = true
		sub := descCursor{s: frag, table: p.table, depth: p.depth + 1, seen: p.seen, tbl: p.tbl}
		nd, ok := sub.parse()
		delete(p.seen, n)
		return nd, ok
	case 'a', 'A':
		// 容器节点：元素描述紧跟其后。数组作为值/字段/Map 值时，槽里存
		// 句柄（i64，8 字节）；析构走生成的 arrdrop（自带 nil 处理）。
		child, ok := p.parse()
		if !ok {
			return descNode{}, false
		}
		return descNode{kind: c, fields: []descNode{child}}, true
	case 'f':
		// 函数值/闭包：需要 ARC release；本阶段不展开（父类型回退 desc）。
		return descNode{kind: 'f'}, true
	case 'm':
		// Map：`m<键种类字符><值描述>`。本阶段不展开，但必须**完整消费**，
		// 否则后续字段（尤其用户析构 'D' 的内层描述）的解析位置会错位。
		if p.i >= len(p.s) {
			return descNode{}, false
		}
		keyKind := p.s[p.i]
		p.i++ // 键种类
		val, ok := p.parse()
		if !ok {
			return descNode{}, false
		}
		return descNode{kind: 'm', keyKind: keyKind, fields: []descNode{val}}, true
	case 'D':
		// `D<dropID:16><cloneID:16><结构描述>`：用户自定义析构。
		// dropID 是函数名的 FNV-1a；能反查到函数名就变成直接调用，
		// 内层描述仅为对齐游标而解析（user drop 全权负责字段释放）。
		dropID, ok := p.readHex16()
		if !ok {
			return descNode{}, false
		}
		cloneID, ok := p.readHex16()
		if !ok {
			return descNode{}, false
		}
		inner, ok := p.parse()
		if !ok {
			return descNode{}, false
		}
		return descNode{kind: 'D', dropper: p.tbl.droppers[dropID],
			cloner: p.tbl.cloners[cloneID], fields: []descNode{inner}}, true
	case 'S':
		start := p.i
		for p.i < len(p.s) && isDecDigit(p.s[p.i]) {
			p.i++
		}
		if p.i == start {
			return descNode{}, false
		}
		n, err := strconv.Atoi(p.s[start:p.i])
		if err != nil || n < 0 || n > 4096 {
			return descNode{}, false
		}
		nd := descNode{kind: 'S'}
		for k := 0; k < n; k++ {
			f, ok := p.parse()
			if !ok {
				return descNode{}, false
			}
			nd.fields = append(nd.fields, f)
		}
		return nd, true
	case 'T':
		// `T<槽数>-<变体数>-<每变体: nF- desc*>`
		// 两个 '-' 都是必需分隔符（否则相邻十进制数字会被连读）。
		readDec := func() (int, bool) {
			start := p.i
			for p.i < len(p.s) && isDecDigit(p.s[p.i]) {
				p.i++
			}
			if p.i == start {
				return 0, false
			}
			v, err := strconv.Atoi(p.s[start:p.i])
			if err != nil || v < 0 || v > 4096 {
				return 0, false
			}
			return v, true
		}
		bodySlots, ok := readDec()
		if !ok {
			return descNode{}, false
		}
		if p.i >= len(p.s) || p.s[p.i] != '-' {
			return descNode{}, false
		}
		p.i++
		nvar, ok := readDec()
		if !ok {
			return descNode{}, false
		}
		if p.i >= len(p.s) || p.s[p.i] != '-' {
			return descNode{}, false
		}
		p.i++
		nd := descNode{kind: 'T', bodySlots: bodySlots}
		for vi := 0; vi < nvar; vi++ {
			cnt, ok := readDec()
			if !ok {
				return descNode{}, false
			}
			if p.i < len(p.s) && p.s[p.i] == '-' {
				p.i++
			}
			fields := make([]descNode, 0, cnt)
			for k := 0; k < cnt; k++ {
				f, ok := p.parse()
				if !ok {
					return descNode{}, false
				}
				fields = append(fields, f)
			}
			nd.variants = append(nd.variants, fields)
		}
		return nd, true
	}
	return descNode{}, false
}

// inlineDescRelease 尝试把 DropInst 展开为**直接的释放指令**（MAL §5.3/§9.7：
// 析构段由编译期生成，不进运行时 desc 解释器）。
//
// 本阶段覆盖：
//   - 纯惰性（i/w）：无任何释放指令（连变量加载也省掉）；
//   - 字符串：一次 `nsoar_string_release`（空安全）；
//   - 栈本体结构体且字段只含 i/w/s：逐字段展开。
//
// 其余形态返回 false，保持原有 desc 深释放（容器/枚举/用户析构/递归类型）。
func (l *lowerer) inlineDescRelease(inst *nir.DropInst, loadVR *nir.VirtualRegister) ([]nir.Instruction, bool) {
	if inst.DropType == nil || inst.DropperFn != "" || inst.PooledFree {
		return nil, false
	}
	root, ok := l.dropRoot(inst)
	if !ok {
		return nil, false
	}
	// Map：布局由运行时遍历原语暴露（nsoar_map_walk_h），编译器生成的回调
	// 只按类型语义释放键/值（MAL §5.3/§9.8）。
	if root.kind == 'm' {
		fnName, known := l.mapDrops[serialize(root)]
		if !known || fnName == "" {
			return nil, false
		}
		return []nir.Instruction{
			&nir.ValRefInst{Result: loadVR, Name: inst.VarName, Typ: "i64"},
			&nir.CallInst{Func: fnName, Args: []nir.Value{loadVR}, RetType: "void"},
		}, true
	}
	// 数组（句柄 i64）：生成带循环的析构函数；元素无堆内容时整体 no-op。
	if root.kind == 'a' || root.kind == 'A' {
		fnName, known := l.arrayDrops[serialize(root)]
		if !known {
			return nil, false
		}
		if fnName == "" {
			return nil, false
		}
		return []nir.Instruction{
			&nir.ValRefInst{Result: loadVR, Name: inst.VarName, Typ: "i64"},
			&nir.CallInst{Func: fnName, Args: []nir.Value{loadVR}, RetType: "void"},
		}, true
	}
	if root.kind == 'i' || root.kind == 'w' {
		return nil, true
	}
	if root.kind == 's' {
		return []nir.Instruction{
			&nir.ValRefInst{Result: loadVR, Name: inst.VarName, Typ: "i8*"},
			&nir.CallInst{Func: "nsoar_string_release", Args: []nir.Value{loadVR}, RetType: "void"},
		}, true
	}
	// 函数值/闭包：ARC 递减（运行时自带判空）。
	if root.kind == 'f' {
		return []nir.Instruction{
			&nir.ValRefInst{Result: loadVR, Name: inst.VarName, Typ: "i8*"},
			&nir.CallInst{Func: "nsoar_closure_release", Args: []nir.Value{loadVR}, RetType: "void"},
		}, true
	}
	// 用户自定义析构：调用预生成的判空包装（内部直接调用户 drop）。
	if root.kind == 'D' {
		key := root.dropper
		typ := "i8*"
		if root.handle {
			key += "\x00h"
			typ = "i64"
		}
		child, ok := l.userDrops[key]
		if !ok || child == "" {
			return nil, false
		}
		return []nir.Instruction{
			&nir.ValRefInst{Result: loadVR, Name: inst.VarName, Typ: typ},
			&nir.CallInst{Func: child, Args: []nir.Value{loadVR}, RetType: "void"},
		}, true
	}
	// 带载荷枚举：调用预生成的 enumdrop（入口自带判空、按 tag 分派）。
	// 栈本体（DropStack）走枚举的 release 变体：本体不归调用方，不回收。
	if root.kind == 'T' {
		if !l.nodeSupported(root) {
			return nil, false
		}
		enumMap := l.enumDrops
		if inst.Kind == core.DropStack {
			enumMap = l.enumRels
		}
		if name, ok := enumMap[serialize(root)]; ok && name != "" {
			typ := "i8*"
			if root.handle {
				typ = "i64"
			}
			return []nir.Instruction{
				&nir.ValRefInst{Result: loadVR, Name: inst.VarName, Typ: typ},
				&nir.CallInst{Func: name, Args: []nir.Value{loadVR}, RetType: "void"},
			}, true
		}
		return nil, false
	}
	// 结构体：能静态展开时走生成的 structdrop（入口自带判空，适用于任何
	// 本体形态）；栈本体 + 简单字段则直接内联（省一次调用）。
	if root.kind != 'S' || !l.nodeSupported(root) {
		return nil, false
	}
	if inst.Kind == core.DropStack && nodeSimpleStruct(root) {
		typ := "i8*"
		if root.handle {
			typ = "i64"
		}
		seq := []nir.Instruction{&nir.ValRefInst{Result: loadVR, Name: inst.VarName, Typ: typ}}
		base := nir.Value(loadVR)
		if root.handle {
			ptr := &nir.VirtualRegister{ID: l.nextVRID()}
			seq = append(seq, &nir.CallInst{Result: ptr, Func: "nsoar_handle_to_ptr",
				Args: []nir.Value{loadVR}, RetType: "i8*"})
			base = ptr
		}
		var off int64
		for _, f := range root.fields {
			if f.kind == 's' {
				addr := &nir.VirtualRegister{ID: l.nextVRID()}
				val := &nir.VirtualRegister{ID: l.nextVRID()}
				seq = append(seq,
					&nir.ElemAddrInst{Result: addr, Base: base, Offset: off},
					&nir.LoadInst{Result: val, Typ: "i8*", Ptr: addr},
					&nir.CallInst{Func: "nsoar_string_release", Args: []nir.Value{val}, RetType: "void"},
				)
			}
			off += fieldWidth(f)
		}
		return seq, true
	}
	// 复杂结构体（含嵌套字段）或非栈本体：调用预生成的 structdrop。
	// 栈本体走 structrel（不回收本体，本体随帧消失）；其余走 structdrop。
	structMap := l.structDrops
	if inst.Kind == core.DropStack {
		structMap = l.structRels
	}
	if name, ok := structMap[serialize(root)]; ok && name != "" {
		typ := "i8*"
		if root.handle {
			typ = "i64"
		}
		return []nir.Instruction{
			&nir.ValRefInst{Result: loadVR, Name: inst.VarName, Typ: typ},
			&nir.CallInst{Func: name, Args: []nir.Value{loadVR}, RetType: "void"},
		}, true
	}
	return nil, false
}

// descFragment 取递归类型表第 n 段（\x01 分隔）
func descFragment(table string, n int) string {
	if table == "" {
		return ""
	}
	parts := strings.Split(table, "\x01")
	if n < 0 || n >= len(parts) {
		return ""
	}
	return parts[n]
}

func (l *lowerer) lowerDrop(inst *nir.DropInst) []nir.Instruction {
	// drop → load 变量当前值 → 调用对应的释放函数
	// 不同类型堆内存的头部布局不同：
	//   数组: [len][cap][data...] → 释放需回退 16 字节
	//   字符串: [refcount][len][data...] → 引用计数释放
	//   Map/结构体: 直接分配 → 原样释放（Map 释放桶节点+键+堆值）
	//
	// 有 Desc（完整嵌套类型描述串）时统一降级为 nsoar_drop_desc 深释放：
	// 递归释放数组元素/Map 值/结构体字段，替代浅释放 + translator 的 releaseStructFields
	loadVRID := l.nextVRID()
	loadVR := &nir.VirtualRegister{ID: loadVRID}
	if inst.DropperFn != "" {
		// 用户自定义析构（约定 impl 的 fn drop）：资源由用户函数释放，
		// 不走 desc 深释放。**本体**是否要回收由 DropKind 决定：栈/arena
		// 本体（DropStack）随帧/region 回收；堆本体（DropStruct，值被 move
		// 后堆分配）在用户析构之后必须 free，否则每个 move 过的带析构结构体
		// 泄漏一份本体（实测 `val b := a; drop b` 的 Res 本体）。
		seq := []nir.Instruction{
			&nir.ValRefInst{Result: loadVR, Name: inst.VarName, Typ: "i8*"},
			&nir.CallInst{Func: inst.DropperFn, Args: []nir.Value{loadVR}, RetType: "void"},
		}
		if inst.HeapBody &&
			(inst.DropType == nil || !inst.DropType.Handle) {
			seq = append(seq, &nir.CallInst{Func: "nsoar_free_body",
				Args: []nir.Value{loadVR}, RetType: "void"})
		}
		return seq
	}
	if inst.PooledFree {
		// 内建 Option<T> 本体：走运行时 Option 池回收（避免每消息 malloc+free）。
		return []nir.Instruction{
			&nir.ValRefInst{Result: loadVR, Name: inst.VarName, Typ: "i8*"},
			&nir.CallInst{Func: "nsoar_option_free", Args: []nir.Value{loadVR}, RetType: "void"},
		}
	}
	// P2b-2c：变量槽即值结构体本体 → 直接对槽内字段做释放，
	// 不能按「槽里是指针」再 load 一层（那会把首字段当本体地址）。
	if inst.DropType != nil && l.inlineVars[inst.VarName] && inst.Kind == core.DropStack {
		root := l.coreDescNode(inst.DropType, false)
		name, ok := l.ensureSlotDrop(root)
		if !ok {
			panic("lower: 内联变量析构无法在编译期展开: " + inst.VarName)
		}
		addr := &nir.VirtualRegister{ID: l.nextVRID()}
		out := []nir.Instruction{&nir.ValRefInst{Result: addr, Name: inst.VarName, Typ: "i8*"}}
		if name != "" {
			out = append(out, &nir.CallInst{Func: name,
				Args: []nir.Value{addr}, RetType: "void"})
		}
		return out
	}
	// MAL §5.3/§9.7：能静态展开的析构**不**进运行时 desc 解释器。
	// 这里先覆盖最常见、可完全静态展开的两类：
	//   - 纯惰性（i/w）：无需释放；
	//   - 字符串：一次 nsoar_string_release；
	//   - 栈本体结构体且字段只含 i/w/s：逐字段展开（字符串字段 release）。
	// 其余（容器/枚举/用户析构/递归结构体）仍走 desc，按阶段迁移。
	if seq, ok := l.inlineDescRelease(inst, loadVR); ok {
		return seq
	}
	if inst.DropType != nil {
		root, rootOK := l.dropRoot(inst)
		// 编译期特化：堆结构体本体若其全部字段树都是惰性（i）——如 Option<int>
		// 这类 {ok, value} 布局——深释放退化为一次 free(本体)。省去每次释放的
		// 类型表扫描与逐字段遍历（收发热路径上每消息一次）。
		plain := rootOK && nodePlainFree(root)
		if inst.Kind == core.DropStruct && plain {
			if rootOK && root.handle {
				// 句柄结构体：字段全惰性 → 没有字段级释放，但**本体**可能是
				// 静态 region 的独立分配（structNew/clone）→ 必须回收。
				// arena 句柄的 tag 不匹配，运行时 no-op，由 region 回滚回收。
				// 直接返回 nil 会让每个「全标量字段的泛型/区域所有者结构体」
				// 泄漏一份本体（`Box<i64>{value: x}` 循环实测）。
				return []nir.Instruction{
					&nir.ValRefInst{Result: loadVR, Name: inst.VarName, Typ: "i64"},
					&nir.CallInst{Func: "nsoar_static_free_handle",
						Args: []nir.Value{loadVR}, RetType: "void"},
				}
			}
			return []nir.Instruction{
				&nir.ValRefInst{Result: loadVR, Name: inst.VarName, Typ: "i8*"},
				&nir.CallInst{Func: "nsoar_free_body", Args: []nir.Value{loadVR}, RetType: "void"},
			}
		}
		// 栈本体 → release_desc（释放字段但保留本体）；堆本体 → drop_desc（全释放）
		// MAL 句柄编码：数组是句柄 i64；Map/结构体仍是 i8*。
		//   'a'/'A'（数组）→ 句柄 i64 + _h 版；
		//   'm'（Map）/'S'/'D'/'T'（结构体/枚举）→ 仍 i8*。
		isHandleDesc := rootOK && (root.kind == 'a' || root.kind == 'A' || root.handle)
		dropFunc := "nsoar_drop_desc"
		valType := "i8*"
		if inst.Kind == core.DropStack {
			dropFunc = "nsoar_release_desc"
		}
		if isHandleDesc {
			valType = "i64"
			if inst.Kind == core.DropStack {
				dropFunc = "nsoar_release_desc_h"
			} else {
				dropFunc = "nsoar_drop_desc_h"
			}
		}
		return []nir.Instruction{
			&nir.ValRefInst{
				Result: loadVR,
				Name:   inst.VarName,
				Typ:    valType,
			},
			&nir.CallInst{
				Func:    dropFunc,
				Args:    []nir.Value{loadVR, &nir.ConstDesc{Type: inst.DropType}, &nir.ConstCString{Val: ""}},
				RetType: "void",
			},
		}
	}
	if inst.Kind == core.DropShared {
		return []nir.Instruction{
			&nir.ValRefInst{Result: loadVR, Name: inst.VarName, Typ: "i8*"},
			&nir.CallInst{Func: "nsoar_shared_drop", Args: []nir.Value{loadVR}, RetType: "void"},
		}
	}
	if inst.Kind == core.DropChan {
		// 通道句柄为 i64：引用计数递减（nsoar_chan_drop），不是内存指针
		return []nir.Instruction{
			&nir.ValRefInst{Result: loadVR, Name: inst.VarName, Typ: "i64"},
			&nir.CallInst{Func: "nsoar_chan_drop", Args: []nir.Value{loadVR}, RetType: "void"},
		}
	}
	callFunc := "nsoar_drop"
	valType := "i8*"
	var extraArgs []nir.Value
	switch inst.Kind {
	case core.DropArray:
		// MAL 句柄编码：数组是句柄 i64。
		callFunc = "nsoar_drop_array_h"
		valType = "i64"
	case core.DropMap:
		// Map 的释放一律走 desc 深释放路径（上方 `inst.Desc != ""` 分支）：
		// 描述串已编码键种类与值结构，运行期无需类型标签。
		// 走到这里说明语义层漏了 desc，属编译期缺陷 → 直接报错，
		// 不允许运行期靠标签「猜」着释放。
		panic("lower: Map 释放缺少描述串（desc），语义层必须为每个 Map 变量产出 desc")
	case core.DropStruct:
		callFunc = "nsoar_drop_struct"
	case core.DropString:
		callFunc = "nsoar_string_release"
	}
	args := append([]nir.Value{loadVR}, extraArgs...)
	return []nir.Instruction{
		&nir.ValRefInst{
			Result: loadVR,
			Name:   inst.VarName,
			Typ:    valType,
		},
		&nir.CallInst{
			Func:    callFunc,
			Args:    args,
			RetType: "void",
		},
	}
}
