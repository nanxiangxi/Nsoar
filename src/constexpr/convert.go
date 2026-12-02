package constexpr

import (
	"Nsoar/core"
	"Nsoar/parser"
	"math"
	"math/big"
)

// Convert 把常量转换为目标类型（用于显式类型标注/复合字面量字段）。
// 隐式规则：整数只能转为可表示的整数或浮点；浮点不能隐式转整数。
func Convert(v Value, target *core.Type, pos core.SourcePos) (Value, error) {
	if target == nil {
		return Value{}, Errorf(pos, "目标类型未知")
	}
	// Big 常量的范围校验必须在「类型相同就直接返回」之前做：
	// `val z := maxi64 + 1` 的推断类型正是 i64，若先命中 v.Type 相等
	// 捷径，超宽常量会原样落进 IR，被 LLVM 静默截断。
	if v.Kind == KindInt && v.Big != "" && target.IsInteger() {
		n, ok := new(big.Int).SetString(v.Big, 10)
		if !ok {
			return Value{}, Errorf(pos, "无效的整数字面量: %s", v.Big)
		}
		if !bigFits(n, target) {
			return Value{}, Errorf(pos, "常量 %s 超出类型 '%s' 的表示范围", v.Big, target)
		}
	}
	if v.Type != nil && v.Type.Equals(target) {
		v.Type = target
		return v, nil
	}
	if target.IsNumeric() {
		if v.Kind == KindFloat {
			if target.IsInteger() {
				return Value{}, Errorf(pos, "不能将浮点常量隐式转换为整数类型 '%s'（请显式转换）", target)
			}
			if !floatFits(v.Float, target) {
				return Value{}, Errorf(pos, "常量 %v 超出类型 '%s' 的表示范围", v.Float, target)
			}
			return Value{Kind: KindFloat, Type: target, Float: v.Float}, nil
		}
		if v.Kind != KindInt {
			return Value{}, Errorf(pos, "不能将 '%s' 常量转换为 '%s'", v.Type, target)
		}
		if target.IsFloat() {
			// 大整数常量转浮点：无 Big 时用 Int；有 Big 时 int64 已溢出，
			// 走 strconv 解析（极少见，保守用 0 会更好？——此处保持 Int 路径）。
			return Value{Kind: KindFloat, Type: target, Float: float64(v.Int)}, nil
		}
		// 128 位常量（Big）：int64 装不下，保留原始十进制串（D377）。
		// 目标为整数类型时原样传递 Big，由下游 materializeConst 发 BigVal。
		// 必须先按目标类型校验范围：LLVM 在 i128 常量上会**静默截断**高位
		// （`val x i128 = 2^127` 曾回绕成 -2^127）。
		if v.Big != "" {
			n, ok := new(big.Int).SetString(v.Big, 10)
			if !ok {
				return Value{}, Errorf(pos, "无效的整数字面量: %s", v.Big)
			}
			if !bigFits(n, target) {
				return Value{}, Errorf(pos, "常量 %s 超出类型 '%s' 的表示范围", v.Big, target)
			}
			return Value{Kind: KindInt, Type: target, Big: v.Big}, nil
		}
		if !intFits(v.Int, target) {
			return Value{}, Errorf(pos, "常量 %d 超出类型 '%s' 的表示范围", v.Int, target)
		}
		return Value{Kind: KindInt, Type: target, Int: v.Int}, nil
	}
	switch target.Kind {
	case core.TypeBool:
		if v.Kind != KindBool {
			return Value{}, Errorf(pos, "不能将 '%s' 常量初始化为 'bool'", v.Type)
		}
		return Value{Kind: KindBool, Type: target, Bool: v.Bool}, nil
	case core.TypeString:
		if v.Kind != KindString {
			return Value{}, Errorf(pos, "不能将 '%s' 常量初始化为 'string'", v.Type)
		}
		return Value{Kind: KindString, Type: target, Str: v.Str}, nil
	case core.TypeArray:
		if v.Kind != KindArray {
			return Value{}, Errorf(pos, "不能将 '%s' 常量初始化为数组", v.Type)
		}
		elems := make([]Value, len(v.Elems))
		for i := range v.Elems {
			cv, err := Convert(v.Elems[i], target.ElemType, pos)
			if err != nil {
				return Value{}, err
			}
			elems[i] = cv
		}
		return Value{Kind: KindArray, Type: target, Elems: elems}, nil
	case core.TypeMap:
		if v.Kind != KindMap {
			return Value{}, Errorf(pos, "不能将 '%s' 常量初始化为 Map", v.Type)
		}
		if target.KeyType == nil || target.KeyType.Kind != core.TypeString {
			return Value{}, Errorf(pos, "Map 常量只支持 string 键")
		}
		vals := make([]Value, len(v.Vals))
		for i := range v.Vals {
			cv, err := Convert(v.Vals[i], target.ValueType, pos)
			if err != nil {
				return Value{}, err
			}
			vals[i] = cv
		}
		return Value{Kind: KindMap, Type: target, Keys: v.Keys, Vals: vals}, nil
	case core.TypeStruct:
		if v.Kind != KindStruct || v.Name != target.Name {
			return Value{}, Errorf(pos, "不能将 '%s' 常量初始化为 '%s'", v.Type, target)
		}
		fields := make([]FieldValue, 0, len(target.Fields))
		for _, f := range target.Fields {
			fv, ok := fieldByName(v.Fields, f.Name)
			if !ok {
				return Value{}, Errorf(pos, "结构体常量缺少字段 '%s'", f.Name)
			}
			cv, err := Convert(fv, f.Type, pos)
			if err != nil {
				return Value{}, err
			}
			fields = append(fields, FieldValue{Name: f.Name, Value: cv})
		}
		return Value{Kind: KindStruct, Type: target, Name: target.Name, Fields: fields}, nil
	}
	return Value{}, Errorf(pos, "类型 '%s' 不支持编译期常量初始化", target)
}

// Cast 执行显式数值转换（与运行时 int(...)/float(...) 语义一致）：
// 整数按位宽截断，浮点转整数向零截断。
func Cast(v Value, target *core.Type, pos core.SourcePos) (Value, error) {
	if target == nil || !target.IsNumeric() {
		return Value{}, Errorf(pos, "显式转换目标必须是数值类型")
	}
	if !v.Type.IsNumeric() {
		return Value{}, Errorf(pos, "显式转换要求数值操作数，得到 '%s'", v.Type)
	}
	if target.IsFloat() {
		var f float64
		if v.Kind == KindFloat {
			f = v.Float
		} else {
			f = float64(v.Int)
		}
		if target.Kind == core.TypeF32 {
			if math.Abs(f) > math.MaxFloat32 {
				return Value{}, Errorf(pos, "常量 %v 超出 float32 表示范围", f)
			}
			f = float64(float32(f))
		}
		return Value{Kind: KindFloat, Type: target, Float: f}, nil
	}
	// 目标整数
	var i int64
	if v.Kind == KindFloat {
		f := v.Float
		if math.IsNaN(f) || math.IsInf(f, 0) || f >= math.MaxInt64 || f < math.MinInt64 {
			return Value{}, Errorf(pos, "浮点常量 %v 无法转换为整数", f)
		}
		i = int64(f) // 向零截断
	} else {
		i = v.Int
	}
	return Value{Kind: KindInt, Type: target, Int: truncToWidth(i, intBits(target))}, nil
}

func fieldByName(fields []FieldValue, name string) (Value, bool) {
	for _, f := range fields {
		if f.Name == name {
			return f.Value, true
		}
	}
	return Value{}, false
}

func intFits(v int64, t *core.Type) bool {
	bits := intBits(t)
	if t.IsSigned() {
		if bits >= 64 {
			return true
		}
		min := -(int64(1) << uint(bits-1))
		max := int64(1)<<uint(bits-1) - 1
		return v >= min && v <= max
	}
	// 无符号：负数不允许；64 位时 int64 正数一定可表示（u64 上限大于 int64）。
	if v < 0 {
		return false
	}
	if bits >= 64 {
		return true
	}
	max := uint64(1)<<uint(bits) - 1
	return uint64(v) <= max
}

// bigFits 判断任意精度整数是否落在目标整数类型的表示范围内。
// 仅用于 Big 常量（超出 int64）；宽度来自 intBits，128 位由 big.Int 精确比较。
func bigFits(n *big.Int, t *core.Type) bool {
	bits := uint(intBits(t))
	if t.IsSigned() {
		lim := new(big.Int).Lsh(big.NewInt(1), bits-1)
		min := new(big.Int).Neg(new(big.Int).Set(lim))
		max := new(big.Int).Sub(lim, big.NewInt(1))
		return n.Cmp(min) >= 0 && n.Cmp(max) <= 0
	}
	if n.Sign() < 0 {
		return false
	}
	max := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), bits), big.NewInt(1))
	return n.Cmp(max) <= 0
}

func floatFits(f float64, t *core.Type) bool {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return false
	}
	if t.Kind == core.TypeF32 {
		return math.Abs(f) <= math.MaxFloat32
	}
	return true
}

// FloatFits 判断浮点常量能否由目标浮点类型表示（f32 上限检查）。
func FloatFits(f float64, t *core.Type) bool { return floatFits(f, t) }

// IsBitwiseOrShiftExpr 判断表达式顶层是否是位运算/移位。
// 规范 11_operators.md：位运算与移位按**声明位宽**回绕，不是溢出错误。
func IsBitwiseOrShiftExpr(e parser.Expr) bool {
	inf, ok := e.(*parser.InfixExpr)
	if !ok {
		return false
	}
	switch inf.Operator {
	case "<<", ">>", "&", "|", "^", "&^":
		return true
	}
	return false
}

// WrapToType 把整数常量按目标类型的位宽与符号回绕（用于位运算/移位常量）。
// 例：i8 目标下 1<<7 得到 -128，0x7F|0x80 得到 -1。
func WrapToType(v Value, t *core.Type) Value {
	if t == nil || !t.IsInteger() || v.Kind != KindInt || v.Big != "" {
		return v
	}
	bits := intBits(t)
	if bits <= 0 || bits > 64 {
		return v
	}
	if bits == 64 {
		// int64 已是 64 位位模式；u64 也按同一位模式承载（打印走无符号）。
		return Value{Kind: KindInt, Type: t, Int: v.Int}
	}
	mask := uint64(1)<<uint(bits) - 1
	u := uint64(v.Int) & mask
	if t.IsSigned() && u >= uint64(1)<<uint(bits-1) {
		return Value{Kind: KindInt, Type: t, Int: int64(u) - int64(uint64(1)<<uint(bits))}
	}
	return Value{Kind: KindInt, Type: t, Int: int64(u)}
}
