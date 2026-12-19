package nirgen

import (
	"fmt"
	"os"
	"reflect"
	"strings"

	"Nsoar/core"
	"Nsoar/nir"
	"Nsoar/parser"
	"Nsoar/semantic"
)

// isParamValueType 判断 NIR 参数类型是否需要「可变参数槽 + 所有权释放」：
// 数组、Map、结构体（值语义容器）。字符串走 ARC，句柄/标量不自动释放。
func (t *Translator) isParamValueType(nirType string) bool {
	if isArrayNIRType(nirType) || nirType == "array" {
		return true
	}
	if strings.HasPrefix(nirType, "map") {
		return true
	}
	_, isStruct := t.structFields[nirType]
	return isStruct
}

// registerExternFunction 注册 extern 声明（文档 01_语法/20_extern.md）。
// 与普通函数的差别：**符号名就是声明名**（不加包前缀、不改写），且函数体为空
// （codegen 据此输出 declare，由 C 库提供实现）。
func (t *Translator) registerExternFunction(stmt *parser.FnStmt) {
	fn := nir.NewFunction(stmt.Name.Value, "void")
	if len(stmt.ReturnTypes) == 1 {
		fn.ReturnType = t.nirTypeOfSource(stmt.ReturnTypes[0].Value)
	}
	for i, p := range stmt.Params {
		pt := "i64"
		if p.Type != nil {
			pt = t.nirTypeOfSource(p.Type.Value)
		}
		name := ""
		if p.Name != nil {
			name = p.Name.Value
		}
		// []u8 密集字节缓冲（文档 20_extern.md §13）：C 侧是 uint8_t*，
		// 按数据段指针（i8*）传。调用点负责把句柄解析成数据指针。
		if p.Type != nil && t.isExternBytesType(p.Type.Value) {
			if t.externBytesParams[stmt.Name.Value] == nil {
				t.externBytesParams[stmt.Name.Value] = make(map[int]bool)
			}
			t.externBytesParams[stmt.Name.Value][i] = true
			pt = "i8*"
		}
		// C 回调（文档 20_extern.md §14）：fn 形参在 C 侧是裸函数指针（i8*）。
		// 调用点把具名函数取**代码地址**传（PtrToIntInst），不走闭包对象 ABI。
		if p.Type != nil && strings.HasPrefix(p.Type.Value, "fn_") {
			if t.externCallbackParams[stmt.Name.Value] == nil {
				t.externCallbackParams[stmt.Name.Value] = make(map[int]bool)
			}
			t.externCallbackParams[stmt.Name.Value][i] = true
			pt = "i8*"
		}
		// out 出参（文档 20_extern.md §15）：C 侧是 T**，调用点传实参变量的
		// 槽地址。复用 mut 形参 ABI（按引用传递，NIR Param.IsMut → codegen 发
		// `T**`）：C 往槽里写句柄后，调用方原变量就持有值。
		if p.IsOut {
			if t.externOutParams[stmt.Name.Value] == nil {
				t.externOutParams[stmt.Name.Value] = make(map[int]bool)
			}
			t.externOutParams[stmt.Name.Value][i] = true
			fn.AddMutParam(name, t.normalizeConcurrencyType(pt))
			continue
		}
		fn.AddParam(name, t.normalizeConcurrencyType(pt))
	}
	// 空函数体 + 非 intrinsic：codegen 走「declare」分支（见 emitFunction）。
	t.module.AddFunction(fn)
	t.externFuncs[stmt.Name.Value] = true
}

// isExternBytesType 源码类型名是否为「[]u8 密集字节缓冲」（extern 边界的
// 唯一允许数组形态）。
func (t *Translator) isExternBytesType(src string) bool {
	s := strings.TrimSpace(src)
	return s == "[]u8" || s == "[]byte" || s == "[]uint8"
}

// registerFunction 注册函数签名
func (t *Translator) registerFunction(stmt *parser.FnStmt) {

	// 多返回值（sret ABI）：额外首参 __retptr i8*。
	// 无错误组时返回 void；与 !E 组合时返回 i16 错误索引（0 = 成功，
	// 成功值时各槽已写入调用方缓冲）。
	multiRet := len(stmt.ReturnTypes) > 1
	retType := "void"
	if len(stmt.ReturnTypes) > 0 && !multiRet {
		typeName := stmt.ReturnTypes[0].Value
		// 检查是否是已知类型名（结构体、枚举、类型别名等）
		retType = t.nirTypeOfSource(typeName)
	}
	// 记录「NIR 函数名 → 源码枚举返回类型」：纯标签枚举的 NIR 类型是 i64，
	// 调用点 `val d := e.flip()` 必须靠源码名才能把 d 识别为枚举（D332）。
	// （实际的登记在下面 AddFunction 之后，那里名字才最终确定）

	// 错误类型
	errType := ""
	if stmt.ErrorType != nil {
		switch e := stmt.ErrorType.(type) {
		case *parser.Identifier:
			errType = e.Value
			if mapped, ok := t.typeNames[errType]; ok {
				errType = mapped
			}
		case *parser.UnionTypeExpr:
			// 联合错误类型：合并类型名
			var parts []string
			for _, typ := range e.Types {
				typeName := typ.Value
				if mapped, ok := t.typeNames[typeName]; ok {
					typeName = mapped
				}
				parts = append(parts, typeName)
			}
			errType = strings.Join(parts, "|")
		}
	}

	// 多返回值 + 错误组：返回值是 i16 错误索引（成功 0），
	// 成功值通过 __retptr 传出；不能再用单值错误元组。
	if multiRet && errType != "" {
		retType = "i16"
	}

	// 单返回值 + 错误组：返回值变为元组 {T, i16}
	// 元组结构体名: __tuple_{retType}_i16
	if errType != "" && !multiRet {
		tupleName := "__tuple_" + retType + "_i16"
		// value 槽固定 8 字节；纯失败函数（fn f() !E）没有成功值，槽用 i64 占位
		valueSlotType := retType
		if valueSlotType == "void" {
			valueSlotType = "i64"
		}
		// 注册元组结构体类型
		t.typeNames[tupleName] = tupleName
		t.structFields[tupleName] = map[string]string{
			"value": valueSlotType,
			"error": "i16",
		}
		t.structFieldIndices[tupleName] = map[string]int{
			"value": 0,
			"error": 1,
		}
		retType = tupleName
	}

	retType = t.normalizeConcurrencyType(retType)
	fn := nir.NewFunction(stmt.Name.Value, retType)
	t.curFnName = fn.Name
	fn.ErrorType = errType
	fn.IsExport = isExported(stmt.Name.Value) || stmt.Name.Value == "main"
	fn.IsIntrinsic = stmt.IsIntrinsic
	fn.LinkName = stmt.LinkName
	// 运行时热路径强制内联（见 nir.Function.AlwaysInline）。
	//
	// 这些函数每个都在热循环里被调用千万次，且体积超过 ThinLTO 的默认
	// import 阈值 → 跨模块不内联 → 每次付真实 call 开销。实测 trees
	// 7000 万节点因此比 Rust 慢 1.6x（Rust 的等价 Vec::push 被完全内联）。
	fn.AlwaysInline = alwaysInlineRuntimeFns[stmt.LinkName] ||
		alwaysInlineNamedFns[stmt.Name.Value]
	if multiRet {
		var types []string
		for _, rt := range stmt.ReturnTypes {
			types = append(types, t.nirTypeOfSource(rt.Value))
		}
		fn.MultiRetTypes = types
	}
	// 源码位置（调试信息）
	pos := stmt.GetPos()
	fn.Line = pos.Line
	fn.File = pos.File

	if multiRet {
		fn.AddParam("__retptr", "i8*")
	}
	// 如果有接收者，添加 self 参数
	if stmt.Receiver != nil {
		selfType := "i64"
		if stmt.Receiver.TypeName != nil {
			selfType = t.nirTypeOfSource(stmt.Receiver.TypeName.Value)
		}
		fn.AddParam("self", selfType)
	}

	// 只读参数的静态判定（MAL §3.7.4「区间静止」）：函数体内不写入、
	// 不转移所有权 → codegen 可在入口解析一次句柄并缓存数据段指针
	// （direct_load），热循环/递归里每次 a[i] 不再重新 deref。
	//
	// 判定键与调用点/语义层一致（见 translateFunction 的 effectName 推导）：
	// 泛型特化名查不到效果表时回退源码名。
	roEffectName := stmt.Name.Value
	if src := t.fnSourceNames[stmt.Name.Value]; src != "" {
		roEffectName = src
	}
	selfOffRO := 0
	if stmt.Receiver != nil && stmt.Receiver.Name != nil {
		selfOffRO = 1
	}

	// 惰性计算：只在遇到 `mut []T` 形参时才走一遍函数体
	// （collectAssignedNames 是反射遍历，不便宜）。
	var mutArrAssigned map[string]bool
	for i, p := range stmt.Params {
		paramType := "i64"
		if p.Type != nil {
			// 枚举 → i64、类型别名 → 目标类型（nirTypeOfSource 内已排除结构体）
			paramType = t.nirTypeOfSource(p.Type.Value)
		}
		norm := t.normalizeConcurrencyType(paramType)
		readonly := p.IsMut == false && t.isReadOnlyParam != nil &&
			t.isReadOnlyParam(roEffectName, i+selfOffRO)
		if p.IsMut {
			// `mut` 参数按引用传递（D309）：codegen 把类型写成 T**，
			// 函数入口 alloca 后 store 进来，函数体内照常按名字 load/store。
			fn.AddMutParam(p.Name.Value, norm)
			// **身份单元伴生参数（MAL §3.2 扩展）**：`mut` 数组形参额外
			// 收一个 `i8* <name>__cell`，= 该数组的身份单元地址。
			//
			// 函数体内每次数组访问原本要 `load 句柄 → handleToPtr`（查
			// arena 表 + 查块表，约 10 条指令）。单元地址在数组生命周期内
			// **恒定**（扩容只改写单元内容，§3.2），所以与只读数组的
			// `(dp,len)` ABI 同构：调用点解析一次，递归链直传，零解析。
			//
			// 与只读 ABI 的唯一差异：可变数组的数据指针会变，所以锚定
			// 单元而不是数据指针。语义等价性：
			//   arrayDataFromCell(cellOf(h)) ≡ arrayDataH(h)（含 h == 0）。
			//
			// 排除条件与只读拆参一致（都实测踩过）：
			//   - 形参被返回：返回位置需要句柄本身；
			//   - 函数有函数指针参数：延迟翻译时机不同步；
			//   - 形参在函数体内被**整体重绑定**：句柄换了，单元缓存失效。
			if !t.noCellParam && isArrayNIRType(norm) &&
				stmt.LinkName == "" && !stmt.IsIntrinsic &&
				!paramReturnedInBody(stmt, p.Name.Value) &&
				!t.hasFuncPtrParam(stmt) {
				if mutArrAssigned == nil {
					mutArrAssigned = collectAssignedNames(stmt.Body)
				}
				if !mutArrAssigned[p.Name.Value] {
					cellName := p.Name.Value + "__cell"
					fn.AddParam(cellName, "i8*")
					fn.Params[len(fn.Params)-1].CellFor = p.Name.Value
					if t.cellByFunc == nil {
						t.cellByFunc = make(map[string]map[int]string)
					}
					if t.cellByFunc[fn.Name] == nil {
						t.cellByFunc[fn.Name] = make(map[int]string)
					}
					// 按**源码形参下标**登记（调用点基准一致）
					t.cellByFunc[fn.Name][i] = p.Name.Value
				}
			}
		} else if readonly && isArrayNIRType(norm) &&
			!paramReturnedInBody(stmt, p.Name.Value) &&
			!paramOwnershipOpInBody(stmt, p.Name.Value) &&
			!t.hasFuncPtrParam(stmt) {
			// **direct_load ABI（MAL §3.7.4）**：只读数组形参拆成
			// `(dp: i8*, ln: i64)` 两个物理参数。
			//
			// 为什么：句柄 ABI 下每个递归帧入口都要 `nsoar_handle_to_ptr`
			// （查 arena 表 + 查块表）再读 len。trees 的 walk 每节点一次，
			// 实测占其耗时的一半以上。Go 的切片正是 (ptr,len,cap) 三元组，
			// 所以它的递归遍历没有这笔开销。
			//
			// 区间静止（EffectReadOnly）保证函数体内不写入该数组、不转移
			// 所有权、长度不变 —— 因此提前解析一次并按值传递是安全的。
			//
			// 三个排除条件（都已实测踩到）：
			//   - **形参被返回**（`r> arr`）：返回位置需要句柄（所有权
			//     身份），拆分后只剩数据段指针。`fn pick<T>(a T,b T):T
			//     { r> b }` 特化为数组时返回指针 → 调用方当句柄用（越界）。
			//   - **函数体对该形参调用 .clone()/.move()/.share()**：这三个
			//     操作的运行时实现要的是句柄，数据指针会被当句柄头读长度
			//     （实测 `fn f(x []i64) { val y := x.clone() }` 长度读成 0
			//     且普通构建段错误）。
			//   - **函数有函数指针参数**（高阶函数）：这类函数走延迟翻译
			//     （delayedFuncDefs），形参改写与调用点展开的时机不同步，
			//     实测 `Map(arr, f)` 定义侧拆了、调用侧没拆 → 参数个数
			//     不匹配。高阶函数不在热递归路径上，保守不做。
			fn.AddParam(p.Name.Value+"__dp", "i8*")
			fn.AddParam(p.Name.Value+"__ln", "i64")
			// **不**给这两个参数打 IsReadOnly：那个标记会让 codegen
			// 在入口对它们再跑一次「解析句柄 + 读 len」，而它们本身
			// 已经是解析好的指针与长度。
			if t.directArrByFunc == nil {
				t.directArrByFunc = make(map[string]map[int]string)
			}
			if t.directArrByFunc[fn.Name] == nil {
				t.directArrByFunc[fn.Name] = make(map[int]string)
			}
			// 按**源码形参下标**登记（不含 self / __retptr）：
			// 调用点用 `i`（源码下标）查，两处基准一致。
			t.directArrByFunc[fn.Name][i] = p.Name.Value
		} else {
			fn.AddParam(p.Name.Value, norm)
			// S8-A：拥有型形参契约（调用方交出所有权）。与 ABI 同源：
			// 非只读、非 mut、类型是拥有型（数组/Map/移动结构体/带载荷枚举/
			// Option）。字符串是 ARC，不进入独占令牌集合。
			fn.Params[len(fn.Params)-1].Owned = !readonly && t.paramTypeOwnsToken(norm)
		}
	}

	// 泛型函数：存储定义，不立即注册到模块
	if len(stmt.TypeParams) > 0 {
		t.genericFuncs[stmt.Name.Value] = stmt
		// 声明文件：特化在调用点进行，需要据此还原文件上下文（见 fnFiles）
		if t.currentFile != "" {
			t.fnFiles[stmt.Name.Value] = t.currentFile
		}
		return
	}

	// 检查是否是函数重载（同名函数，不同参数类型）
	// 如果已存在同名函数，给函数名加上参数类型后缀。
	// linkname 函数除外：它的符号名由 linkname 决定，加后缀会让实现落到
	// `xxx_i8ptr_i8ptr` 上，而 ABI 调用点仍按 linkname 找原名（D218）。
	existingFn := t.module.GetFunction(fn.Name)
	if stmt.LinkName != "" {
		// linkname：删掉注册阶段留下的空骨架，只保留下面这个定义对象。
		// 不加参数后缀（符号名由 linkname 决定），也不保留骨架——否则 IR
		// 里先输出 declare，随后定义被 isAlreadyDeclared 挡住（D218）。
		if existingFn != nil {
			t.module.RemoveFunction(fn.Name)
			existingFn = nil
		}
		t.module.AddFunction(fn)
	} else if existingFn != nil && len(fn.Params) > 0 {
		// 构建参数类型后缀
		suffix := ""
		for _, p := range fn.Params {
			suffix += "_" + p.Type
		}
		fn.Name = fn.Name + suffix
	}

	if stmt.LinkName == "" {
		t.module.AddFunction(fn)
	}
	// 根标识符是「只读借用形参」还是「拥有所有权的形参」。
	// 形参序号与语义层参数效果表一致（self/__retptr 不在其中）。
	paramNames := make([]string, 0, len(stmt.Params))
	for _, p := range stmt.Params {
		paramNames = append(paramNames, p.Name.Value)
	}
	t.fnParamNames[fn.Name] = paramNames
	// 源码形参类型（D381）：调用实参位置的泛型枚举上下文推断用。
	srcParamTypes := make([]string, 0, len(stmt.Params))
	for _, p := range stmt.Params {
		if p.Type != nil {
			srcParamTypes = append(srcParamTypes, p.Type.Value)
		} else {
			srcParamTypes = append(srcParamTypes, "")
		}
	}
	t.fnParamSrcTypes[fn.Name] = srcParamTypes
	if _, exists := t.fnSourceNames[fn.Name]; !exists {
		t.fnSourceNames[fn.Name] = stmt.Name.Value
	}
	// direct_load ABI 的调用点查表：泛型特化的实参在 specializeFunction
	// **之前**处理，那时调用点的 funcName 还是源码名。这里补一份按源码名
	// 的登记，使特化函数与源名都能命中同一张拆分表。
	if da := t.directArrByFunc[fn.Name]; len(da) > 0 {
		if src := stmt.Name.Value; src != "" && src != fn.Name {
			if t.directArrByFunc[src] == nil {
				t.directArrByFunc[src] = make(map[int]string)
			}
			for idx, pname := range da {
				t.directArrByFunc[src][idx] = pname
			}
		}
	}
	// 记录「NIR 函数名 → 源码枚举返回类型」（D332）：纯标签枚举的 NIR 类型
	// 是 i64，调用点 `val d := e.flip()` 只能靠源码名把 d 识别为枚举。
	if len(stmt.ReturnTypes) > 0 && !multiRet {
		srcRet := stmt.ReturnTypes[0].Value
		if _, isEnum := t.structFieldIndices[srcRet]; isEnum {
			if _, isStruct := t.structFields[srcRet]; !isStruct {
				t.fnEnumReturns[fn.Name] = srcRet
			}
		} else if t.isPayloadEnumTagged(t.nirTypeOfSource(srcRet)) ||
			t.isPayloadEnum(srcRet) {
			// 带载荷枚举：NIR 类型是 `Xxx_tagged`，方法按源码枚举名登记，
			// 同样需要把调用结果识别为枚举（否则方法解析成 `Xxx_tagged.m`）。
			t.fnEnumReturns[fn.Name] = srcRet
		}
	}
}

// translateFunction 翻译函数体
// fnContextOf 查函数名对应的「声明处包名 + 源文件」。
//
// 特化名（`pkg.Name_i64`、`pkg.Name_i64_dyn`）按前缀剥离后缀查基名：
// 特化体与基函数在同一文件，包内短名解析规则完全相同。
// 主程序函数的包名是空串，因此用 ok 而不是「值非空」判断。
func (t *Translator) fnContextOf(name string) (string, string, bool) {
	if name == "" {
		return "", "", false
	}
	if p, ok := t.fnPkgs[name]; ok {
		return p, t.fnFiles[name], true
	}
	// 特化名：去掉 `_<类型实参…>` 后缀再查基名（类型实参本身可能含下划线，
	// 从最长前缀往回退，取最长命中）。
	for i := len(name) - 1; i > 0; i-- {
		if name[i] != '_' {
			continue
		}
		if p, ok := t.fnPkgs[name[:i]]; ok {
			return p, t.fnFiles[name[:i]], true
		}
	}
	return "", "", false
}

func (t *Translator) translateFunction(stmt *parser.FnStmt) {
	if stmt.Body == nil {
		return
	}

	// 还原「函数所属包/文件」上下文。
	//
	// translateFunction 会在**调用点**被递归调用（泛型特化、_dyn 高阶特化、
	// 闭包体），此时 currentPkg/currentFile 是调用方的。而函数体里的短名
	// 引用必须按**声明处**解析：包内私有函数 `partition3By` 要映射成
	// `pkg._f<hash>_name`，共享名要加 `pkg.` 前缀。
	// 不还原就会拼出从未注册的符号（IR 只剩 declare → 链接期 undefined）。
	// 未登记的（主程序函数）不改动，保持调用方窗口。
	if pkg, file, ok := t.fnContextOf(stmt.Name.Value); ok {
		savedPkg, savedFile := t.currentPkg, t.currentFile
		t.currentPkg = pkg
		if file != "" {
			t.currentFile = file
		}
		defer func() { t.currentPkg, t.currentFile = savedPkg, savedFile }()
	}

	// 切到本函数专属的语义 marker 表（泛型特化体）。
	//
	// 泛型函数体在主分析里被跳过，节点在 markers 主表里没有任何记录；特化
	// 体的标记由 AnalyzeSpecializedFunc 补算并放在独立表（多实例共享同一份
	// AST，NodeID 相同，不能合并）。不切换 → 特化体内所有 `t.markers.Get(id)`
	// 落空 → 逃逸/Ownership 退回「堆」，本该是栈本体的 `val mut seg :=
	// Bound{...}` 变成 `struct.new` 堆分配，令牌无归宿，S8-A 误报泄漏
	// （实测 sort.sortBy_i64_dyn 的「重绑覆盖仍存活的令牌」）。
	if m := t.specMarkerOf(stmt.Name.Value); m != nil {
		savedMarkers := t.markers
		t.markers = m
		defer func() { t.markers = savedMarkers }()
	}

	// 合流块状态不得跨函数泄漏（短路/if 表达式的后续块属于上一个函数）。
	// 但特化/闭包会在**翻译调用点实参的过程中**递归进入本函数，结束时必须
	// 把调用点的合流块还回去，否则外层会把后续指令写回已终结的旧块。
	savedMergeBlock := t.switchMergeBlock
	t.switchMergeBlock = nil
	defer func() { t.switchMergeBlock = savedMergeBlock }()
	// 循环独占释放动作按**函数体**隔离：特化函数在循环体内的调用点翻译，
	// 其 return 不能释放调用点所在循环的快照（那些属于外层函数）。
	savedLoopReturnDrops := t.loopReturnDrops
	t.loopReturnDrops = nil
	defer func() { t.loopReturnDrops = savedLoopReturnDrops }()
	savedOwnedParamSlots := t.fnOwnedParamSlots
	savedExitSlotReleases := t.fnExitSlotReleases
	savedTrySlots := t.fnTrySlots
	savedTryMoved := t.fnTryMoved
	t.fnOwnedParamSlots = make(map[string]bool)
	t.fnExitSlotReleases = nil
	t.fnTrySlots = nil
	t.fnTryMoved = make(map[string]bool)
	defer func() {
		t.fnOwnedParamSlots = savedOwnedParamSlots
		t.fnExitSlotReleases = savedExitSlotReleases
		t.fnTrySlots = savedTrySlots
		t.fnTryMoved = savedTryMoved
	}()
	// 循环嵌套深度按函数体隔离（safepoint 只发最外层循环）。
	savedLoopNest := t.loopNest
	t.loopNest = 0
	defer func() { t.loopNest = savedLoopNest }()
	// §5.3：词法声明序号按函数隔离（析构段逆序验证用）。
	savedDeclOrder := t.declOrder
	t.declOrder = 0
	savedDeclOrders := t.declOrders
	t.declOrders = make(map[string]int)
	savedCurFn := t.curFnName
	t.curFnName = ""
	defer func() { t.declOrder, t.declOrders, t.curFnName = savedDeclOrder, savedDeclOrders, savedCurFn }()

	// 通道克隆/释放身份追踪按**函数**隔离（见 translator_call.go 的 clone/recv）。
	savedClonedChans, savedReleasedChans := t.clonedChans, t.releasedChans
	t.clonedChans = make(map[string]bool)
	t.releasedChans = make(map[string]bool)
	defer func() { t.clonedChans, t.releasedChans = savedClonedChans, savedReleasedChans }()

	// 函数级 varAliases 隔离：迭代变量别名（__x_N）等翻译期临时映射
	// 不得泄漏到后续函数（否则新函数同名参数会解析成他人局部变量）。
	savedAliases := t.varAliases
	t.varAliases = make(map[string]string)
	defer func() { t.varAliases = savedAliases }()

	// 函数级 matchBindings 隔离：match 载荷绑定按**源码名**登记
	// （matchBindings[b.Value]），不隔离会让前一函数的绑定名把后一函数的
	// 同名局部误判成借用视图 → 无谓深克隆。实测 enum/60：`Node.Call(n, a)`
	// 的模式绑定名 `a` 泄漏到 main，`main` 里同名数组 `a` 作为枚举载荷时
	// 被克隆，源本体无人释放（S8-A L1）。
	savedMatchBindings := t.matchBindings
	t.matchBindings = make(map[string]bool)
	defer func() { t.matchBindings = savedMatchBindings }()

	// 函数级 stackVarNames 隔离：前一函数的同名局部不能把后一函数的
	// 堆本体变量误判成栈内联（否则赋值会复制到栈并释放堆本体）。
	savedStackVars := t.stackVarNames
	t.stackVarNames = make(map[string]bool)
	defer func() { t.stackVarNames = savedStackVars }()

	// 函数级 varMarkers 隔离：使用点按变量名查声明 marker（视图 ForceCopy /
	// Ownership 等）。声明点在建表时登记。
	savedVarMarkers := t.varMarkers
	t.varMarkers = make(map[string]*semantic.NodeMarker)
	defer func() { t.varMarkers = savedVarMarkers }()

	// 循环 safepoint 标志：仅任务可达函数插入（延迟翻译/泛型特化会
	// 递归进入本函数，必须保存恢复）
	savedSP := t.emitSafepoint
	t.emitSafepoint = t.safepointFuncs[stmt.Name.Value] && os.Getenv("NSOAR_SAFEPOINT") != "0"
	defer func() { t.emitSafepoint = savedSP }()

	// 函数级 varTypes 隔离：参数/局部的类型记录不跨函数泄漏
	// （此前 varTypes 全局不清——前一函数的参数名会让后一函数闭包的
	//  字段访问（如 cap.n 中的 n）被误判为捕获变量）
	savedVarTypes := make(map[string]string, len(t.varTypes))
	for k, v := range t.varTypes {
		savedVarTypes[k] = v
	}
	// arena 描述符/分配深度同样是函数级状态：前一函数的同名局部
	// 不得污染后一函数（否则参数被误判为 arena 值 → 错误克隆/回卷）
	savedArenaDescs := make(map[string]arenaDesc, len(t.arenaDescs))
	for k, v := range t.arenaDescs {
		savedArenaDescs[k] = v
	}
	// varEnumNames 与 varTypes 同属函数级状态：前一函数的枚举变量名必须
	// 隔离出去，否则后一函数里同名局部（`x T`，T=int）会被误认成枚举，
	// 方法调用解析成 `Node.toString`（IR 引用未定义符号）。
	savedVarEnumNames := make(map[string]string, len(t.varEnumNames))
	for k, v := range t.varEnumNames {
		savedVarEnumNames[k] = v
	}
	savedArenaDepths := make(map[string]int, len(t.arenaValDepth))
	for k, v := range t.arenaValDepth {
		savedArenaDepths[k] = v
	}
	defer func() {
		for k := range t.varTypes {
			if _, existed := savedVarTypes[k]; !existed {
				delete(t.varTypes, k)
			}
		}
		/* 还要**覆盖回原值**：嵌套翻译（泛型特化体转译）会写入自己的参数名，
		 * 与外层同名局部撞车时只删新增键不够——外层变量的类型会被改掉。
		 * 实测：`val c := net.Connect(...)!` 之后调用 `fmt.Sprintf3(..., "s")`
		 * 会特化 fmt 的泛型体，其参数 `c V`（V=string）覆盖调用方的 `c` →
		 * 后续 `c.Close()` 被翻成 `string.Close` → IR 引用未定义函数
		 * （`use of undefined value '@string_Close'`，链接期报错）。
		 * std 参数名都是 a/b/c/f/n/s 这类常用名，用户极易撞上。 */
		for k, v := range savedVarTypes {
			t.varTypes[k] = v
		}
		for k := range t.arenaDescs {
			if _, existed := savedArenaDescs[k]; !existed {
				delete(t.arenaDescs, k)
			}
		}
		for k, v := range savedArenaDescs {
			t.arenaDescs[k] = v
		}
		for k := range t.arenaValDepth {
			if _, existed := savedArenaDepths[k]; !existed {
				delete(t.arenaValDepth, k)
			}
		}
		for k, v := range savedArenaDepths {
			t.arenaValDepth[k] = v
		}
		for k := range t.varEnumNames {
			if _, existed := savedVarEnumNames[k]; !existed {
				delete(t.varEnumNames, k)
			}
		}
		for k, v := range savedVarEnumNames {
			t.varEnumNames[k] = v
		}
		t.retArenaDepth = -2
	}()

	// mut 形参名同样是函数级状态：清空后由本函数的形参循环重新填充。
	// 若不清空，前一函数的 mut 形参名会让后一函数的同名局部变量被误判为
	// 「mut 形参」而跳过 arena 晋升（静默的内存错误）。
	savedMutParamNames := t.mutParamNames
	t.mutParamNames = make(map[string]bool)
	defer func() { t.mutParamNames = savedMutParamNames }()

	// 查找已注册的函数
	fn := t.module.GetFunction(stmt.Name.Value)
	if fn == nil {
		return
	}

	// 检查是否有函数指针参数（高阶函数）。
	// 闭包对象参数（objectFnParams）运行时接收对象，无需延迟/静态映射。
	hasFuncPtrParam := false
	for _, p := range stmt.Params {
		if p.Type != nil && strings.HasPrefix(p.Type.Value, "fn_") &&
			!t.objectFnParams[stmt.Name.Value][p.Name.Value] {
			hasFuncPtrParam = true
			break
		}
	}

	// 如果有函数指针参数，延迟翻译（等到调用时设置 funcPtrMapping）
	if hasFuncPtrParam {
		// 存**副本**而不是 AST 指针：impl 块在 translateFunction 返回后会把
		// 接收者类型名从 `Once` 还原成 `self`（见 translator.go 的 impl 循环），
		// 延迟体到那时才翻译，就会把 `self` 当成类型名去解析方法，发射出
		// `self_state_Load` 这种不存在的符号（D306）。
		// Receiver 是共享指针，必须连它一起复制。
		pinned := *stmt
		if stmt.Receiver != nil {
			rc := *stmt.Receiver
			pinned.Receiver = &rc
		}
		t.delayedFuncDefs[stmt.Name.Value] = &pinned
		// 方法名在这里是 `Type.Method`（点），而调用点解析出的 NIR 名是
		// `Type_Method`（下划线）。不登记别名的话延迟体永远不会被翻译，
		// 调用点只剩一条 declaration → 链接期 undefined symbol（D306）。
		// 自由函数两边同名，不受影响。
		if strings.Contains(stmt.Name.Value, ".") {
			t.delayedFuncDefs[strings.ReplaceAll(stmt.Name.Value, ".", "_")] = &pinned
		}
		return
	}

	// 记录参数类型到 varTypes
	// 如果有接收者，先记录 self 参数
	if stmt.Receiver != nil {
		selfType := "i64"
		if stmt.Receiver.TypeName != nil {
			recvName := stmt.Receiver.TypeName.Value
			if mapped, ok := t.typeNames[recvName]; ok {
				selfType = mapped
			} else {
				// 检查是否是泛型类型（如 Result<int> → Result_int）
				baseName, typeArgs := parseGenericName(recvName)
				if len(typeArgs) > 0 {
					specializedName := baseName + "_" + strings.Join(typeArgs, "_")
					if mapped, ok := t.typeNames[specializedName]; ok {
						selfType = mapped
					} else {
						selfType = recvName
					}
				} else {
					selfType = recvName
				}
			}
			selfType = t.nirTypeOfSource(selfType)
		}
		t.varTypes["self"] = selfType
	}

	for _, p := range stmt.Params {
		paramType := "i64"
		isEnumParam := false
		if p.Type != nil {
			// 枚举 → i64、类型别名 → 目标类型（与函数签名注册保持一致，
			// 否则函数体内按别名生成 i8* 算术指令）
			paramType = t.nirTypeOfSource(p.Type.Value)
			// 枚举形参：记下源码枚举名，供方法调用解析 `Enum.method`
			if _, isEnum := t.structFieldIndices[p.Type.Value]; isEnum {
				if _, isStruct := t.structFields[p.Type.Value]; !isStruct {
					t.varEnumNames[p.Name.Value] = p.Type.Value
					isEnumParam = true
				}
			}
		}
		// 非枚举形参必须显式清除同名残留：嵌套翻译（特化/闭包）与外层变量
		// 同名时，残留的枚举名会让 `x int` 被当成枚举 → 方法解析成
		// `Node.toString`（IR 引用未定义符号）。
		if !isEnumParam {
			if en := t.enumNameFromNIRType(paramType); en != "" {
				t.varEnumNames[p.Name.Value] = en
				isEnumParam = true
			} else {
				delete(t.varEnumNames, p.Name.Value)
			}
		}
		t.varTypes[p.Name.Value] = paramType
		// 形参的声明 marker（拥有型/析构/视图状态）登记到按名映射。
		if t.markers != nil {
			if m := t.markers.Get(p.Name.GetID()); m != nil {
				t.varMarkers[p.Name.Value] = m
				if m.VarName != "" {
					t.varMarkers[m.VarName] = m
				}
			}
		}
		// 记录函数指针参数的返回类型（fn_<count>_<ret> 格式）
		if strings.HasPrefix(paramType, "fn_") {
			t.funcPtrRetTypes[p.Name.Value] = fnReturnType(paramType)
		}
	}
	// direct_load ABI 的形参别名表：函数体内对 `<name>` 的 val_ref 改为
	// 直接读 `<name>__dp`（数据段指针），长度访问读 `<name>__ln`。
	// 保存/恢复：嵌套翻译（泛型特化、闭包体）不得继承外层别名表。
	savedDirectAlias := t.directArrAlias
	t.directArrAlias = nil
	defer func() { t.directArrAlias = savedDirectAlias }()
	if da := t.directArrByFunc[fn.Name]; len(da) > 0 {
		m := make(map[string][2]string, len(da))
		for _, name := range da {
			m[name] = [2]string{name + "__dp", name + "__ln"}
		}
		t.directArrAlias = m
	}
	// 身份单元伴随参数的别名表（同 directArrAlias 的保存/恢复语义）：
	// 调用点遇到「实参就是本函数的同名 mut 数组形参」时直接传该 cell
	// 参数，递归链零解析。
	savedCellAlias := t.cellAlias
	t.cellAlias = nil
	defer func() { t.cellAlias = savedCellAlias }()
	if ca := t.cellByFunc[fn.Name]; len(ca) > 0 {
		m := make(map[string]string, len(ca))
		for _, name := range ca {
			m[name] = name + "__cell"
		}
		t.cellAlias = m
	}

	// 创建 entry 基本块
	entry := fn.NewBlock("entry")

	// 函数内会被重新赋值的参数：参数本身是 SSA 值，不能写入，因此建立
	// 同名别名的局部槽（`x = ...` 通过 WriteInst 写槽）。
	//  - 非只读数组参数：push/remove 可能 realloc，槽持有数组（调用方已 move）；
	//  - 非只读 Map/结构体参数：可能被整体重新赋值，槽保存最新持有值；
	//    语义层把作用域收尾的释放标记也挂在这个槽名上（见 analyzeFn）；
	//  - 标量/字符串等参数被直接赋值：槽保存参数值的副本。
	//
	// 只读判定必须与调用点/语义层用同一个键：泛型特化名查不到效果表，
	// 用源码名（fnSourceNames）查询。
	assignedParams := collectAssignedNames(stmt.Body)
	effectName := fn.Name
	// NIR 函数名带包前缀（`collections.ContainsInt`），而**根包**自身的
	// 形参效果表按源码名（`ContainsInt` / `Type.method`）登记 → 先去掉
	// 当前包前缀再查，否则集合/正则等根包函数的所有形参都被保守判成
	// 「拥有型」，被调方又不释放 → L4/真实泄漏（nsoar std 实测）。
	if t.currentPkg != "" && strings.HasPrefix(effectName, t.currentPkg+".") {
		effectName = strings.TrimPrefix(effectName, t.currentPkg+".")
	}
	if src := t.fnSourceNames[fn.Name]; src != "" {
		effectName = src
	}
	var paramSlots []string
	// 方法的形参效果表含 self 于下标 0，而 stmt.Params 不含 self（self 在
	// stmt.Receiver）→ 查效果时形参下标要 +1。漏掉会让第 i 个形参查到
	// 前一个（或 self）的效果：`fn self f(pn, body)` 的 body(#1) 查到 pn(#1)
	// → 只读 body 被误判非只读 → 建 __mut_param 槽并在函数尾释放借用视图
	// （D381 实测：递归遍历崩溃）。
	selfOff := 0
	if stmt.Receiver != nil && stmt.Receiver.Name != nil {
		selfOff = 1
	}
	for i, p := range stmt.Params {
		paramType := t.varTypes[p.Name.Value]
		isArray := isArrayNIRType(paramType) || paramType == "array"
		ei := i + selfOff
		readonly := t.isReadOnlyParam != nil && t.isReadOnlyParam(effectName, ei)
		// `mut` 参数（D309）已经**按引用传递**（形参本身是指向调用方槽的
		// 指针，codegen 在入口把它落成本地槽），不需要再建 __mut_param_ 槽
		// ——那会变成两层间接，且写回只落在本地。
		if p.IsMut || (t.isMutParam != nil && t.isMutParam(effectName, ei)) {
			// `mut` 数组形参：函数体内对它的 push 必须走 arena bump 路径。
			//
			// 调用点已保证「传进来的 arena 数组会被晋升成堆副本」
			// （promoteArenaArgForMut），但那只处理了「调用方是局部 arena」。
			// 若形参在本函数内 push，而 varRegion 里没有它（形参不是局部变量），
			// pushArena=false → 走 nsoar_array_push 的 realloc 路径。对堆副本
			// 这是对的；但对**已经是 arena 的实参**（如 trees 的递归 build，
			// 数组全程留在作用域 arena）就会触发 realloc arena 内存 → 堆损坏。
			//
			// 更重要的是性能：形参不标记 arena 时，push 进去的结构体字面量
			// 也走 nsoar_struct_new（每个元素一次 malloc）。trees 实测 7000 万
			// 次 malloc，drop 时再 7000 万次 free，占总耗时 74%。
			//
			// 标记后：push 走 push_arena、结构体走 struct_arena，整个树在
			// 调用方的 arena 帧里，作用域回滚一次性回收。
			if isArray {
				t.varRegion[p.Name.Value] = true
				if t.mutParamNames == nil {
					t.mutParamNames = make(map[string]bool)
				}
				t.mutParamNames[p.Name.Value] = true
			}
			continue
		}
		needSlot := false
		if isArray {
			needSlot = !readonly
		} else if t.isParamValueType(paramType) && !readonly {
			// Map/结构体逃逸参数：与数组同样建槽（语义层标记名依赖它）
			needSlot = true
		} else if assignedParams[p.Name.Value] {
			needSlot = true
		}
		if !needSlot {
			continue
		}
		slot := "__mut_param_" + p.Name.Value
		if _, exists := t.varAliases[p.Name.Value]; exists {
			continue
		}
		// 必须先「读」参数值再落槽：无栈帧后端里参数名绑定的是参数槽
		// **地址**（%a = gep frame+N），直接 VarRef 会把槽地址当成参数值
		// 存入 __mut_param_（句柄/指针参数在此丢失，D178）。ValRefInst 在
		// 状态机后端展开为 load，在普通后端由参数值直接映射（无指令）。
		pv := &nir.VirtualRegister{ID: t.builder.NewVR()}
		entry.AddInst(&nir.ValRefInst{Result: pv, Name: p.Name.Value, Typ: paramType})
		// 按值字符串形参被重新赋值：槽会接管新值的所有权。为了让 ARC
		// 闭合，槽在入口 retain 一份（自己拥有）、赋值时释放旧值、出口
		// 释放当前值；否则 `fn f(s string){ s = s + "!"; r> s }` 每次调用
		// 泄漏一份 concat 引用（S8 字符串 L1 实测，10M 轮 475MB）。
		// 被 move 走的形参不建立拥有型槽（所有权已显式转移）。
		if paramType == "string" {
			moved := false
			if t.markers != nil {
				if m := t.markers.Get(p.Name.GetID()); m != nil && m.IsMoved {
					moved = true
				}
			}
			if !moved {
				t.emitRetain(entry, pv)
				t.fnOwnedParamSlots[slot] = true
				t.fnExitSlotReleases = append(t.fnExitSlotReleases, slot)
			}
		}
		entry.AddInst(&nir.ValDeclInst{
			Name: slot, Typ: paramType,
			Init: pv, IsMut: true,
		})
		t.varAliases[p.Name.Value] = slot
		t.varTypes[slot] = paramType
		paramSlots = append(paramSlots, slot)
	}

	// 翻译函数体（跟踪当前块，switch/for 后续代码在正确的块中执行）
	// 保存/恢复作用域栈：嵌套翻译（泛型特化/闭包）时隔离
	savedScopes := t.declScopes
	savedFloor := t.fnFloorStack
	savedInherited := t.fnInheritedStack
	savedFnMarks := t.fnMarkStack
	savedLoopFloor := t.loopBodyFloorStack
	savedDefers := t.deferStack
	savedDesc := t.deferDescStack
	// S6-1：region 元数据按函数隔离（嵌套翻译闭包/泛型特化时恢复外层）。
	savedRegionPlan := t.fnRegionPlan
	savedVarRegion := t.fnVarRegion
	savedVarScope := t.fnVarScope
	savedRegionCounter := t.regionCounter
	savedBornClock := t.regionBornClock
	savedLastPoppedRegion := t.lastPoppedRegionID
	// 运行时 region 原语自身不得发射隐式作用域 mark（见 isRegionPrimitiveLink）。
	savedNoRegionMark := t.noRegionMark
	t.noRegionMark = t.noImplicitRegions ||
		(stmt.LinkName != "" && isRegionPrimitiveLink(stmt.LinkName))
	t.declScopes = nil
	t.fnRegionPlan = nil
	t.fnVarRegion = make(map[string]int)
	t.fnVarScope = make(map[string]int)
	t.regionCounter = 0
	t.regionBornClock = 0
	t.lastPoppedRegionID = 0
	t.fnFloorStack = nil
	t.fnInheritedStack = nil
	t.fnMarkStack = nil
	t.loopBodyFloorStack = nil
	t.deferStack = nil // 函数边界：defer 作用域按块建立（不再按函数单层）
	t.deferDescStack = nil
	t.pushLexScope()
	// 参数槽登记到函数根作用域：作用域收尾/提前返回的 ScopeEnd 变量表
	// 必须包含它们，否则语义层挂在这些槽名上的释放标记永远不会展开。
	// S6-1：形参的 origin region 未知（所有权来自调用方，区间由摘要传播）。
	for _, slot := range paramSlots {
		t.recordDecl(slot)
		t.fnVarRegion[slot] = nir.VarRegionUnknown
		if len(t.declScopes) > 0 {
			t.fnVarScope[slot] = t.declScopes[0].regionID
		}
	}
	// 函数级隐式根 scope：仅含 spawn 的函数发射（无 spawn 函数零额外开销）
	savedScopeTokens := t.scopeTokens
	t.scopeTokens = nil
	savedTaskErrSlot := t.taskErrSlot
	t.taskErrSlot = nil
	defer func() { t.scopeTokens = savedScopeTokens; t.taskErrSlot = savedTaskErrSlot }()
	// 函数边界：fn 层索引 = 0。
	// S4：**所有**函数都有自己的 fn region mark（包括区域继承函数）——
	// 继承函数的返回路径用 `region.transfer(fn_marker)` 把尾段移交给调用方，
	// 不再靠「不 push」把整帧并进调用方（那会导致 mark 无法配对、深层作用域
	// 无法按轮回收）。
	inheritedFn := t.isFuncInherited != nil && t.isFuncInherited(fn.Name)
	fn.Inherited = inheritedFn
	savedCurFnInherited := t.curFnInherited
	t.curFnInherited = inheritedFn
	defer func() { t.curFnInherited = savedCurFnInherited }()
	t.fnFloorStack = append(t.fnFloorStack, 0)
	t.fnInheritedStack = append(t.fnInheritedStack, inheritedFn)
	t.fnMarkStack = append(t.fnMarkStack, t.declScopes[0].markSlot)
	var fnScopeBegin *nir.ScopeBeginInst
	fnScopeBegin = &nir.ScopeBeginInst{Label: "fn"} // RegionID 回填
	entry.Instrs = append([]nir.Instruction{fnScopeBegin}, entry.Instrs...)
	if blockContainsSpawn(stmt.Body) {
		t.scopeTokens = append(t.scopeTokens, t.emitRootScopeBegin(entry))
	}
	currentBlock := entry
	for _, bodyStmt := range stmt.Body.Stmts {
		t.translateStmt(fn, currentBlock, bodyStmt)
		// 如果 switch 设置了 merge block，后续语句使用它
		if t.switchMergeBlock != nil {
			currentBlock = t.switchMergeBlock
			t.switchMergeBlock = nil
		}
		// 如果 for 循环设置了 exit block，后续语句使用它
		if t.forExitBlock != nil {
			currentBlock = t.forExitBlock
			t.forExitBlock = nil
		}
		// r> 之后是死代码：不能在已终结的块里继续发射指令
		if currentBlock.Terminator != nil {
			break
		}
	}

	// 如果没有终结指令，添加默认返回（含函数退出作用域标记 → drop 展开）
	if currentBlock.Terminator == nil {
		// 隐式返回：无值（标量/void）→ 内层作用域可全部回卷
		t.retArenaDepth = -1
		if fn.ErrorType != "" {
			// 纯失败/多返回值函数落到末尾 = 成功：按 ABI 返回错误 0（附根 scope 错误）
			t.emitErrorReturn(fn, currentBlock, t.emitScopeEndToErr(currentBlock))
		} else if fn.ReturnType == "void" {
			t.setFnReturn(fn, currentBlock, &nir.ReturnInst{})
		} else if fn.ReturnType == "i1" {
			t.setFnReturn(fn, currentBlock, &nir.ReturnInst{Val: &nir.ConstBool{Val: false}})
		} else {
			var zero nir.Value = &nir.ConstInt{Val: 0}
			if k, ok := parseNirNumeric(fn.ReturnType); ok && k.bits < 64 {
				zero = t.coerceNumeric(currentBlock, zero, "i64", fn.ReturnType)
			}
			t.setFnReturn(fn, currentBlock, &nir.ReturnInst{Val: zero})
		}
	}
	// fn 层 SADA 定型：函数体翻译完成，fn 层 arenaNeeded 此刻确定——
	// 回填 fn ScopeBegin 的 RegionID，并决定 return 退出点是否 +1。
	//
	// S4：区域继承函数**强制** push fn mark——返回路径需要稳定的 fn marker
	// 做 region.transfer（即使本函数自己不分配，空尾段移交也是安全的）。
	fnArenaNeeded := len(t.declScopes) > 0 && t.declScopes[0].arenaNeeded
	if inheritedFn {
		fnArenaNeeded = true
	}
	// region 原语本身不参与隐式作用域记账：函数入口 mark 会调用原语自身
	//（region.mark → 自身），必须彻底关闭（含继承函数的强制 push）。
	if t.noRegionMark {
		fnArenaNeeded = false
	}
	if fnScopeBegin != nil {
		// MAL §8：ScopeBegin 用 RegionID>0 表示「有 arena 分量」，不再有
		// 独立 Arena bool。fn 层编号由 pushDeclScope 首次分配。
		if len(t.declScopes) > 0 && fnArenaNeeded {
			fnScopeBegin.RegionID = t.declScopes[0].regionID
			// S3 阶段 2：fn 层 mark 也存进具名变量（状态机帧槽）。
			slot := t.declScopes[0].markSlot
			fnScopeBegin.MarkSlot = slot
			entry.Instrs = append([]nir.Instruction{
				&nir.ValDeclInst{Name: slot, Typ: "i64"}}, entry.Instrs...)
		} else {
			fnScopeBegin.RegionID = 0
		}
	}
	t.closeScopePush(fnArenaNeeded)
	t.popLexScope(fn, currentBlock)
	// §5.3：把词法声明序号回填到 ValDecl（析构段逆序验证用）。
	t.applyDeclOrders(fn)
	// S6-1：根作用域已退出，区间表定型；挂到函数上供后续证明 pass 使用。
	fn.RegionPlan = t.fnRegionPlan
	fn.VarRegion = t.fnVarRegion
	fn.VarScope = t.fnVarScope
	t.declScopes = savedScopes
	t.deferStack = savedDefers
	t.deferDescStack = savedDesc
	t.fnFloorStack = savedFloor
	t.fnInheritedStack = savedInherited
	t.fnMarkStack = savedFnMarks
	t.loopBodyFloorStack = savedLoopFloor
	t.fnRegionPlan = savedRegionPlan
	t.fnVarRegion = savedVarRegion
	t.fnVarScope = savedVarScope
	t.regionCounter = savedRegionCounter
	t.regionBornClock = savedBornClock
	t.lastPoppedRegionID = savedLastPoppedRegion
	t.noRegionMark = savedNoRegionMark
}

// translateStmt 翻译语句
func (t *Translator) translateStmt(fn *nir.Function, block *nir.BasicBlock, stmt parser.Stmt) {
	// 通道发送端身份的放弃必须在**语句之前**（见 translator_chan.go）：
	// recv 通常写在循环体里，发射在 recv 旁边会每轮执行一次。
	t.emitChanSenderReleases(fn, block, stmt)
	// 语句级行号跟踪：快照所有基本块，翻译后为新增指令打源码行号
	prevCount := make(map[*nir.BasicBlock]int, len(fn.Blocks))
	prevTerm := make(map[*nir.BasicBlock]nir.Instruction, len(fn.Blocks))
	for _, b := range fn.Blocks {
		prevCount[b] = len(b.Instrs)
		prevTerm[b] = b.Terminator
	}

	t.translateStmtBody(fn, block, stmt)

	pos := stmt.GetPos()
	if pos.Line <= 0 {
		return
	}
	for _, b := range fn.Blocks {
		start, existed := prevCount[b]
		if !existed {
			start = 0 // 本语句中新建的块
		}
		for _, inst := range b.Instrs[start:] {
			t.module.SetLine(inst, pos.Line) // first-wins：内层语句已打过更精确的行号
		}
		if b.Terminator != nil && b.Terminator != prevTerm[b] {
			t.module.SetLine(b.Terminator, pos.Line)
		}
	}
}

// translateStmtBody 分发翻译单条语句
func (t *Translator) translateStmtBody(fn *nir.Function, block *nir.BasicBlock, stmt parser.Stmt) {
	switch s := stmt.(type) {
	case *parser.ValStmt:
		t.translateVal(fn, block, s)
	case *parser.ReturnStmt:
		t.translateReturn(fn, block, s)
	case *parser.ExprStmt:
		// 表达式结果丢弃：若产生临时字符串引用，立即释放。
		// 例外：if 表达式分支里的 y> —— 值所有权已转移给结果槽，
		// 此处释放会让外层读到已回收的字符串。
		// 独立的 spawn 语句：其结果句柄无人使用，标记为丢弃位置（编译器据此
		// 生成「自由任务」，完成即回收对象）。
		if _, isSpawn := s.Expr.(*parser.SpawnExpr); isSpawn {
			t.discardExprResult = true
		}
		val := t.translateExpr(fn, block, s.Expr)
		t.discardExprResult = false
		block = t.consumeMergeBlock(block)
		if _, isYield := s.Expr.(*parser.YieldExpr); isYield && len(t.ifResultStack) > 0 {
			break
		}
		t.releaseFreshValue(block, val, s.Expr)
	case *parser.IfStmt:
		t.translateIf(fn, block, s)
	case *parser.ForStmt:
		t.translateFor(fn, block, s)
	case *parser.SwitchStmt:
		t.translateSwitch(fn, block, s)
	case *parser.SelectStmt:
		t.translateSelect(fn, block, s)
	case *parser.MatchStmt:
		t.translateMatch(fn, block, s)
	case *parser.BreakStmt:
		t.translateBreak(fn, block)
	case *parser.ContinueStmt:
		t.translateContinue(fn, block)
	case *parser.DeferStmt:
		t.translateDefer(fn, block, s)
	case *parser.BlockStmt:
		for _, innerStmt := range s.Stmts {
			t.translateStmt(fn, block, innerStmt)
			// 嵌套 for 的后续语句接到其退出块（否则成为孤儿/前置错位）
			if t.forExitBlock != nil {
				block = t.forExitBlock
				t.forExitBlock = nil
			}
			// if/switch 表达式/短路求值的后续语句接到合流块
			block = t.consumeMergeBlock(block)
			// 块已终结（r>/break/continue）→ 后续语句是死代码，停止翻译
			if block.Terminator != nil {
				break
			}
		}
		// 块内控制流可能把插入点前移（如 for-in 的 exitBlock）。
		// translateStmt 没有返回值，必须经 switchMergeBlock 把新块交给外层，
		// 否则块后语句会被发到旧块（实测 `unsafe { for x in xs { ... } } ; 后续`
		// 会让后续语句消失——D214）。
		if block.Terminator == nil {
			t.switchMergeBlock = block
		}
	case *parser.UnsafeStmt:
		// unsafe 是纯检查层（语义层已校验），运行期零成本：
		// 按普通词法块处理——块内声明的变量在块结束释放。
		// push/pop 配对与 if/循环体完全一致：先定型 SADA 决策并回填提前退出点，
		// 再 pop 期望并头插 push（popLexScope 内部已执行本块 defer）。
		t.pushLexScope()
		for _, innerStmt := range s.Body.Stmts {
			t.translateStmt(fn, block, innerStmt)
			if t.forExitBlock != nil {
				block = t.forExitBlock
				t.forExitBlock = nil
			}
			block = t.consumeMergeBlock(block)
			if block.Terminator != nil {
				break
			}
		}
		pushed := t.topScopeArenaNeeded()
		regionID := t.topScopeRegionID()
		t.closeScopePush(pushed)
		names := t.popLexScope(fn, block)
		t.emitScopeBeginHead(block, "unsafe", pushed, regionID)
		if block.Terminator == nil && (len(names) > 0 || pushed) {
			pops := 0
			if pushed {
				pops = 1
			}
			block.AddInst(t.newScopeEnd("unsafe_exit", names, pops))
		}
		// 与 BlockStmt 同理：把块内前移后的插入点交给外层（D214）
		if block.Terminator == nil {
			t.switchMergeBlock = block
		}
	}
}

// emitRootScopeBegin 发射隐式函数根 scope，返回 token 变量名
func (t *Translator) emitRootScopeBegin(block *nir.BasicBlock) string {
	vrID := t.builder.NewVR()
	vr := &nir.VirtualRegister{ID: vrID}
	block.AddInst(&nir.CallInst{Result: vr, Func: "nsoar_scope_begin",
		Args: []nir.Value{}, RetType: "i64"})
	name := fmt.Sprintf("__fn_scope_%d", t.builder.NewVR())
	block.AddInst(&nir.ValDeclInst{Name: name, Typ: "i64", Init: vr, IsMut: false})
	t.varTypes[name] = "i64"
	return name
}

// blockContainsSpawn 判断函数/闭包体是否直接包含 spawn（不进入嵌套闭包/函数，
// 它们有自己的根 scope）。只有含 spawn 的函数才发射隐式 scope 收尾。
func blockContainsSpawn(block *parser.BlockStmt) bool {
	if block == nil {
		return false
	}
	for _, stmt := range block.Stmts {
		if stmtContainsSpawn(stmt) {
			return true
		}
	}
	return false
}

func stmtContainsSpawn(stmt parser.Stmt) bool {
	switch s := stmt.(type) {
	case *parser.ValStmt:
		for _, v := range s.Values {
			if exprContainsSpawn(v) {
				return true
			}
		}
	case *parser.ExprStmt:
		return exprContainsSpawn(s.Expr)
	case *parser.ReturnStmt:
		for _, v := range s.Values {
			if exprContainsSpawn(v) {
				return true
			}
		}
	case *parser.IfStmt:
		if exprContainsSpawn(s.Condition) || blockContainsSpawn(s.Consequence) {
			return true
		}
		if s.Alternative != nil {
			return stmtContainsSpawn(s.Alternative)
		}
	case *parser.ForStmt:
		if s.Init != nil && stmtContainsSpawn(s.Init) {
			return true
		}
		if exprContainsSpawn(s.Condition) || exprContainsSpawn(s.IterExpr) {
			return true
		}
		if s.Update != nil && stmtContainsSpawn(s.Update) {
			return true
		}
		return blockContainsSpawn(s.Body)
	case *parser.SwitchStmt:
		if exprContainsSpawn(s.Subject) {
			return true
		}
		for _, c := range s.Cases {
			for _, v := range c.Values {
				if exprContainsSpawn(v) {
					return true
				}
			}
			if blockContainsSpawn(c.Body) {
				return true
			}
		}
		return blockContainsSpawn(s.Default)
	case *parser.SelectStmt:
		for _, arm := range s.Arms {
			if exprContainsSpawn(arm.Chan) || blockContainsSpawn(arm.Body) {
				return true
			}
		}
		return blockContainsSpawn(s.Default)
	case *parser.MatchStmt:
		if exprContainsSpawn(s.Subject) {
			return true
		}
		for _, c := range s.Cases {
			if exprContainsSpawn(c.Pattern) || blockContainsSpawn(c.Body) {
				return true
			}
		}
		return blockContainsSpawn(s.Wildcard)
	case *parser.DeferStmt:
		return exprContainsSpawn(s.Expr)
	case *parser.BlockStmt:
		return blockContainsSpawn(s)
	}
	return false
}

func exprContainsSpawn(expr parser.Expr) bool {
	if expr == nil {
		return false
	}
	switch e := expr.(type) {
	case *parser.SpawnExpr:
		return true
	case *parser.ClosureExpr:
		return false // 闭包有独立根 scope
	case *parser.CallExpr:
		if exprContainsSpawn(e.Func) {
			return true
		}
		for _, arg := range e.Args {
			if exprContainsSpawn(arg) {
				return true
			}
		}
	case *parser.InfixExpr:
		return exprContainsSpawn(e.Left) || exprContainsSpawn(e.Right)
	case *parser.PrefixExpr:
		return exprContainsSpawn(e.Right)
	case *parser.IndexExpr:
		return exprContainsSpawn(e.Left) || exprContainsSpawn(e.Index)
	case *parser.SliceExpr:
		return exprContainsSpawn(e.Left) || exprContainsSpawn(e.Low) || exprContainsSpawn(e.High)
	case *parser.ArrayLit:
		for _, el := range e.Elems {
			if exprContainsSpawn(el) {
				return true
			}
		}
	case *parser.MapLit:
		for i := range e.Keys {
			if exprContainsSpawn(e.Keys[i]) || exprContainsSpawn(e.Vals[i]) {
				return true
			}
		}
	case *parser.StructLit:
		for _, v := range e.Fields {
			if exprContainsSpawn(v) {
				return true
			}
		}
	case *parser.YieldExpr:
		return exprContainsSpawn(e.Value)
	case *parser.AssignExpr:
		return exprContainsSpawn(e.Right)
	case *parser.ErrorHandlerExpr:
		return exprContainsSpawn(e.Expr) || exprContainsSpawn(e.Handler)
	case *parser.SuspendExpr:
		return exprContainsSpawn(e.Value)
	case *parser.ScopeExpr:
		return blockContainsSpawn(e.Body)
	}
	return false
}

// tupleValueTypeName 从 "__tuple_<T>_i16" 提取 T；非元组名原样返回
func tupleValueTypeName(name string) string {
	const prefix = "__tuple_"
	const suffix = "_i16"
	if strings.HasPrefix(name, prefix) && strings.HasSuffix(name, suffix) && len(name) > len(prefix)+len(suffix) {
		return name[len(prefix) : len(name)-len(suffix)]
	}
	return name
}

// packErrorTupleValue 把成功值装入错误元组的 value 槽（固定 i64）。
// 指针型 ptrtoint；f64/f32 位模式保留；窄整数符号扩展；i1 零扩展。
func (t *Translator) packErrorTupleValue(block *nir.BasicBlock, val nir.Value, typ string) nir.Value {
	if val == nil {
		return &nir.ConstInt{Val: 0}
	}
	switch typ {
	case "", "i64", "u64", "i128", "u128":
		// i128/u128：错误元组 value 槽本身就是 i128（槽宽 16，D378），原样存。
		return val
	case "void":
		return &nir.ConstInt{Val: 0}
	case "i1", "bool":
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.ZExtInst{Result: vr, Val: val, To: "i64"})
		return vr
	case "f64":
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.BitcastInst{Result: vr, Val: val, From: "f64", To: "i64"})
		return vr
	case "f32":
		i32 := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.BitcastInst{Result: i32, Val: val, From: "f32", To: "i32"})
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.ZExtInst{Result: vr, Val: i32, To: "i64"})
		return vr
	}
	if k, ok := parseNirNumeric(typ); ok && !k.isFloat && k.bits < 64 {
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		if k.unsigned {
			block.AddInst(&nir.ZExtInst{Result: vr, Val: val, To: "i64"})
		} else {
			block.AddInst(&nir.SExtInst{Result: vr, Val: val, To: "i64"})
		}
		return vr
	}
	// MAL 句柄编码：数组与 Map 的句柄都是 i64，错误元组 value 槽直接存
	// 句柄位模式，无需转换。其余（string / 结构体 / 闭包）是指针 → ptrtoint。
	if isArrayNIRType(typ) || strings.HasPrefix(typ, "map[") || typ == "map" {
		return val
	}
	// 指针型（string / 结构体 / Map / 闭包）
	vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
	block.AddInst(&nir.PtrToIntInst{Result: vr, Ptr: val, Typ: "i64"})
	return vr
}

// unpackErrorTupleValue 从错误元组 value 槽（i64）还原成功值。
func (t *Translator) unpackErrorTupleValue(block *nir.BasicBlock, val nir.Value, typ string) nir.Value {
	switch typ {
	case "", "i64", "u64", "i128", "u128":
		// i128/u128：value 槽即 i128 本身，原样读（D378）。
		return val
	case "void":
		return &nir.ConstInt{Val: 0}
	case "i1", "bool":
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.TruncInst{Result: vr, Val: val, To: "i1"})
		return vr
	case "f64":
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.BitcastInst{Result: vr, Val: val, From: "i64", To: "f64"})
		return vr
	case "f32":
		i32 := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.TruncInst{Result: i32, Val: val, To: "i32"})
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.BitcastInst{Result: vr, Val: i32, From: "i32", To: "f32"})
		return vr
	}
	if k, ok := parseNirNumeric(typ); ok && !k.isFloat && k.bits < 64 {
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.TruncInst{Result: vr, Val: val, To: typ})
		return vr
	}
	// MAL 句柄编码：数组与 Map 的句柄都是 i64，value 槽里存的就是句柄
	// 位模式 → 原样返回。其余（字符串/结构体/闭包）仍是指针，需 inttoptr。
	if isArrayNIRType(typ) || strings.HasPrefix(typ, "map[") || typ == "map" {
		return val
	}
	vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
	block.AddInst(&nir.IntToPtrInst{Result: vr, IntVal: val, Typ: typ})
	return vr
}

// emitErrorReturn 发射错误返回：按函数 ABI 选择
//   - 多返回值 + !E：返回 i16 错误索引（成功值已写入 __retptr）；
//   - 单返回值 + !E：返回 {0, err} 元组；
//   - 无错误组（仅 main 可能走到）：打印可读错误并退出 1。
func (t *Translator) emitErrorReturn(fn *nir.Function, block *nir.BasicBlock, errVal nir.Value) {
	if errVal == nil {
		errVal = &nir.ConstInt{Val: 0}
	}
	if fn.ErrorType == "" {
		// main 未处理错误：先打印错误，再按 return 的完整收尾（defer +
		// 局部变量 drop + 作用域 region 回卷）退出。
		//
		// 这里必须走 setFnReturn 而不是只 emitAllDefers + ret：`!>` 的失败
		// 分支在函数体中间，若直接 ret 会跳过 fn 作用域的 ScopeEnd → 打开
		// 的 region 标记不关闭（main 调用了区域继承函数时必然出现；
		// error_handling/29 实测「尾段移交不完整」）。
		t.emitUnhandledErrorCalls(block, errVal)
		t.setFnReturn(fn, block, &nir.ReturnInst{})
		return
	}
	if len(fn.MultiRetTypes) > 0 {
		t.setFnReturn(fn, block, &nir.ReturnInst{Val: errVal})
		return
	}
	t.emitErrorTupleReturn(fn, block, errVal)
}

// emitUnhandledError 错误离开 main：把索引转成 `组名.标签`，打印到 stderr
// 并以退出码 1 结束（不触发 abort/信号，便于脚本判断）。
// 只发射调用，不设置终结符（调用方随后走 setFnReturn 的完整收尾）。
func (t *Translator) emitUnhandledErrorCalls(block *nir.BasicBlock, errVal nir.Value) {
	t.usesErrorString = true
	msg := &nir.VirtualRegister{ID: t.builder.NewVR()}
	block.AddInst(&nir.CallInst{
		Result:      msg,
		Func:        "error_to_string",
		Args:        []nir.Value{errVal},
		RetType:     "string",
		StringFresh: true,
	})
	block.AddInst(&nir.CallInst{
		Func:    "nsoar_unhandled_error",
		Args:    []nir.Value{msg},
		RetType: "void",
	})
	// 错误文本由调用方新建（error_to_string），运行时只打印不接管所有权。
	t.emitRelease(block, msg)
}

// emitErrorTupleReturn 发射 {0, err} 错误元组返回（传播失败 / 纯失败函数成功收尾）。
func (t *Translator) emitErrorTupleReturn(fn *nir.Function, block *nir.BasicBlock, errVal nir.Value) {
	tupleVR := &nir.VirtualRegister{ID: t.builder.NewVR()}
	// value 槽类型：从 structFields 取（i128 成功值时占两字，D378）。
	valueSlotType := "i64"
	if fields, ok := t.structFields[fn.ReturnType]; ok {
		if ft, ok := fields["value"]; ok {
			valueSlotType = ft
		}
	}
	block.AddInst(&nir.StructNewInst{Result: tupleVR, Name: fn.ReturnType,
		Fields: make([]nir.Value, 2), FieldTypes: []string{valueSlotType, "i16"}})
	if errVal == nil {
		errVal = &nir.ConstInt{Val: 0}
	}
	// value 零点：按槽类型给正确零值（f64 要 double、i128 常量 0 也行、
	// 指针要 i8* null 等）。用 zeroNIRValue 统一，避免 `store double 0` 非法 IR。
	zero := t.zeroNIRValue(block, valueSlotType)
	if zero == nil {
		zero = &nir.ConstInt{Val: 0}
	}
	block.AddInst(&nir.StructSetInst{Obj: tupleVR, ObjType: "__tuple_internal", Field: "value",
		Val: zero, FieldType: valueSlotType, FieldIndex: 0,
		FieldOffset: t.structFieldOffset(fn.ReturnType, "value")})
	block.AddInst(&nir.StructSetInst{Obj: tupleVR, ObjType: "__tuple_internal", Field: "error",
		Val: errVal, FieldType: "i16", FieldIndex: 1,
		FieldOffset: t.structFieldOffset(fn.ReturnType, "error")})
	t.setFnReturn(fn, block, &nir.ReturnInst{Val: tupleVR})
}

// ensureTaskErrSlot 惰性创建当前函数等待错误型任务的错误槽（i16）
func (t *Translator) ensureTaskErrSlot(block *nir.BasicBlock) *nir.VirtualRegister {
	if t.taskErrSlot == nil {
		vrID := t.builder.NewVR()
		vr := &nir.VirtualRegister{ID: vrID}
		block.AddInst(&nir.AllocaInst{Result: vr, Typ: "i16"})
		block.AddInst(&nir.CallInst{Func: "nsoar_memzero",
			Args: []nir.Value{vr, &nir.ConstInt{Val: 2}}, RetType: "void"})
		t.taskErrSlot = vr
	}
	return t.taskErrSlot
}

// ensureOptionType 注册 Option<T> 的具体结构体布局（字段 ok/value）。
func (t *Translator) ensureOptionType(elem string) string {
	name := "Option_" + elem
	if _, ok := t.structFields[name]; !ok {
		t.structFields[name] = map[string]string{"ok": "i1", "value": elem}
		t.structFieldIndices[name] = map[string]int{"ok": 0, "value": 1}
		t.typeNames[name] = name
	}
	return name
}

// normalizeConcurrencyType 把源码注解中的并发内建泛型转换为 NIR 内部类型串：
//
//	Task<int> → task_i64 / Chan<string> → chan_string / Shared<Config> → shared_Config
func (t *Translator) normalizeConcurrencyType(typ string) string {
	for _, kw := range []string{"Task", "Chan", "Shared", "Option"} {
		prefix := kw + "<"
		if strings.HasPrefix(typ, prefix) && strings.HasSuffix(typ, ">") {
			elem := typ[len(prefix) : len(typ)-1]
			switch elem {
			case "i64":
				elem = "i64"
			case "f64":
				elem = "f64"
			case "bool":
				elem = "i1"
			default:
				// 数组/Map/定长数组/别名/结构体统一走源码类型映射
				// （Chan<[]int> → chan_[]i64）。标量与未知名原样返回。
				elem = t.nirTypeOfSource(elem)
			}
			switch kw {
			case "Task":
				return "task_" + elem
			case "Chan":
				return "chan_" + elem
			case "Option":
				return "Option_" + elem
			default:
				return "shared_" + elem
			}
		}
	}
	// 包限定类型名（sync.Atomic）→ 包内按短名注册的 NIR 类型名
	return t.qualifyTolerant(typ)
}

// pkgPrefixes 当前包 + 已加载包前缀（解析包内注册的短名函数用）
func (t *Translator) pkgPrefixes() []string {
	var out []string
	if t.currentPkg != "" {
		out = append(out, t.currentPkg)
	}
	for importPath := range t.loadedPkgs {
		pkg := importPath
		if idx := strings.LastIndex(importPath, "/"); idx >= 0 {
			pkg = importPath[idx+1:]
		}
		out = append(out, pkg)
	}
	return out
}

// userCloneFn 取该类型注册的用户克隆函数名（pkg.Struct.clone）；空串表示未提供
func (t *Translator) userCloneFn(structName string) string {
	if t.structDropper == nil || structName == "" {
		return ""
	}
	short := shortName(structName)
	// 本包声明的类型只能用自己的 clone：导入包里的同名类型（net.Conn）
	// 不得被误绑（方法符号已按包限定，裸名遍历会串到别的包）。
	if t.ownStructs[short] {
		if t.structDropper(short) == "" {
			return ""
		}
		if t.currentPkg != "" {
			if fn := t.module.GetFunction(t.currentPkg + "." + short + ".clone"); fn != nil {
				return t.currentPkg + "." + short + ".clone"
			}
		}
		if fn := t.module.GetFunction(short + ".clone"); fn != nil {
			return short + ".clone"
		}
		return ""
	}
	if t.structDropper(short) == "" {
		return ""
	}
	for _, pkg := range t.pkgPrefixes() {
		if fn := t.module.GetFunction(pkg + "." + short + ".clone"); fn != nil {
			return pkg + "." + short + ".clone"
		}
	}
	if fn := t.module.GetFunction(short + ".clone"); fn != nil {
		return short + ".clone"
	}
	return ""
}

// userDropperOf 取该 NIR 类型对应的用户析构函数名（已解析为模块中的注册名）
func (t *Translator) userDropperOf(nirType string) string {
	if t.structDropper == nil || nirType == "" {
		return ""
	}
	short := shortName(nirType)
	if t.ownStructs[short] {
		if t.structDropper(short) == "" {
			return ""
		}
		if t.currentPkg != "" {
			if fn := t.module.GetFunction(t.currentPkg + "." + short + ".drop"); fn != nil {
				return t.currentPkg + "." + short + ".drop"
			}
		}
		if fn := t.module.GetFunction(short + ".drop"); fn != nil {
			return short + ".drop"
		}
		return ""
	}
	if t.structDropper(short) == "" {
		return ""
	}
	for _, pkg := range t.pkgPrefixes() {
		if fn := t.module.GetFunction(pkg + "." + short + ".drop"); fn != nil {
			return pkg + "." + short + ".drop"
		}
	}
	if fn := t.module.GetFunction(short + ".drop"); fn != nil {
		return short + ".drop"
	}
	return ""
}

func shortName(name string) string {
	if idx := strings.LastIndex(name, "."); idx >= 0 {
		return name[idx+1:]
	}
	return name
}

// qualifyTolerant 把源码里的包限定类型名映射为包内注册的短名
// （结构体在各包注册时用的是短名；不含点号的类型名原样返回）。
func (t *Translator) qualifyTolerant(name string) string {
	if name == "" || !strings.Contains(name, ".") {
		return name
	}
	// 容器类型必须先剥离前缀再限定元素类型：`[]token.Token` 若直接走
	// 「取最后一个 . 之后」，会得到裸 `Token` —— 数组前缀丢失 →
	// `p.ts.len()` 被当成结构体方法（`Token.len`）→ 引用未定义符号。
	if strings.HasPrefix(name, "[]") {
		return "[]" + t.qualifyTolerant(name[2:])
	}
	if n, elem, ok := core.ParseFixedArrayType(name); ok {
		return fixedArrayNIRType(n, t.qualifyTolerant(elem))
	}
	if strings.HasPrefix(name, "map[") {
		inner := name[4:]
		if idx := strings.Index(inner, "]"); idx >= 0 {
			return "map[" + inner[:idx] + "]" + t.qualifyTolerant(inner[idx+1:])
		}
	}
	if strings.HasPrefix(name, "ptr<") && strings.HasSuffix(name, ">") {
		return "ptr_" + t.qualifyTolerant(name[len("ptr<"):len(name)-1])
	}
	if mapped, ok := t.typeNames[name]; ok {
		return mapped
	}
	if idx := strings.LastIndex(name, "."); idx >= 0 {
		if mapped, ok := t.typeNames[name[idx+1:]]; ok {
			return mapped
		}
	}
	return name
}

// collectAssignedNames 收集函数体内被直接赋值的标识符（`x = ...`）。
// 用于判断哪些参数需要建立可变槽：参数自身是 SSA 值，无法写入。
// 嵌套函数与闭包有独立作用域，不纳入当前函数。
func collectAssignedNames(body *parser.BlockStmt) map[string]bool {
	out := map[string]bool{}
	if body == nil {
		return out
	}
	// 访问集 + 深度上限：Nsoar 的带载荷枚举在 Go 侧表现为「所有变体字段
	// 都存在的结构体」，reflect 遍历会走遍全部变体（含自引用字段），
	// 无保护时对递归 AST（Node 含 Node）无限递归 —— 实测栈溢出。
	seen := map[uintptr]bool{}
	depth := 0
	var walk func(v reflect.Value)
	walk = func(v reflect.Value) {
		if !v.IsValid() || depth > 512 {
			return
		}
		depth++
		defer func() { depth-- }()
		switch v.Kind() {
		case reflect.Interface:
			if !v.IsNil() {
				walk(v.Elem())
			}
		case reflect.Ptr:
			if v.IsNil() {
				return
			}
			// 指针去重：同一节点只遍历一次（共享子树/环）
			ptr := v.Pointer()
			if ptr != 0 {
				if seen[ptr] {
					return
				}
				seen[ptr] = true
			}
			if v.CanInterface() {
				switch n := v.Interface().(type) {
				case *parser.FnStmt, *parser.ClosureExpr:
					return // 独立作用域
				case *parser.AssignExpr:
					if id, ok := n.Left.(*parser.Identifier); ok {
						out[id.Value] = true
					}
				}
			}
			walk(v.Elem())
		case reflect.Struct:
			for i := 0; i < v.NumField(); i++ {
				walk(v.Field(i))
			}
		case reflect.Slice, reflect.Array:
			for i := 0; i < v.Len(); i++ {
				walk(v.Index(i))
			}
		}
	}
	walk(reflect.ValueOf(body))
	return out
}

// paramReturnedInBody 形参是否出现在函数体的**返回值位置**（`r> x` / `r> a, x`）。
//
// 用途：direct_load ABI 的拆分前提。拆分后函数体内只有数据段指针，
// 句柄（所有权身份）已丢失；若形参被返回，调用方会拿到指针当句柄用。
//
// 保守方向：只认裸标识符出现在 ReturnStmt 的值表里。嵌套形态
// （`r> arr[0]`、`r> f(arr)`）不受影响——那些位置本来就按元素/实参处理。
func paramReturnedInBody(stmt *parser.FnStmt, name string) bool {
	if stmt == nil || stmt.Body == nil || name == "" {
		return false
	}
	found := false
	var walk func(s parser.Stmt)
	var walkBlock func(b *parser.BlockStmt)
	walkBlock = func(b *parser.BlockStmt) {
		if b == nil || found {
			return
		}
		for _, s := range b.Stmts {
			walk(s)
			if found {
				return
			}
		}
	}
	walk = func(s parser.Stmt) {
		if s == nil || found {
			return
		}
		switch x := s.(type) {
		case *parser.ReturnStmt:
			for _, v := range x.Values {
				if id, ok := v.(*parser.Identifier); ok && id.Value == name {
					found = true
					return
				}
			}
		case *parser.IfStmt:
			walkBlock(x.Consequence)
			walk(x.Alternative)
		case *parser.ForStmt:
			walkBlock(x.Body)
		case *parser.BlockStmt:
			walkBlock(x)
		case *parser.SwitchStmt:
			for _, c := range x.Cases {
				walkBlock(c.Body)
			}
			walkBlock(x.Default)
		case *parser.MatchStmt:
			for _, c := range x.Cases {
				walkBlock(c.Body)
			}
			walkBlock(x.Wildcard)
		}
	}
	walkBlock(stmt.Body)
	return found
}

// paramOwnershipOpInBody 函数体内是否对形参调用了需要**数组句柄**的显式
// 所有权操作（`.clone()` / `.move()` / `.share()`）。
//
// direct_load ABI 把只读数组形参拆成 `(dp, ln)` 两个物理参数，函数体内对
// `<name>` 的 val_ref 被改写为读 `<name>__dp`（数据段指针）。但 clone /
// move / share 的运行时实现期望收到**句柄**（所有权身份）：拿到数据指针
// 会把元素内容当句柄头读长度。实测 `fn f(x []i64) { val y := x.clone() }`
// 长度读成 0 且普通构建段错误。这类形参必须保持句柄传递、不拆包。
func paramOwnershipOpInBody(stmt *parser.FnStmt, name string) bool {
	if stmt == nil || stmt.Body == nil || name == "" {
		return false
	}
	// exprHas 递归判定表达式里是否出现 `<name>.clone()/.move()/.share()`。
	found := false
	var exprHas func(e parser.Expr) bool
	var walkStmt func(s parser.Stmt)
	var walkBlock func(b *parser.BlockStmt)
	exprHas = func(e parser.Expr) bool {
		if e == nil {
			return false
		}
		switch x := e.(type) {
		case *parser.CallExpr:
			if len(x.Args) == 0 {
				if infix, ok := x.Func.(*parser.InfixExpr); ok && infix.Operator == "." {
					if l, ok := infix.Left.(*parser.Identifier); ok && l.Value == name {
						if r, ok := infix.Right.(*parser.Identifier); ok {
							switch r.Value {
							case "clone", "move", "share":
								return true
							}
						}
					}
				}
			}
			if exprHas(x.Func) {
				return true
			}
			for _, a := range x.Args {
				if exprHas(a) {
					return true
				}
			}
			return false
		case *parser.InfixExpr:
			return exprHas(x.Left) || exprHas(x.Right)
		case *parser.PrefixExpr:
			return exprHas(x.Right)
		case *parser.IndexExpr:
			return exprHas(x.Left) || exprHas(x.Index)
		case *parser.SliceExpr:
			return exprHas(x.Left) || exprHas(x.Low) || exprHas(x.High)
		case *parser.CastExpr:
			return exprHas(x.Value)
		case *parser.ArrayLit:
			for _, el := range x.Elems {
				if exprHas(el) {
					return true
				}
			}
			return false
		case *parser.MapLit:
			for _, k := range x.Keys {
				if exprHas(k) {
					return true
				}
			}
			for _, v := range x.Vals {
				if exprHas(v) {
					return true
				}
			}
			return false
		case *parser.StructLit:
			for _, v := range x.Fields {
				if exprHas(v) {
					return true
				}
			}
			return false
		case *parser.YieldExpr:
			return exprHas(x.Value)
		case *parser.AssignExpr:
			return exprHas(x.Left) || exprHas(x.Right)
		case *parser.ClosureExpr:
			walkBlock(x.Body)
			return found
		case *parser.BlockExpr:
			walkBlock(x.Block)
			return found
		case *parser.ErrorHandlerExpr:
			return exprHas(x.Expr) || exprHas(x.Handler)
		}
		return false
	}
	walkBlock = func(b *parser.BlockStmt) {
		if b == nil || found {
			return
		}
		for _, s := range b.Stmts {
			walkStmt(s)
			if found {
				return
			}
		}
	}
	anyExpr := func(xs []parser.Expr) {
		for _, v := range xs {
			if exprHas(v) {
				found = true
				return
			}
		}
	}
	walkStmt = func(s parser.Stmt) {
		if s == nil || found {
			return
		}
		switch x := s.(type) {
		case *parser.ValStmt:
			anyExpr(x.Values)
		case *parser.ReturnStmt:
			anyExpr(x.Values)
		case *parser.ExprStmt:
			if exprHas(x.Expr) {
				found = true
			}
		case *parser.DeferStmt:
			if exprHas(x.Expr) {
				found = true
			}
		case *parser.IfStmt:
			if exprHas(x.Condition) {
				found = true
				return
			}
			walkBlock(x.Consequence)
			walkStmt(x.Alternative)
		case *parser.ForStmt:
			walkStmt(x.Init)
			if exprHas(x.Condition) || exprHas(x.IterExpr) {
				found = true
				return
			}
			walkStmt(x.Update)
			walkBlock(x.Body)
		case *parser.SwitchStmt:
			if exprHas(x.Subject) {
				found = true
				return
			}
			for _, c := range x.Cases {
				anyExpr(c.Values)
				walkBlock(c.Body)
			}
			walkBlock(x.Default)
		case *parser.SelectStmt:
			for _, arm := range x.Arms {
				if exprHas(arm.Chan) || exprHas(arm.SendValue) {
					found = true
					return
				}
				walkBlock(arm.Body)
			}
			walkBlock(x.Default)
		case *parser.MatchStmt:
			if exprHas(x.Subject) {
				found = true
				return
			}
			for _, c := range x.Cases {
				if exprHas(c.Pattern) {
					found = true
					return
				}
				walkBlock(c.Body)
			}
			walkBlock(x.Wildcard)
		case *parser.BlockStmt:
			walkBlock(x)
		case *parser.UnsafeStmt:
			walkBlock(x.Body)
		}
	}
	walkBlock(stmt.Body)
	return found
}

// hasFuncPtrParam 函数是否有函数指针/闭包形参（即高阶函数）。
//
// 高阶函数走**延迟翻译**（`delayedFuncDefs`）：先登记签名，等调用点
// 确定了具体函数实参再翻译函数体。形参拆分（direct_load ABI）依赖
// 「定义侧与调用侧看到同一张拆分表」，而延迟翻译让两侧时机错开
// （实测 `Map(arr, f)` 定义侧拆了、调用侧没拆 → 参数个数不匹配）。
//
// 高阶函数不在热递归路径上，保守起见直接不拆分。
func (t *Translator) hasFuncPtrParam(stmt *parser.FnStmt) bool {
	if stmt == nil {
		return false
	}
	for _, p := range stmt.Params {
		if p.Type != nil && strings.HasPrefix(p.Type.Value, "fn(") {
			return true
		}
		if p.Type != nil && strings.HasPrefix(p.Type.Value, "fn_") {
			return true
		}
	}
	return false
}

// smallFnInlineMaxInstrs 小函数的指令数上限（含即强制内联）。
//
// 阈值按**最坏情况**定：一个纯算术小工具（如 `rotr(x,n)=(x>>n)|(x<<(32-n))`）
// 源码只有 3 个运算，但两次移位各自的语义守卫（位数非负 / 小于位宽）
// 各展开成 3 个基本块 + 2 条 panic 路径，实测 34 条 IR 指令。守卫块本身
// 不进热路径（panic 之后是 unreachable），内联它们不会伤害指令缓存，
// 而省掉的调用开销在热循环里是实打实的——sha256 每轮压缩调用 6 次。
//
// 40 仍是很保守的上限：超过这个体量的函数交给 LLVM 自己权衡。
const smallFnInlineMaxInstrs = 40

// alwaysInlineRuntimeFns 需要强制内联的运行时热路径函数（按 linkname）。
//
// 判据：① 在用户代码的热循环/递归里被千万次调用；② 函数体小到内联后
// 不伤害指令缓存；③ 体积超过 ThinLTO 默认 import 阈值（约 100 条指令），
// 不标就不内联。
//
// 实测依据：trees（7000 万节点）的 `build()` 里 `nsoar_handle_to_ptr` 与
// `nsoar_struct_arena_nz` 都是真实 callq，而 Rust 的等价 `Vec::push` 被
// LLVM 完全内联 —— 这是 1.6x 差距的主要来源。
// alwaysInlineNamedFns 按 **Nsoar 函数名**（而非 linkname）强制内联的函数。
//
// 这些是运行时**包内**的热路径辅助函数：它们没有 linkname（不对外导出），
// 但每个分配/访问都要走一次。ThinLTO 不会跨单元导入它们（也不在同一个
// 翻译单元的内联阈值内），于是每次都付真实 call 开销——实测 trees 的
// `build` 每节点 4 次 `arenaCurrent` 调用。
//
// 只列**极小且无分支膨胀**的函数：跨包同名误伤的风险很低（runtime 是
// 唯一的实现包），且内联后不改变语义。
var alwaysInlineNamedFns = map[string]bool{
	"arenaCurrent":         true, // 每次结构体/容器分配的第一层（TLS 读 + 判空）
	"runtime_arenaCurrent": true, // 同上（已加包前缀的形态）
	"arrayDataH":           true, // 数组句柄 → 元素区（每节点一次）
	"arrayCell":            true, // 句柄 → 身份单元（扩容时一次）
}

var alwaysInlineRuntimeFns = map[string]bool{
	"nsoar_handle_to_ptr":           true, // 每次数组/Map 访问（debug 后端）
	"nsoar_handle_to_ptr_unchecked": true, // 同上，句柄有效性已证明（§3.3）
	"nsoar_arena_alloc":             true, // 每次作用域分配
	"nsoar_struct_arena_nz":         true, // 每个结构体字面量（全字段已给）
	"nsoar_struct_arena":            true, // 每个结构体字面量（需清零）
	"nsoar_arena_current":           true, // arenaAlloc 的第一层
	"nsoar_array_len_h":             true, // .len() 热路径（for 条件）
	"nsoar_array_data_h":            true, // 数组句柄 → 元素区（每次 a[i]/push）
	"nsoar_array_data_from_cell":    true, // 身份单元 → 元素区（mut 形参热路径）
	"nsoar_array_cell_h":            true, // 句柄 → 身份单元（形参入口一次）
	"nsoar_array_cell_of_slot":      true, // 调用点：句柄槽 → 身份单元（含 nil 物化）
	// 字符串分配/构造：每条临时串都要走。运行时里它们是两层真实调用
	//（`nsoar_string_alloc` → `stringAllocRaw`），而 Go 的分配器是内联的。
	// 实测：纯分配（零拷贝）18ns/次，占 `Replace` 命中路径 46ns 开销的四成。
	"nsoar_string_alloc":    true,
	"nsoar_string_new":      true,
	"nsoar_string_concat":   true,
	"nsoar_mem_copy":        true, // 小段拷贝的内联快路径（见 mem.nsr 的 memCopy）
	"nsoar_memzero":         true, // 栈本体/临时槽清零（每个值结构体构造一次）
	"nsoar_array_cell_for":  true, // 建身份单元（克隆/快照）
	"nsoar_array_get_h":     true, // a[i] 读
	"nsoar_array_set_h":     true, // a[i] 写
	"nsoar_array_push_h":    true, // a.push()
	"nsoar_region_release":  true, // 作用域结束（region.release，O(1) 水位回退）
	"nsoar_region_mark":     true, // 作用域开始（region.mark）
	"nsoar_region_transfer": true, // 返回值尾段移交（region.transfer）
}

// methodPkg 方法符号所属的包标识（与语义层 Analyzer.methodPkg 对齐）。
// 主程序（package main）的 currentPkg 为空，但方法必须放进 "main"
// 命名空间，否则与导入包的同名结构体方法在链接期撞车。
func (t *Translator) methodPkg() string {
	if t.currentPkg != "" {
		return t.currentPkg
	}
	return "main"
}

// structKeyOf 把 NIR 裸结构体名还原成语义层析构/克隆表的 key（pkg.Type）。
func (t *Translator) structKeyOf(name string) string {
	if name == "" || strings.Contains(name, ".") {
		return name
	}
	short := shortName(name)
	if pkg := t.structPkg[short]; pkg != "" {
		return pkg + "." + short
	}
	return name
}

// resolvedReceiverMatches ResolvedFunc 是否属于当前接收者类型。
//
// 泛型函数体在单态化时复用同一 AST 节点，ResolvedFunc 可能是上一次
// 特化（或语义层针对接口约束）留下的名字；若与本次 varType 不符，
// 必须回退到 `varType.method` 重新解析（否则 `fmt.Println<string>` 会
// 调用 `main.Item.toString`）。
func resolvedReceiverMatches(resolved, varType string) bool {
	if resolved == "" || varType == "" {
		return false
	}
	i := strings.LastIndexByte(resolved, '.')
	if i <= 0 {
		return false
	}
	owner := resolved[:i]
	ownerShort := owner
	if j := strings.LastIndexByte(owner, '.'); j >= 0 {
		ownerShort = owner[j+1:]
	}
	if ownerShort == shortName(varType) {
		return true
	}
	// 别名/包限定的接收者写法：`g.Point` 与 `Point` 视为同型。
	if strings.Contains(varType, ".") && shortName(varType) == ownerShort {
		return true
	}
	return false
}

// useResolvedFunc 是否信任语义层的 ResolvedFunc。
//
// 泛型特化会在单态化窗口内翻译共享函数体：ResolvedFunc 可能来自另一
// 次特化（接口约束方法被解析成某个具体实现）。此时只在接收者类型与
// ResolvedFunc 的 owner 一致时才采用；直接调用（非特化窗口）始终信任
// 语义解析（枚举的 NIR 类型可能已退化成 i64，不能用短名比较）。
func (t *Translator) useResolvedFunc(resolved, varType string) bool {
	if resolved == "" || strings.Contains(varType, "<") {
		return false
	}
	if resolvedReceiverMatches(resolved, varType) {
		return true
	}
	// 带载荷枚举的 NIR 类型是 `Xxx_tagged`（跨包时可能是裸短名，如
	// `Value_tagged`），与语义层解析出的 `pkg.Xxx` 对不上。去掉后缀再比。
	if strings.HasSuffix(varType, "_tagged") {
		stripped := strings.TrimSuffix(varType, "_tagged")
		if resolvedReceiverMatches(resolved, stripped) {
			return true
		}
		i := strings.LastIndexByte(resolved, '.')
		if i > 0 && t.isEnumOwnerName(resolved[:i]) {
			return true
		}
	}
	// 枚举的 NIR 类型会退化成 i64（标签编码）：接收者类型串与
	// owner 短名对不上，但 ResolvedFunc 来自语义层的精确解析。
	if isNumericNIRType(varType) {
		i := strings.LastIndexByte(resolved, '.')
		if i > 0 && t.isEnumOwnerName(resolved[:i]) {
			return true
		}
	}
	return false
}

// isEnumOwnerName 判断 ResolvedFunc 的 owner（pkg.Type）是否是枚举类型。
func (t *Translator) isEnumOwnerName(owner string) bool {
	for _, name := range []string{owner, shortName(owner)} {
		_, isEnum := t.structFieldIndices[name]
		_, isStruct := t.structFields[name]
		if isEnum && !isStruct {
			return true
		}
	}
	return false
}

func isNumericNIRType(typ string) bool {
	switch typ {
	case "i1", "i8", "i16", "i32", "i64", "i128", "u8", "u16", "u32", "u64", "u128":
		return true
	}
	return false
}
