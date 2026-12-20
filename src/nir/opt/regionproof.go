package niropt

import (
	"fmt"
	"sort"
	"strings"

	"Nsoar/nir"
)

// ============================================================================
// S6-2：区间包含证明（纯分析，默认不改变生成代码）
//
// 对每个「句柄/对象存入宿主」的位置建依赖边，判定源 region 是否包含宿主
// region（MAL §9.2）：
//
//	Proven    源 region ⊇ 宿主 region → 允许零拷贝只读
//	Refuted   明确不包含 → 拥有型槽位必须深拷贝
//	Unknown   任一环节无法追溯 → 与 Refuted 同等保守
//
// 设计见 docs/开发流程/内存管理/设计-S6跨region与聚类.md §5。
// ============================================================================

// RegionVerdict 一条依赖边的判定结果。
type RegionVerdict int

const (
	RegionVerdictUnknown RegionVerdict = iota
	RegionVerdictProven
	RegionVerdictRefuted
)

func (v RegionVerdict) String() string {
	switch v {
	case RegionVerdictProven:
		return "proven"
	case RegionVerdictRefuted:
		return "refuted"
	default:
		return "unknown"
	}
}

// RegionFinding 一条依赖边的诊断记录。
type RegionFinding struct {
	Func    string
	Kind    string // push / set / map.set / field / global / return / call.store
	Source  int    // 源对象 origin region（见 nir.VarRegion*）
	Host    int    // 宿主 region
	Verdict RegionVerdict
}

// ============================================================================
// §9.6 跨函数 region 摘要
//
// 摘要只回答两件事（与 computeParamEffects 同构的轻量固定点）：
//   - 返回值来自哪个参数/静态/新建；
//   - 哪个参数被存进另一个参数/全局。
// 调用点把实参 origin 代入，即可把函数内的包含证明传播到跨函数。
// 未知被调方一律 Unknown（保守）。
// ============================================================================

// RegionSource 摘要里的值来源。
type RegionSource int

const (
	RegionSrcUnknown RegionSource = iota
	RegionSrcParam
	// RegionSrcStatic 静态来源：常量/全局（**不是**新分配，不能当独占所有权）。
	RegionSrcStatic
	// RegionSrcFresh 在函数 arena 帧中新分配（环形继承，随返回值移交调用方）。
	RegionSrcFresh
	// RegionSrcNewStatic 在静态 region 中新分配（字面量 Map / 非 arena 的
	// ArrNew/StructNew）。与 RegionSrcStatic 区分：这是**新建对象**，所有权
	// 归调用方独占；Static 只是常量/全局的借用。
	RegionSrcNewStatic
)

// RegionConstraint 一条「参数 → 宿主」存储约束。SinkParam < 0 表示全局
// （-1）或返回值（-2，返回值走 Return 字段）。
type RegionConstraint struct {
	SourceParam int
	SinkParam   int
}

// FuncRegionSummary 单个函数的 region 摘要。
type FuncRegionSummary struct {
	Return      RegionSource
	ReturnParam int
	// allNewReturn 每条 return 路径的值都是「本函数新建对象」
	// （Fresh 或 NewStatic）。多路径混用 arena/静态新建时 Return 会降为
	// Unknown（region 判定必须精确），但唯一所有者证明只关心「是不是
	// 新建、所有权是否归调用方」，可用这一位保住结论。
	allNewReturn bool
	Constraints  []RegionConstraint
	// MultiReturn 多返回值（sret ABI）各分量的来源；非多返回函数为空。
	// 由 `tuple.set __retptr[i], v` 的 v 来源给出。
	MultiReturn []RegionSource
	// MultiReturnParams 与 MultiReturn 一一对应：Return 为 Param 时的形参下标。
	MultiReturnParams []int
}

// computeRegionSummaries 计算模块内每个函数的摘要。
//
// 固定点：调用结果/参数转发沿调用图传播（最多 8 轮）；递归/未知调用在
// 摘要里保持 Unknown，因此不会误证。每轮基于上一轮摘要重新计算。
func computeRegionSummaries(m *nir.Module) map[string]*FuncRegionSummary {
	cur := make(map[string]*FuncRegionSummary, len(m.Functions))
	for _, fn := range m.Functions {
		if fn.IsIntrinsic || len(fn.Blocks) == 0 {
			continue
		}
		cur[fn.Name] = summarizeRegionFunction(fn, nil)
	}
	// 固定点轮数 = 调用链最大可能深度 + 1（旧实现硬编码 8 轮，超过 8 层的
	// 参数转发链永远停在 Unknown；Unknown 只是保守、不会误证，但会让
	// §9.6 摘要无法覆盖长链）。上限防止病态模块。
	rounds := len(cur) + 2
	if rounds < 8 {
		rounds = 8
	}
	if rounds > 256 {
		rounds = 256
	}
	for round := 0; round < rounds; round++ {
		next := make(map[string]*FuncRegionSummary, len(cur))
		for _, fn := range m.Functions {
			if fn.IsIntrinsic || len(fn.Blocks) == 0 {
				continue
			}
			next[fn.Name] = summarizeRegionFunction(fn, cur)
		}
		if summariesEqual(cur, next) {
			return next
		}
		cur = next
	}
	return cur
}

func summariesEqual(a, b map[string]*FuncRegionSummary) bool {
	if len(a) != len(b) {
		return false
	}
	for k, sa := range a {
		sb := b[k]
		if sa == nil || sb == nil {
			if sa != sb {
				return false
			}
			continue
		}
		if sa.Return != sb.Return || sa.ReturnParam != sb.ReturnParam ||
			sa.allNewReturn != sb.allNewReturn ||
			len(sa.Constraints) != len(sb.Constraints) {
			return false
		}
		for i := range sa.Constraints {
			if sa.Constraints[i] != sb.Constraints[i] {
				return false
			}
		}
		if len(sa.MultiReturn) != len(sb.MultiReturn) ||
			len(sa.MultiReturnParams) != len(sb.MultiReturnParams) {
			return false
		}
		for i := range sa.MultiReturn {
			if sa.MultiReturn[i] != sb.MultiReturn[i] ||
				sa.MultiReturnParams[i] != sb.MultiReturnParams[i] {
				return false
			}
		}
	}
	return true
}

func summarizeRegionFunction(fn *nir.Function, callees map[string]*FuncRegionSummary) *FuncRegionSummary {
	s := &FuncRegionSummary{Return: RegionSrcUnknown, ReturnParam: -1, allNewReturn: true}
	paramIndex := make(map[string]int, len(fn.Params))
	for i, p := range fn.Params {
		paramIndex[p.Name] = i
	}
	defs := make(map[int]nir.Instruction)
	valRef := make(map[int]string)
	initOf := make(map[string]nir.Value)
	// 声明后被 `write` 定值的槽（try_scope 结果槽 / `!>` 错误处理结果槽）：
	// 这些槽的 ValDecl 初值是标量占位（`0` / `[]`），真正的值来自 write。
	// 不看 write 会把它们的来源判成 Static 标量 → 返回值摘要断在第二层
	// （实测 `fn make() : []i64 { val a := try_scope { ... y> x }; r> a }`
	// 摘要成 static → 调用方 RegionSrcStatic → 唯一所有者证明失败 →
	// S7 报「区域继承值的字段有独立堆内容，但注入器跳过了释放」）。
	writes := make(map[string][]nir.Value)
	for _, b := range fn.Blocks {
		for _, inst := range b.Instrs {
			for _, d := range inst.Defs() {
				if vr, ok := d.(*nir.VirtualRegister); ok && vr != nil {
					defs[vr.ID] = inst
				}
			}
			if vr, ok := inst.(*nir.ValRefInst); ok && vr.Result != nil {
				valRef[vr.Result.ID] = vr.Name
			}
			if vd, ok := inst.(*nir.ValDeclInst); ok && vd.Name != "" {
				initOf[vd.Name] = vd.Init
			}
			if w, ok := inst.(*nir.WriteInst); ok && w.Name != "" && w.Val != nil {
				writes[w.Name] = append(writes[w.Name], w.Val)
			}
		}
	}
	var sourceOf func(v nir.Value, depth int) (RegionSource, int)
	sourceOf = func(v nir.Value, depth int) (RegionSource, int) {
		if v == nil || depth > 8 {
			return RegionSrcUnknown, -1
		}
		switch v.(type) {
		case *nir.ConstInt, *nir.ConstFloat, *nir.ConstBool,
			*nir.ConstString, *nir.ConstCString:
			return RegionSrcStatic, -1
		}
		vr, ok := v.(*nir.VirtualRegister)
		if !ok || vr == nil {
			return RegionSrcUnknown, -1
		}
		if name, ok := valRef[vr.ID]; ok {
			if i, ok := paramIndex[name]; ok {
				return RegionSrcParam, i
			}
			// 声明后被 `write` 定值的槽：来源由**所有写入值**共同决定（与
			// 初值一致时以写入为准）。任一路径不同/未知 → 整体未知。
			fromWrites := func() (RegionSource, int, bool) {
				ws := writes[name]
				if len(ws) == 0 {
					return RegionSrcUnknown, -1, false
				}
				var out RegionSource
				idx := -1
				for _, w := range ws {
					src, i := sourceOf(w, depth+1)
					if out == RegionSrcUnknown {
						out, idx = src, i
					} else if out != src || (src == RegionSrcParam && idx != i) {
						return RegionSrcUnknown, -1, false
					}
				}
				if out == RegionSrcUnknown {
					return RegionSrcUnknown, -1, false
				}
				return out, idx, true
			}
			if init, ok := initOf[name]; ok {
				// 占位初值（`val mut slot []T = []` / `val slot T = 0`）随后被
				// `write` 定值：真正的来源是写入值。不看 write 会把 try_scope
				// 结果槽 / `!>` 错误处理结果槽判成 Static 标量 → 返回值摘要
				// 断在第二层 → 调用方唯一所有者证明失败 → S7 误报泄漏
				// （memory/34_return_try_scope_container）。
				if ownerPlaceholderValue(init) {
					if src, idx, ok := fromWrites(); ok {
						return src, idx
					}
				}
				return sourceOf(init, depth+1)
			}
			if src, idx, ok := fromWrites(); ok {
				return src, idx
			}
			return RegionSrcUnknown, -1
		}
		if d := defs[vr.ID]; d != nil {
			switch x := d.(type) {
			case *nir.CallInst:
				// 已知「分配/深克隆」构造函数：结果是独立的新对象。
				// 克隆一律落在静态 region（深拷贝不依赖源的 region）；
				// arena 构造函数的结果仍在当前 arena 帧（随返回值移交）。
				if ownerFreshCtor(x.Func) {
					if ownerArenaCtor(x.Func) {
						return RegionSrcFresh, -1
					}
					return RegionSrcNewStatic, -1
				}
				// 跨函数摘要：返回值来自实参 → 沿实参 origin 回溯；
				// 静态/新建同理。未知被调方保持 Unknown。
				if s := callees[x.Func]; s != nil {
					switch s.Return {
					case RegionSrcStatic:
						return RegionSrcStatic, -1
					case RegionSrcNewStatic:
						return RegionSrcNewStatic, -1
					case RegionSrcFresh:
						return RegionSrcFresh, -1
					case RegionSrcParam:
						if s.ReturnParam >= 0 && s.ReturnParam < len(x.Args) {
							return sourceOf(x.Args[s.ReturnParam], depth+1)
						}
					}
					// 多路径新建混用（arena/静态）时 Return 降为 Unknown，但
					// 每条路径都是新建对象（allNewReturn）：向上传播为
					// NewStatic，让「返回值链」上的摘要仍能证明独占。
					// 不传播会让 json.parseValue 这类多层调用链在第二层断掉
					// （owner proof 失败 → 注入器跳过字段释放 → 每轮泄漏）。
					if s.allNewReturn {
						return RegionSrcNewStatic, -1
					}
				}
				return RegionSrcUnknown, -1
			case *nir.ArrNewInst:
				if x.RegionID > 0 {
					return RegionSrcFresh, -1
				}
				return RegionSrcNewStatic, -1
			case *nir.StructNewInst:
				if x.RegionID > 0 {
					return RegionSrcFresh, -1
				}
				return RegionSrcNewStatic, -1
			case *nir.MapNewInst:
				// Map 恒在静态 region 分配（mapNew）：新对象，所有权归调用方。
				return RegionSrcNewStatic, -1
			case *nir.GlobalLoadInst:
				// 全局值位于静态 region，生命周期覆盖所有作用域；这是**借用**
				// 全局的既有对象，不是新建，不能当独占所有权。
				return RegionSrcStatic, -1
			case *nir.ArrGetInst:
				if inlineScalarType(x.ElemType) {
					return sourceOf(x.Arr, depth+1)
				}
			case *nir.StructGetInst:
				if inlineScalarType(x.FieldType) {
					return sourceOf(x.Obj, depth+1)
				}
				// 拥有型字段（容器/结构体）：**新建对象**的字段所有权随对象
				// 一起归调用方独占（仿射所有权：新对象尚未被共享，字段不会
				// 有其它别名）。`r> p.prog, p.classes` 返回新建 parser 的
				// 字段就是这种形态；不传播会让多返回摘要降为 Unknown →
				// 唯一所有者证明失败 → 调用方不释放 arena 容器里的元素字段
				// （regexp.Compile 每轮泄漏克隆数组）。
				if s, idx := sourceOf(x.Obj, depth+1); isNewObjectSource(s) {
					return s, idx
				}
			case *nir.MapGetInst:
				if inlineScalarType(x.ValType) {
					return sourceOf(x.Map, depth+1)
				}
			}
		}
		return RegionSrcUnknown, -1
	}
	sawReturn := false
	// 多返回值（sret ABI）：首参 `__retptr`，各分量由 `tuple.set` 写入。
	retPtr := ""
	if len(fn.Params) > 0 && fn.Params[0].Name == "__retptr" {
		retPtr = fn.Params[0].Name
	}
	for _, b := range fn.Blocks {
		if retPtr != "" {
			for i, inst := range b.Instrs {
				ts, ok := inst.(*nir.TupleSetInst)
				if !ok || ts.Index < 0 {
					continue
				}
				vr, ok := ts.Buffer.(*nir.VirtualRegister)
				if !ok || vr == nil || valRef[vr.ID] != retPtr {
					continue
				}
				src, idx := sourceOf(ts.Val, 0)
				// 字符串分量：callee 在 `tuple.set` 前对值做了 retain →
				// 返回给调用方的是**一份新的 ARC 引用**（必须由调用方释放）。
				if src == RegionSrcParam && ts.Typ == "string" && i > 0 {
					if prev, ok := b.Instrs[i-1].(*nir.CallInst); ok &&
						prev.Func == "nsoar_string_retain" && len(prev.Args) == 1 && prev.Args[0] == ts.Val {
						src, idx = RegionSrcNewStatic, -1
					}
				}
				for len(s.MultiReturn) <= ts.Index {
					s.MultiReturn = append(s.MultiReturn, RegionSrcUnknown)
					s.MultiReturnParams = append(s.MultiReturnParams, -1)
				}
				s.MultiReturn[ts.Index] = src
				s.MultiReturnParams[ts.Index] = idx
			}
		}
		if ret, ok := b.Terminator.(*nir.ReturnInst); ok && ret.Val != nil {
			src, idx := sourceOf(ret.Val, 0)
			if !isNewObjectSource(src) {
				s.allNewReturn = false
			}
			if !sawReturn {
				s.Return, s.ReturnParam = src, idx
				sawReturn = true
			} else if s.Return != src || s.ReturnParam != idx {
				// Fresh（本函数 arena 帧）与 NewStatic（静态 region）只差
				// 分配位置，语义上都是「本函数新建、所有权归调用方」。混合
				// 时 Return 仍降为 Unknown（arena/静态判定必须精确），但
				// allNewReturn 保留「每条路径都是新建对象」这一事实，供唯一
				// 所有者证明使用（实测递归结构体 `mk` 两种返回路径混用）。
				s.Return, s.ReturnParam = RegionSrcUnknown, -1
			}
		}
		// 存储约束：参数 → 参数/全局。
		for _, inst := range b.Instrs {
			// 跨函数约束组合：本函数把 Param 传给被调方，被调方又把它存进
			// 另一个 Param/全局 → 提升为本函数的约束（固定点逐轮传播）。
			if call, ok := inst.(*nir.CallInst); ok {
				if cs := callees[call.Func]; cs != nil {
					for _, con := range cs.Constraints {
						if con.SourceParam < 0 || con.SourceParam >= len(call.Args) {
							continue
						}
						ss, si := sourceOf(call.Args[con.SourceParam], 0)
						if ss != RegionSrcParam {
							continue
						}
						if con.SinkParam == -1 {
							s.Constraints = append(s.Constraints,
								RegionConstraint{SourceParam: si, SinkParam: -1})
							continue
						}
						if con.SinkParam < 0 || con.SinkParam >= len(call.Args) {
							continue
						}
						hs, hi := sourceOf(call.Args[con.SinkParam], 0)
						if hs == RegionSrcParam {
							s.Constraints = append(s.Constraints,
								RegionConstraint{SourceParam: si, SinkParam: hi})
						}
					}
				}
				continue
			}
			var src, host nir.Value
			global := false
			switch x := inst.(type) {
			case *nir.ArrPushInst:
				src, host = x.Val, x.Arr
			case *nir.ArrSetInst:
				src, host = x.Val, x.Arr
			case *nir.MapSetInst:
				src, host = x.Val, x.Map
			case *nir.StructSetInst:
				src, host = x.Val, x.Obj
			case *nir.GlobalStoreInst:
				src, global = x.Val, true
			}
			if src == nil {
				continue
			}
			ss, si := sourceOf(src, 0)
			if ss != RegionSrcParam {
				continue
			}
			if global {
				s.Constraints = append(s.Constraints,
					RegionConstraint{SourceParam: si, SinkParam: -1})
				continue
			}
			hs, hi := sourceOf(host, 0)
			if hs == RegionSrcParam {
				s.Constraints = append(s.Constraints,
					RegionConstraint{SourceParam: si, SinkParam: hi})
			}
		}
	}
	// 去重（固定点每轮会重复追加同一条约束）。
	if len(s.Constraints) > 0 {
		seen := make(map[RegionConstraint]bool, len(s.Constraints))
		out := s.Constraints[:0]
		for _, c := range s.Constraints {
			if !seen[c] {
				seen[c] = true
				out = append(out, c)
			}
		}
		s.Constraints = out
	}
	// 无返回值的函数不满足「每条返回路径都新建对象」。
	if !sawReturn {
		s.allNewReturn = false
	}
	return s
}

// AnalyzeRegionProof 对模块内所有函数做区间包含分析。
func AnalyzeRegionProof(m *nir.Module) []RegionFinding {
	if m == nil {
		return nil
	}
	var out []RegionFinding
	sums := computeRegionSummaries(m)
	for _, fn := range m.Functions {
		if fn.IsIntrinsic || len(fn.Blocks) == 0 || len(fn.RegionPlan) == 0 {
			continue
		}
		out = append(out, analyzeRegionFunction(fn, sums)...)
	}
	return out
}

// regionProofCtx 单函数分析上下文。
type regionProofCtx struct {
	fn    *nir.Function
	defs  map[int]nir.Instruction
	names map[int]string
	// initVR 分配结果 VR → 被绑定变量名（`val a := <alloc>`），
	// 用来从 VarRegion 反查「这次分配属于哪个 region」。
	initVR map[int]string
	// varInit 变量名 → 初值（跨函数摘要回溯用）。
	varInit map[string]nir.Value
	plan    []nir.RegionInfo
	vars    map[string]int
	sums    map[string]*FuncRegionSummary
}

func analyzeRegionFunction(fn *nir.Function, sums map[string]*FuncRegionSummary) []RegionFinding {
	c := &regionProofCtx{
		fn:      fn,
		defs:    make(map[int]nir.Instruction),
		names:   make(map[int]string),
		initVR:  make(map[int]string),
		varInit: make(map[string]nir.Value),
		plan:    fn.RegionPlan,
		vars:    fn.VarRegion,
		sums:    sums,
	}
	for _, b := range fn.Blocks {
		for _, inst := range b.Instrs {
			for _, d := range inst.Defs() {
				if vr, ok := d.(*nir.VirtualRegister); ok && vr != nil {
					c.defs[vr.ID] = inst
				}
			}
			if vr, ok := inst.(*nir.ValRefInst); ok && vr.Result != nil {
				c.names[vr.Result.ID] = vr.Name
			}
			if vd, ok := inst.(*nir.ValDeclInst); ok && vd.Name != "" {
				c.varInit[vd.Name] = vd.Init
				if vr, ok := vd.Init.(*nir.VirtualRegister); ok && vr != nil {
					c.initVR[vr.ID] = vd.Name
				}
			}
		}
	}
	var out []RegionFinding
	add := func(kind string, src nir.Value, host int) {
		// 标量/字符串不产生 region 边（字符串是 ARC）；只看句柄/对象来源。
		if !isRegionValue(src) {
			return
		}
		s := c.originOf(src)
		out = append(out, RegionFinding{
			Func: fn.Name, Kind: kind, Source: s, Host: host,
			Verdict: regionVerdict(c.plan, s, host),
		})
	}
	for _, b := range fn.Blocks {
		for _, inst := range b.Instrs {
			switch x := inst.(type) {
			case *nir.ArrPushInst:
				add("push", x.Val, c.hostOriginOf(x.Arr))
			case *nir.ArrSetInst:
				add("set", x.Val, c.hostOriginOf(x.Arr))
			case *nir.MapSetInst:
				add("map.set", x.Val, c.hostOriginOf(x.Map))
			case *nir.StructSetInst:
				add("field", x.Val, c.hostOriginOf(x.Obj))
			case *nir.GlobalStoreInst:
				add("global", x.Val, nir.VarRegionStatic)
			case *nir.ReturnInst:
				// 返回值跨函数：宿主在调用方；本 pass 只报告源 origin。
				add("return", x.Val, nir.VarRegionUnknown)
			}
		}
	}
	// §9.6 跨函数约束：被调方把 Param(i) 存进 Param(j)/全局 → 在调用点
	// 用实参 origin 代入，形成一条 call.store 边。
	for _, b := range fn.Blocks {
		for _, inst := range b.Instrs {
			call, ok := inst.(*nir.CallInst)
			if !ok || call.Func == "" {
				continue
			}
			s := c.sums[call.Func]
			if s == nil || len(s.Constraints) == 0 {
				continue
			}
			for _, con := range s.Constraints {
				if con.SourceParam < 0 || con.SourceParam >= len(call.Args) {
					continue
				}
				argSrc := call.Args[con.SourceParam]
				if !isRegionValue(argSrc) {
					continue
				}
				src := c.originOf(argSrc)
				host := nir.VarRegionUnknown
				switch {
				case con.SinkParam == -1:
					host = nir.VarRegionStatic
				case con.SinkParam >= 0 && con.SinkParam < len(call.Args):
					host = c.originOf(call.Args[con.SinkParam])
				}
				out = append(out, RegionFinding{
					Func: fn.Name, Kind: "call.store", Source: src, Host: host,
					Verdict: regionVerdict(c.plan, src, host),
				})
			}
		}
	}
	return out
}

// isRegionValue 值是否可能携带 region 句柄（标量字面量直接排除）。
func isRegionValue(v nir.Value) bool {
	switch v.(type) {
	case nil, *nir.ConstInt, *nir.ConstFloat, *nir.ConstBool, *nir.ConstString, *nir.ConstCString:
		return false
	}
	_, ok := v.(*nir.VirtualRegister)
	return ok
}

// originOf 求值所携带句柄的 **对象 origin region**（源侧）。
//
// 保守方向：变量 → VarRegion；绑定到变量的分配结果 → 该变量的 origin；
// 字段/元素/调用结果/形参一律 Unknown（元素对象可能属于别的 region，
// 不能拿宿主 region 冒充）。
func (c *regionProofCtx) originOf(v nir.Value) int {
	return c.originOfDepth(v, 0)
}

func (c *regionProofCtx) originOfDepth(v nir.Value, depth int) int {
	if depth > 8 {
		return nir.VarRegionUnknown
	}
	vr, ok := v.(*nir.VirtualRegister)
	if !ok || vr == nil {
		return nir.VarRegionStatic // 常量：无 region 语义
	}
	if name, ok := c.names[vr.ID]; ok {
		if r, ok2 := c.vars[name]; ok2 && r != nir.VarRegionUnknown {
			return r
		}
		// 变量 origin 未知：沿初值（函数内 val 绑定）回溯。
		if init, ok2 := c.varInit[name]; ok2 && init != v {
			return c.originOfDepth(init, depth+1)
		}
		return nir.VarRegionUnknown
	}
	if name, ok := c.initVR[vr.ID]; ok {
		if r, ok2 := c.vars[name]; ok2 && r != nir.VarRegionUnknown {
			return r
		}
		// 未知：继续看定义指令（Call 摘要 / 分配）——不要在这里递归初值，
		// 避免 `val x := <call>` 的 init VR 指向自己。
	}
	if d := c.defs[vr.ID]; d != nil {
		switch x := d.(type) {
		case *nir.CallInst:
			// §9.6：返回值来自实参 i → 调用点实参 origin。
			if s := c.sums[x.Func]; s != nil {
				if s.Return == RegionSrcStatic || s.Return == RegionSrcNewStatic {
					return nir.VarRegionStatic
				}
				if s.Return == RegionSrcParam && s.ReturnParam >= 0 &&
					s.ReturnParam < len(x.Args) {
					return c.originOfDepth(x.Args[s.ReturnParam], depth+1)
				}
			}
			return nir.VarRegionUnknown
		case *nir.ArrNewInst:
			if x.RegionID > 0 {
				// 分配指令携带**实际 region 编号**（arenaRegionID 写的是
				// 当前词法作用域的 region），临时值的 origin 直接可知。
				return x.RegionID
			}
			return nir.VarRegionStatic
		case *nir.StructNewInst:
			if x.RegionID > 0 {
				return x.RegionID
			}
			return nir.VarRegionStatic
		case *nir.MapNewInst:
			// Map 分配在静态 region（长生命周期）。
			return nir.VarRegionStatic
		case *nir.ArrReserveInst:
			// 预分配返回同一句柄（身份单元不变），origin 跟输入数组。
			return c.originOfDepth(x.Arr, depth+1)
		// 内联值（标量元素/字段）的存储槽在宿主容器本体里：origin 跟宿主。
		// 句柄/容器元素可能指向别的 region，不能这样回溯。
		case *nir.ArrGetInst:
			if inlineScalarType(x.ElemType) {
				return c.hostOriginOf(x.Arr)
			}
		case *nir.StructGetInst:
			if inlineScalarType(x.FieldType) {
				return c.hostOriginOf(x.Obj)
			}
		case *nir.MapGetInst:
			if inlineScalarType(x.ValType) {
				return c.hostOriginOf(x.Map)
			}
		}
	}
	return nir.VarRegionUnknown
}

// inlineScalarType 判断 NIR 类型是否按**内联值**存于容器槽（标量）。
// 字符串是 ARC 句柄、数组/Map/结构体/枚举是 region 所有者，均不按内联
// 值处理（它们的 origin 不能跟随宿主）。
func inlineScalarType(t string) bool {
	if t == "" || t == "string" || t == "i8*" || t == "void" {
		return false
	}
	if strings.HasPrefix(t, "[]") || strings.HasPrefix(t, "map[") || strings.HasPrefix(t, "[") ||
		strings.HasPrefix(t, "fn_") {
		return false
	}
	switch t[0] {
	case 'i', 'u', 'f':
		return true
	}
	return false
}

// hostOriginOf 求「宿主槽位所在 region」。
//
// 与 originOf 的区别：元素/字段的**存储槽**属于容器本体，因此
// `a[i].f = v` 的宿主 region 沿 ArrGet/StructGet/MapGet 回到容器变量；
// 而源侧的对象 origin 不能这样回溯。
func (c *regionProofCtx) hostOriginOf(v nir.Value) int {
	vr, ok := v.(*nir.VirtualRegister)
	if !ok {
		return nir.VarRegionUnknown
	}
	if name, ok := c.names[vr.ID]; ok {
		if r, ok2 := c.vars[name]; ok2 {
			return r
		}
		return nir.VarRegionUnknown
	}
	if name, ok := c.initVR[vr.ID]; ok {
		if r, ok2 := c.vars[name]; ok2 {
			return r
		}
	}
	if d := c.defs[vr.ID]; d != nil {
		switch x := d.(type) {
		case *nir.ArrGetInst:
			return c.hostOriginOf(x.Arr)
		case *nir.StructGetInst:
			return c.hostOriginOf(x.Obj)
		case *nir.MapGetInst:
			return c.hostOriginOf(x.Map)
		}
	}
	return nir.VarRegionUnknown
}

// regionVerdict 源 region 是否包含宿主 region。
func regionVerdict(plan []nir.RegionInfo, src, host int) RegionVerdict {
	if src == nir.VarRegionUnknown || host == nir.VarRegionUnknown {
		return RegionVerdictUnknown
	}
	if RegionContains(plan, src, host) {
		return RegionVerdictProven
	}
	return RegionVerdictRefuted
}

// SummarizeRegionFindings 统计各判定数量。
func SummarizeRegionFindings(fs []RegionFinding) (proven, refuted, unknown int) {
	for _, f := range fs {
		switch f.Verdict {
		case RegionVerdictProven:
			proven++
		case RegionVerdictRefuted:
			refuted++
		default:
			unknown++
		}
	}
	return
}

// FormatRegionFindings 渲染报告（按函数排序，稳定输出）。
func FormatRegionFindings(fs []RegionFinding) string {
	sorted := append([]RegionFinding(nil), fs...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].Func != sorted[j].Func {
			return sorted[i].Func < sorted[j].Func
		}
		if sorted[i].Kind != sorted[j].Kind {
			return sorted[i].Kind < sorted[j].Kind
		}
		if sorted[i].Source != sorted[j].Source {
			return sorted[i].Source < sorted[j].Source
		}
		return sorted[i].Host < sorted[j].Host
	})
	var b []byte
	for _, f := range sorted {
		b = append(b, fmt.Sprintf("  %s %-8s src=%d host=%d %s\n",
			f.Func, f.Kind, f.Source, f.Host, f.Verdict)...)
	}
	return string(b)
}

// FormatRegionSummaries 渲染每个函数的返回值来源摘要（诊断：
// NSOAR_OWNER_PROOF_DETAIL / NSOAR_REGION_PROOF_DETAIL）。稳定排序。
func FormatRegionSummaries(m *nir.Module) string {
	sums := computeRegionSummaries(m)
	names := make([]string, 0, len(sums))
	for k := range sums {
		names = append(names, k)
	}
	sort.Strings(names)
	var sb strings.Builder
	for _, k := range names {
		s := sums[k]
		if s == nil {
			continue
		}
		sb.WriteString("  ")
		sb.WriteString(k)
		sb.WriteString(": return=")
		switch s.Return {
		case RegionSrcStatic:
			sb.WriteString("static")
		case RegionSrcParam:
			fmt.Fprintf(&sb, "param#%d", s.ReturnParam)
		case RegionSrcFresh:
			sb.WriteString("fresh")
		case RegionSrcNewStatic:
			sb.WriteString("new-static")
		default:
			sb.WriteString("unknown")
		}
		if len(s.MultiReturn) > 0 {
			fmt.Fprintf(&sb, " multi=%v", s.MultiReturn)
		}
		sb.WriteString("\n")
	}
	return sb.String()
}

// isNewObjectSource 该来源是否表示「本函数新建、所有权归调用方」的对象
// （arena 帧新建或静态 region 新建）。多返回路径合并时二者兼容。
func isNewObjectSource(s RegionSource) bool {
	return s == RegionSrcFresh || s == RegionSrcNewStatic
}
