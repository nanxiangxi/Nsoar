package niropt

import (
	"Nsoar/nir"
	"fmt"
	"sort"
	"strings"
)

// ============================================================================
// S6-2b：唯一所有者证明（纯静态分析，不改变 NIR）
//
// 目的：给 inject 一个**保守、可解释**的判据，决定「区域继承返回值
// （OwnInCalleeRegion）的字段能否在作用域结束单独释放」。
//
// 背景（2026-11-25 实测）：区域继承值的字段既可能随 arena 帧回滚整体回收，
// 也可能与其它活对象共享；在编译器能证明「该绑定是字段唯一持有者」之前，
// 单独释放会把仍被引用的 arena 数组/Map 交还给分配器 → 句柄失效 → 段错误
// （自举 semdiff：释放后 100% 崩溃，关闭后 0 崩溃）。因此释放必须以证明为前提。
//
// 判据（Proven）：变量的初值是**本次新建**的拥有型对象：
//   - 本函数内的字面量构造（ArrNew / StructNew / MapNew）；
//   - 已知「分配/深克隆」运行时函数的结果（nsoar_clone_desc* 等）；
//   - 已知被调方**返回新建对象**的调用（区域继承：函数摘要 Return=Fresh）。
//
// 为什么「新建」等价于唯一所有者：Nsoar 的所有权规则规定，把拥有型值存进
// 另一个拥有型宿主时必须**移动**——只读/可变形参也不例外（实测把形参数组
// 存进返回结构体会报「所有权已经被转移」）。因此函数返回的新建对象，其内部
// 容器全部由该返回值独占；调用方释放字段不会影响任何其它活对象。
//
// 证不出（Unknown）一律**不释放**（泄漏方向，安全）；strict 模式下报错，
// 要求改代码或补齐摘要，绝不放行未证明的释放。
// ============================================================================

// OwnerVerdict 一条唯一所有者判定的结果。
type OwnerVerdict int

const (
	// OwnerUnknown 无法证明（保守：不释放）。
	OwnerUnknown OwnerVerdict = iota
	// OwnerProven 已证明：该绑定是值的唯一所有者，可单独释放字段。
	OwnerProven
	// OwnerRefuted 明确不是唯一所有者（预留：如绑定到形参/全局）。
	OwnerRefuted
)

func (v OwnerVerdict) String() string {
	switch v {
	case OwnerProven:
		return "Proven"
	case OwnerRefuted:
		return "Refuted"
	}
	return "Unknown"
}

// OwnerFinding 一个变量的判定记录。
type OwnerFinding struct {
	Func    string
	Var     string
	Reason  string
	Verdict OwnerVerdict
}

func (f OwnerFinding) String() string {
	return fmt.Sprintf("%s %s: %s（%s）", f.Func, f.Var, f.Verdict, f.Reason)
}

// OwnerProof 模块级的唯一所有者判定表（函数名 → 变量名 → 判定）。
type OwnerProof struct {
	byFunc map[string]map[string]OwnerFinding
}

// Proven 查询某函数内某变量是否已被证明为唯一所有者。
// 未收录（未在本函数声明/不可追溯）一律视为未证明。
func (p *OwnerProof) Proven(fnName, varName string) bool {
	if p == nil || varName == "" {
		return false
	}
	m := p.byFunc[fnName]
	if m == nil {
		// NIR 函数名可能带包前缀，调用方（inject）已做后缀匹配；
		// 这里再兜底一次后缀匹配，避免标记名与 NIR 名差异导致漏证。
		for name, mm := range p.byFunc {
			if strings.HasSuffix(fnName, "."+name) || strings.HasSuffix(name, "."+fnName) {
				m = mm
				break
			}
		}
	}
	if m == nil {
		return false
	}
	f, ok := m[varName]
	return ok && f.Verdict == OwnerProven
}

// Findings 按函数名/变量名稳定排序返回全部判定。
func (p *OwnerProof) Findings() []OwnerFinding {
	if p == nil {
		return nil
	}
	out := make([]OwnerFinding, 0, 64)
	for _, m := range p.byFunc {
		for _, f := range m {
			out = append(out, f)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Func != out[j].Func {
			return out[i].Func < out[j].Func
		}
		return out[i].Var < out[j].Var
	})
	return out
}

// Summary 统计判定的数量。
func (p *OwnerProof) Summary() (proven, refuted, unknown int) {
	for _, f := range p.Findings() {
		switch f.Verdict {
		case OwnerProven:
			proven++
		case OwnerRefuted:
			refuted++
		default:
			unknown++
		}
	}
	return
}

// FormatOwnerFindings 渲染逐条报告（稳定输出）。
func FormatOwnerFindings(fs []OwnerFinding) string {
	var sb strings.Builder
	for _, f := range fs {
		sb.WriteString("  ")
		sb.WriteString(f.String())
		sb.WriteString("\n")
	}
	return sb.String()
}

// AnalyzeOwnerProof 对模块内每个函数的每个 `val` 绑定做唯一所有者判定。
//
// 依赖 `computeRegionSummaries`（§9.6 跨函数摘要）：被调方返回值是否为
// 「新建对象」由摘要给出，未知被调方保持 Unknown，绝不误证。
func AnalyzeOwnerProof(m *nir.Module) *OwnerProof {
	p := &OwnerProof{byFunc: make(map[string]map[string]OwnerFinding)}
	if m == nil {
		return p
	}
	sums := computeRegionSummaries(m)
	for _, fn := range m.Functions {
		if fn == nil || fn.IsIntrinsic || len(fn.Blocks) == 0 {
			continue
		}
		defs := make(map[int]nir.Instruction)
		names := make(map[int]string)
		varInit := make(map[string]nir.Value)
		bufCall := make(map[int]*nir.CallInst)
		writes := make(map[string][]nir.Value)
		for _, b := range fn.Blocks {
			for _, inst := range b.Instrs {
				for _, d := range inst.Defs() {
					if vr, ok := d.(*nir.VirtualRegister); ok && vr != nil {
						defs[vr.ID] = inst
					}
				}
				if vr, ok := inst.(*nir.ValRefInst); ok && vr.Result != nil {
					names[vr.Result.ID] = vr.Name
				}
				if vd, ok := inst.(*nir.ValDeclInst); ok && vd.Name != "" && vd.Init != nil {
					varInit[vd.Name] = vd.Init
				}
				// 多返回值 sret：`call(buf, ...)` 的第一个实参是缓冲槽。
				if call, ok := inst.(*nir.CallInst); ok && len(call.Args) > 0 {
					if vr, ok := call.Args[0].(*nir.VirtualRegister); ok && vr != nil {
						if _, exists := bufCall[vr.ID]; !exists {
							bufCall[vr.ID] = call
						}
					}
				}
				if w, ok := inst.(*nir.WriteInst); ok && w.Name != "" && w.Val != nil {
					writes[w.Name] = append(writes[w.Name], w.Val)
				}
			}
		}
		c := &ownerCtx{sums: sums, defs: defs, names: names, varInit: varInit,
			bufCall: bufCall, writes: writes}
		out := make(map[string]OwnerFinding)
		for _, b := range fn.Blocks {
			for _, inst := range b.Instrs {
				vd, ok := inst.(*nir.ValDeclInst)
				if !ok || vd.Name == "" || vd.Init == nil {
					continue
				}
				verdict, reason := c.classify(vd.Init, 0, make(map[int]bool))
				// 初值链证不出时，看变量**最终写入**：声明后被重绑定为新建值
				// （`write %x, clone`）时，出口持有的就是这份独占值。全部写入
				// 必须独占（任一路径未知 → 整体未知）；已 move 的变量由
				// IsMoved 在注入/复核阶段排除，与此无关。
				if verdict != OwnerProven {
					if ws := writes[vd.Name]; len(ws) > 0 {
						allProven := true
						lastWhy := ""
						for _, w := range ws {
							v2, why2 := c.classify(w, 0, make(map[int]bool))
							if v2 != OwnerProven {
								allProven = false
								break
							}
							lastWhy = why2
						}
						if allProven {
							verdict, reason = OwnerProven, "重绑定为新建值（"+lastWhy+"）"
						}
					}
				}
				// 同名遮蔽：名字无法唯一定位绑定，保守按 Unknown。
				if prev, dup := out[vd.Name]; dup && (prev.Verdict != OwnerProven || verdict != OwnerProven) {
					out[vd.Name] = OwnerFinding{Func: fn.Name, Var: vd.Name,
						Reason: "同名变量多次声明（无法唯一定位绑定）", Verdict: OwnerUnknown}
					continue
				}
				out[vd.Name] = OwnerFinding{Func: fn.Name, Var: vd.Name, Reason: reason, Verdict: verdict}
			}
		}
		p.byFunc[fn.Name] = out
	}
	return p
}

// ownerCtx 单函数的判定上下文。
type ownerCtx struct {
	sums    map[string]*FuncRegionSummary
	defs    map[int]nir.Instruction
	names   map[int]string
	varInit map[string]nir.Value
	// bufCall 多返回值 sret 缓冲 VR → 写入它的调用（`call(buf, ...)`）。
	bufCall map[int]*nir.CallInst
	// writes 变量名 → 该变量的写入值（`write %x, v`；try_scope 产物槽、
	// 先声明后赋值的普通变量都走这条）。
	writes map[string][]nir.Value
}

// sumFor 按调用点名字查返回摘要：精确名优先，其次唯一的点后缀匹配。
//
// 方法调用在 NIR 里的被调方名可能是短名（`parseValue`），而摘要键是
// `Parser.parseValue`；不匹配会让「区域继承值字段释放」证不出 → 注入器
// 跳过 release → json 的 `val v := self.parseValue()` 每轮泄漏字段资源。
// 后缀匹配必须**唯一**：多个类型有同名方法时保守返回 nil。
func (c *ownerCtx) sumFor(name string) *FuncRegionSummary {
	if s := c.sums[name]; s != nil {
		return s
	}
	var hit *FuncRegionSummary
	n := 0
	for k, s := range c.sums {
		if s == nil {
			continue
		}
		if strings.HasSuffix(k, "."+name) || strings.HasSuffix(name, "."+k) {
			hit = s
			n++
		}
	}
	if n == 1 {
		return hit
	}
	return nil
}

// classify 判定一个初值是否「本函数新建的拥有型对象」。
func (c *ownerCtx) classify(v nir.Value, depth int, seen map[int]bool) (OwnerVerdict, string) {
	if depth > 16 {
		return OwnerUnknown, "绑定回溯过深"
	}
	switch v.(type) {
	case nil:
		return OwnerUnknown, "无初值"
	case *nir.ConstInt, *nir.ConstFloat, *nir.ConstBool,
		*nir.ConstString, *nir.ConstCString:
		return OwnerUnknown, "标量字面量（无容器）"
	}
	vr, ok := v.(*nir.VirtualRegister)
	if !ok || vr == nil {
		return OwnerUnknown, "非 SSA 值"
	}
	if seen[vr.ID] {
		return OwnerUnknown, "绑定环"
	}
	seen[vr.ID] = true
	defer delete(seen, vr.ID)
	// 绑定变量：沿初值继续回溯（move 链）。
	if name, ok := c.names[vr.ID]; ok {
		// 变量在声明后被**重绑定为新建值**（`write %x, clone/new`）：出口时
		// 它持有的是这份新建值，所有权独占。全部写入都必须独占（任一路径
		// 未知 → 整体未知）。典型：`!>` 结果槽写入区间接管值后，mut 形参调用
		// 前克隆并写回变量（memory/75）。
		if ws := c.writes[name]; len(ws) > 0 {
			allProven := true
			lastWhy := ""
			for _, w := range ws {
				v2, why2 := c.classify(w, depth+1, seen)
				if v2 != OwnerProven {
					allProven = false
					break
				}
				lastWhy = why2
			}
			if allProven {
				return OwnerProven, "重绑定为新建值（" + lastWhy + "）"
			}
		}
		placeholder := false
		lastWhy := ""
		if init, ok2 := c.varInit[name]; ok2 && init != v {
			verdict, why := c.classify(init, depth+1, seen)
			if verdict == OwnerProven {
				return verdict, why
			}
			lastWhy = why
			// 占位初值（`val x := 0` / `val mut slot []T = []` 的零槽）随后被
			// `write` 定值：try_scope 产物槽、先声明后赋值都走这条。要求
			// **所有**写入都独占（任一路径未知则整体未知）。
			placeholder = ownerPlaceholderValue(init)
		} else {
			// 无初值声明：ValDecl 对槽 memzero，所有权完全由后续 write 定值
			// （`!>` 错误处理结果槽：成功/回退两条路径各写一次）。
			placeholder = true
		}
		if placeholder {
			if ws := c.writes[name]; len(ws) > 0 {
				for _, w := range ws {
					v2, why2 := c.classify(w, depth+1, seen)
					if v2 != OwnerProven {
						return OwnerUnknown, "写入值来源未知（" + name + "）"
					}
					lastWhy = why2
				}
				return OwnerProven, "写入定值（" + lastWhy + "）"
			}
		}
		return OwnerUnknown, "变量不是本函数新建（形参/外层/未知）" + lastWhy
	}
	if d := c.defs[vr.ID]; d != nil {
		switch x := d.(type) {
		case *nir.ArrNewInst, *nir.StructNewInst, *nir.MapNewInst:
			return OwnerProven, "本函数字面量构造"
		case *nir.CallInst:
			if ownerFreshCtor(x.Func) {
				return OwnerProven, "分配/深克隆运行时调用 " + x.Func
			}
			if s := c.sumFor(x.Func); s != nil {
				if s.Return == RegionSrcFresh || s.Return == RegionSrcNewStatic || s.allNewReturn {
					return OwnerProven, "新建返回值 " + x.Func
				}
				// 所有权往返：被调方直接返回它的第 i 个形参。语言规则要求
				// 实参按值移入（实测：调用后源变量「所有权已转移」），返回
				// 即把同一所有权交回调用方 —— 实参独占 ⇒ 返回值独占。
				if s.Return == RegionSrcParam && s.ReturnParam >= 0 && s.ReturnParam < len(x.Args) {
					if v2, why := c.classify(x.Args[s.ReturnParam], depth+1, seen); v2 == OwnerProven {
						return OwnerProven, "所有权经调用往返 " + x.Func + "（" + why + "）"
					}
				}
			}
			return OwnerUnknown, "调用结果来源未知 " + x.Func
		case *nir.TupleGetInst:
			return c.classifyTupleGet(x, depth, seen)
		case *nir.StructGetInst:
			// 错误元组的成功值：`struct.get %call, value` 的值就是被调方的
			// 返回值。按被调方摘要判定「新建」——否则 `val xs := f() !> {...}`
			// 的区域继承容器永远证不出独占，S7 只能报泄漏。
			if x.Field == "value" {
				if bvr, ok := x.Obj.(*nir.VirtualRegister); ok && bvr != nil {
					if d := c.defs[bvr.ID]; d != nil {
						if call, ok := d.(*nir.CallInst); ok {
							if ownerFreshCtor(call.Func) {
								return OwnerProven, "错误元组成功值来自分配调用 " + call.Func
							}
							if s := c.sumFor(call.Func); s != nil &&
								(s.Return == RegionSrcFresh || s.Return == RegionSrcNewStatic || s.allNewReturn) {
								return OwnerProven, "错误元组成功值新建 " + call.Func
							}
						}
					}
				}
			}
			return OwnerUnknown, "结构体字段来源未知"
		}
	}
	return OwnerUnknown, "分配点不在本函数可追溯范围"
}

// classifyTupleGet 判定多返回值（sret）某个分量是否独占。
//
// 分量来源由被调方的按位置摘要给出（§9.6 MultiReturn）：
//   - 新建（arena/静态新分配）：独占；
//   - 返回形参：按「所有权往返」判定（实参独占 ⇒ 分量独占）；
//   - 字符串分量在 callee 内被 retain：返回的是新 ARC 引用，独占。
func (c *ownerCtx) classifyTupleGet(x *nir.TupleGetInst, depth int, seen map[int]bool) (OwnerVerdict, string) {
	bvr, ok := x.Buffer.(*nir.VirtualRegister)
	if !ok || bvr == nil {
		return OwnerUnknown, "多返回值缓冲不可追溯"
	}
	call := c.bufCall[bvr.ID]
	if call == nil {
		return OwnerUnknown, "多返回值调用不可追溯"
	}
	s := c.sumFor(call.Func)
	if s == nil {
		return OwnerUnknown, "多返回值被调方未知 " + call.Func
	}
	if x.Index < 0 || x.Index >= len(s.MultiReturn) {
		return OwnerUnknown, "多返回值分量超出摘要 " + call.Func
	}
	switch s.MultiReturn[x.Index] {
	case RegionSrcFresh, RegionSrcNewStatic:
		return OwnerProven, "多返回值新建分量 " + call.Func
	case RegionSrcParam:
		p := s.MultiReturnParams[x.Index]
		if p >= 0 && p < len(call.Args) {
			if v2, why := c.classify(call.Args[p], depth+1, seen); v2 == OwnerProven {
				return OwnerProven, "多返回值所有权往返 " + call.Func + "（" + why + "）"
			}
		}
	}
	return OwnerUnknown, "多返回值分量来源未知 " + call.Func
}

// ownerPlaceholderValue 初值是否是「空/常量占位」（随后可能被 write 定值）。
func ownerPlaceholderValue(v nir.Value) bool {
	switch v.(type) {
	case nil, *nir.ConstInt, *nir.ConstFloat, *nir.ConstBool,
		*nir.ConstString, *nir.ConstCString:
		return true
	}
	return false
}

// ownerArenaCtor 在**当前 arena 帧**内分配的构造函数（结果随返回值移交）。
// 其余 ownerFreshCtor 一律落在静态 region（独立新对象）。
func ownerArenaCtor(name string) bool {
	switch name {
	case "nsoar_array_arena_h", "nsoar_struct_arena", "nsoar_struct_arena_nz":
		return true
	}
	return false
}

// ownerFreshCtor 已知「必然返回独立新建对象」的运行时构造函数。
//
// 只收录按定义就分配新对象/深克隆的函数；调用方拿到的是唯一所有权。
func ownerFreshCtor(name string) bool {
	switch name {
	case "nsoar_array_new", "nsoar_array_new_h", "nsoar_array_arena_h",
		"nsoar_array_clone_new",
		"nsoar_map_new", "nsoar_map_clone_h",
		"nsoar_map_keys", "nsoar_map_keys_int", "nsoar_map_keys_h",
		"nsoar_map_keys_int_h", "nsoar_map_values_desc_h",
		"nsoar_struct_new", "nsoar_struct_arena", "nsoar_struct_arena_nz",
		"nsoar_clone_desc", "nsoar_clone_desc_h",
		"nsoar_option_alloc", "nsoar_option_clone",
		"nsoar_closure_new":
		return true
	}
	return false
}
