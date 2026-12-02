package constexpr

import (
	"Nsoar/core"
	"Nsoar/parser"
	"math/big"
)

// Eval 求值一个编译期常量表达式。
func Eval(e parser.Expr, env Env) (Value, error) {
	switch x := e.(type) {
	case *parser.IntLit:
		// 超出 int64 的整数字面量（BigValue）：保留原文，供 128 位常量保真。
		if x.BigValue != "" {
			return Value{Kind: KindInt, Type: core.I64Type, Big: x.BigValue}, nil
		}
		return Value{Kind: KindInt, Type: core.I64Type, Int: x.Value}, nil
	case *parser.FloatLit:
		return Value{Kind: KindFloat, Type: core.F64Type, Float: x.Value}, nil
	case *parser.BoolLit:
		return Value{Kind: KindBool, Type: core.BoolType, Bool: x.Value}, nil
	case *parser.StringLit:
		return Value{Kind: KindString, Type: core.StringType, Str: x.Value}, nil
	case *parser.Identifier:
		if v, ok, err := env.LookupConst(x.Value); err != nil {
			return Value{}, err
		} else if ok {
			return v, nil
		}
		return Value{}, Errorf(x.GetPos(), "'%s' 不是编译期常量", x.Value)
	case *parser.InfixExpr:
		return evalInfix(x, env)
	case *parser.PrefixExpr:
		return evalPrefix(x, env)
	case *parser.CastExpr:
		v, err := Eval(x.Value, env)
		if err != nil {
			return Value{}, err
		}
		t := env.ResolveType(x.Target.Value)
		if t == nil {
			return Value{}, Errorf(x.Target.GetPos(), "未知的转换目标类型 '%s'", x.Target.Value)
		}
		return Cast(v, t, x.GetPos())
	case *parser.ArrayLit:
		return evalArray(x, env)
	case *parser.MapLit:
		return evalMap(x, env)
	case *parser.StructLit:
		return evalStruct(x, env)
	}
	return Value{}, Errorf(Pos(e), "该表达式不是编译期常量表达式")
}

func evalPrefix(x *parser.PrefixExpr, env Env) (Value, error) {
	v, err := Eval(x.Right, env)
	if err != nil {
		return Value{}, err
	}
	switch x.Operator {
	case "+":
		if !v.Type.IsNumeric() {
			return Value{}, Errorf(x.GetPos(), "一元 '+' 要求数值类型，得到 '%s'", v.Type)
		}
		return v, nil
	case "-":
		switch v.Kind {
		case KindInt:
			if v.Big != "" {
				if n, ok := new(big.Int).SetString(v.Big, 10); ok {
					n.Neg(n)
					if n.IsInt64() {
						return Value{Kind: KindInt, Type: v.Type, Int: n.Int64()}, nil
					}
					return Value{Kind: KindInt, Type: v.Type, Big: n.String()}, nil
				}
			}
			return Value{Kind: KindInt, Type: v.Type, Int: -v.Int}, nil
		case KindFloat:
			return Value{Kind: KindFloat, Type: v.Type, Float: -v.Float}, nil
		}
		return Value{}, Errorf(x.GetPos(), "一元 '-' 要求数值类型，得到 '%s'", v.Type)
	case "!":
		if v.Kind != KindBool {
			return Value{}, Errorf(x.GetPos(), "一元 '!' 要求 bool 类型，得到 '%s'", v.Type)
		}
		return Value{Kind: KindBool, Type: core.BoolType, Bool: !v.Bool}, nil
	}
	return Value{}, Errorf(x.GetPos(), "不支持的常量一元运算 '%s'", x.Operator)
}

func evalInfix(x *parser.InfixExpr, env Env) (Value, error) {
	// 包限定常量 pkg.Name
	if x.Operator == "." {
		left, ok := x.Left.(*parser.Identifier)
		if !ok {
			return Value{}, Errorf(x.GetPos(), "常量表达式中的 '.' 只支持 pkg.Name 常量引用")
		}
		right, ok := x.Right.(*parser.Identifier)
		if !ok {
			return Value{}, Errorf(x.GetPos(), "常量表达式中的 '.' 只支持 pkg.Name 常量引用")
		}
		if v, ok, err := env.LookupQualifiedConst(left.Value, right.Value); err != nil {
			return Value{}, err
		} else if ok {
			return v, nil
		}
		return Value{}, Errorf(x.GetPos(), "'%s.%s' 不是编译期常量", left.Value, right.Value)
	}

	l, err := Eval(x.Left, env)
	if err != nil {
		return Value{}, err
	}
	r, err := Eval(x.Right, env)
	if err != nil {
		return Value{}, err
	}

	switch x.Operator {
	case "+":
		if l.Kind == KindString || r.Kind == KindString {
			if l.Kind != KindString || r.Kind != KindString {
				return Value{}, Errorf(x.GetPos(), "字符串拼接要求两侧都是 string，得到 '%s' 和 '%s'", l.Type, r.Type)
			}
			return Value{Kind: KindString, Type: core.StringType, Str: l.Str + r.Str}, nil
		}
		return evalArith(x, l, r)
	case "-", "*", "/", "%":
		return evalArith(x, l, r)
	case "==", "!=", "<", ">", "<=", ">=":
		return evalCompare(x, l, r)
	case "&&", "||":
		if l.Kind != KindBool || r.Kind != KindBool {
			return Value{}, Errorf(x.GetPos(), "逻辑运算 '%s' 要求 bool 操作数，得到 '%s' 和 '%s'", x.Operator, l.Type, r.Type)
		}
		if x.Operator == "&&" {
			return Value{Kind: KindBool, Type: core.BoolType, Bool: l.Bool && r.Bool}, nil
		}
		return Value{Kind: KindBool, Type: core.BoolType, Bool: l.Bool || r.Bool}, nil
	case "&", "|", "^", "&^", "<<", ">>":
		return evalBitwise(x, l, r)
	}
	return Value{}, Errorf(x.GetPos(), "不支持的常量运算 '%s'", x.Operator)
}

func evalArith(x *parser.InfixExpr, l, r Value) (Value, error) {
	if !l.Type.IsNumeric() || !r.Type.IsNumeric() {
		return Value{}, Errorf(x.GetPos(), "运算符 '%s' 要求数值操作数，得到 '%s' 和 '%s'", x.Operator, l.Type, r.Type)
	}
	if x.Operator == "%" && (!l.Type.IsInteger() || !r.Type.IsInteger()) {
		return Value{}, Errorf(x.GetPos(), "取模 '%%' 要求整数操作数")
	}
	if l.Kind == KindFloat || r.Kind == KindFloat {
		a, b := toFloat(l), toFloat(r)
		if x.Operator == "%" {
			return Value{}, Errorf(x.GetPos(), "取模 '%%' 要求整数操作数")
		}
		switch x.Operator {
		case "+":
			return fval(a + b), nil
		case "-":
			return fval(a - b), nil
		case "*":
			return fval(a * b), nil
		case "/":
			return fval(a / b), nil
		}
	}
	t, err := promoteInt(l.Type, r.Type)
	if err != nil {
		return Value{}, Errorf(x.GetPos(), "%v", err)
	}
	// 任一侧是 128 位大常量（Big）：用 math/big 做精确运算，结果回填 Big。
	// 否则 `BIG - 10` 会按 int64 折叠（Big 的 Int 为 0）→ 静默丢高位。
	if l.Big != "" || r.Big != "" {
		return evalBigIntBinop(x, l, r, t)
	}
	a, b := l.Int, r.Int
	if x.Operator == "/" || x.Operator == "%" {
		if b == 0 {
			if x.Operator == "/" {
				return Value{}, Errorf(x.GetPos(), "常量表达式除以零")
			}
			return Value{}, Errorf(x.GetPos(), "常量表达式对零取模")
		}
	}
	switch x.Operator {
	case "+", "-", "*":
		// 用 math/big 做精确运算：int64 原生运算会静默回绕
		// （`val x i64 = 9223372036854775807 + 1` 曾得到 min i64）。
		// 这里**不按操作数类型报错**：字面量在带目标类型的上下文里应按
		// 目标类型解释（`val x u64 = maxi64 + 1` 合法）。结果超出 int64
		// 时以 Big 承载，由 Convert 按最终目标类型校验范围。
		ba, bb := big.NewInt(a), big.NewInt(b)
		res := new(big.Int)
		switch x.Operator {
		case "+":
			res.Add(ba, bb)
		case "-":
			res.Sub(ba, bb)
		case "*":
			res.Mul(ba, bb)
		}
		if !res.IsInt64() {
			return Value{Kind: KindInt, Type: t, Big: res.String()}, nil
		}
		return Value{Kind: KindInt, Type: t, Int: res.Int64()}, nil
	case "/":
		return Value{Kind: KindInt, Type: t, Int: a / b}, nil
	case "%":
		return Value{Kind: KindInt, Type: t, Int: a % b}, nil
	}
	return Value{}, Errorf(x.GetPos(), "不支持的常量运算 '%s'", x.Operator)
}

func evalCompare(x *parser.InfixExpr, l, r Value) (Value, error) {
	res := false
	if l.Kind == KindString || r.Kind == KindString {
		if l.Kind != KindString || r.Kind != KindString {
			return Value{}, Errorf(x.GetPos(), "字符串比较要求两侧都是 string")
		}
		switch x.Operator {
		case "==":
			res = l.Str == r.Str
		case "!=":
			res = l.Str != r.Str
		case "<":
			res = l.Str < r.Str
		case ">":
			res = l.Str > r.Str
		case "<=":
			res = l.Str <= r.Str
		case ">=":
			res = l.Str >= r.Str
		}
		return Value{Kind: KindBool, Type: core.BoolType, Bool: res}, nil
	}
	if l.Kind == KindBool || r.Kind == KindBool {
		if l.Kind != KindBool || r.Kind != KindBool {
			return Value{}, Errorf(x.GetPos(), "bool 只能与 bool 比较")
		}
		switch x.Operator {
		case "==":
			res = l.Bool == r.Bool
		case "!=":
			res = l.Bool != r.Bool
		default:
			return Value{}, Errorf(x.GetPos(), "bool 不支持运算符 '%s'", x.Operator)
		}
		return Value{Kind: KindBool, Type: core.BoolType, Bool: res}, nil
	}
	if !l.Type.IsNumeric() || !r.Type.IsNumeric() {
		return Value{}, Errorf(x.GetPos(), "比较要求数值、字符串或 bool 操作数")
	}
	if l.Kind == KindFloat || r.Kind == KindFloat {
		a, b := toFloat(l), toFloat(r)
		switch x.Operator {
		case "==":
			res = a == b
		case "!=":
			res = a != b
		case "<":
			res = a < b
		case ">":
			res = a > b
		case "<=":
			res = a <= b
		case ">=":
			res = a >= b
		}
	} else {
		// 含 128 位大常量（Big）：用 math/big 精确比较，避免按 int64（Big 的 Int 为 0）误判。
		var cmp int
		if l.Big != "" || r.Big != "" {
			toBig := func(v Value) *big.Int {
				if v.Big != "" {
					if n, ok := new(big.Int).SetString(v.Big, 10); ok {
						return n
					}
				}
				return big.NewInt(v.Int)
			}
			cmp = toBig(l).Cmp(toBig(r))
			switch x.Operator {
			case "==":
				res = cmp == 0
			case "!=":
				res = cmp != 0
			case "<":
				res = cmp < 0
			case ">":
				res = cmp > 0
			case "<=":
				res = cmp <= 0
			case ">=":
				res = cmp >= 0
			}
			return Value{Kind: KindBool, Type: core.BoolType, Bool: res}, nil
		}
		a, b := l.Int, r.Int
		switch x.Operator {
		case "==":
			res = a == b
		case "!=":
			res = a != b
		case "<":
			res = a < b
		case ">":
			res = a > b
		case "<=":
			res = a <= b
		case ">=":
			res = a >= b
		}
	}
	return Value{Kind: KindBool, Type: core.BoolType, Bool: res}, nil
}

func evalBitwise(x *parser.InfixExpr, l, r Value) (Value, error) {
	if l.Kind != KindInt || r.Kind != KindInt {
		return Value{}, Errorf(x.GetPos(), "位运算 '%s' 要求整数操作数", x.Operator)
	}
	if x.Operator == "<<" || x.Operator == ">>" {
		if r.Int < 0 || r.Int >= int64(intBits(l.Type)) {
			return Value{}, Errorf(x.GetPos(), "常量移位位数超出范围（0..%d）", intBits(l.Type)-1)
		}
		if x.Operator == "<<" {
			return Value{Kind: KindInt, Type: l.Type, Int: l.Int << uint(r.Int)}, nil
		}
		return Value{Kind: KindInt, Type: l.Type, Int: l.Int >> uint(r.Int)}, nil
	}
	t, err := promoteInt(l.Type, r.Type)
	if err != nil {
		return Value{}, Errorf(x.GetPos(), "%v", err)
	}
	switch x.Operator {
	case "&":
		return Value{Kind: KindInt, Type: t, Int: l.Int & r.Int}, nil
	case "|":
		return Value{Kind: KindInt, Type: t, Int: l.Int | r.Int}, nil
	case "^":
		return Value{Kind: KindInt, Type: t, Int: l.Int ^ r.Int}, nil
	case "&^":
		return Value{Kind: KindInt, Type: t, Int: l.Int &^ r.Int}, nil
	}
	return Value{}, Errorf(x.GetPos(), "不支持的位运算 '%s'", x.Operator)
}

func evalArray(x *parser.ArrayLit, env Env) (Value, error) {
	if len(x.Elems) == 0 {
		if x.TypeHint == nil {
			return Value{}, Errorf(x.GetPos(), "空数组常量必须写元素类型（如 []int{}）")
		}
		elem := env.ResolveType(x.TypeHint.Value)
		if elem == nil {
			return Value{}, Errorf(x.TypeHint.GetPos(), "未知的数组元素类型 '%s'", x.TypeHint.Value)
		}
		return Value{Kind: KindArray, Type: core.NewArrayType(elem)}, nil
	}
	elems := make([]Value, 0, len(x.Elems))
	for _, e := range x.Elems {
		v, err := Eval(e, env)
		if err != nil {
			return Value{}, err
		}
		elems = append(elems, v)
	}
	elemType, err := unifyValues(elems, x.GetPos())
	if err != nil {
		return Value{}, err
	}
	for i := range elems {
		conv, err := Convert(elems[i], elemType, x.GetPos())
		if err != nil {
			return Value{}, err
		}
		elems[i] = conv
	}
	return Value{Kind: KindArray, Type: core.NewArrayType(elemType), Elems: elems}, nil
}

func evalMap(x *parser.MapLit, env Env) (Value, error) {
	if len(x.Keys) != len(x.Vals) {
		return Value{}, Errorf(x.GetPos(), "Map 常量键值数量不一致")
	}
	keys := make([]Value, 0, len(x.Keys))
	vals := make([]Value, 0, len(x.Vals))
	for i := range x.Keys {
		k, err := Eval(x.Keys[i], env)
		if err != nil {
			return Value{}, err
		}
		if k.Kind != KindString {
			return Value{}, Errorf(x.Keys[i].GetPos(), "Map 常量的键必须是 string")
		}
		v, err := Eval(x.Vals[i], env)
		if err != nil {
			return Value{}, err
		}
		keys = append(keys, k)
		vals = append(vals, v)
	}
	valType := core.I64Type
	if len(vals) > 0 {
		t, err := unifyValues(vals, x.GetPos())
		if err != nil {
			return Value{}, err
		}
		valType = t
		for i := range vals {
			conv, err := Convert(vals[i], valType, x.GetPos())
			if err != nil {
				return Value{}, err
			}
			vals[i] = conv
		}
	}
	return Value{
		Kind: KindMap,
		Type: core.NewMapType(core.StringType, valType),
		Keys: keys,
		Vals: vals,
	}, nil
}

func evalStruct(x *parser.StructLit, env Env) (Value, error) {
	t := env.ResolveType(x.Name.Value)
	if t == nil || t.Kind != core.TypeStruct {
		return Value{}, Errorf(x.Name.GetPos(), "未知的结构体类型 '%s'", x.Name.Value)
	}
	fields := make([]FieldValue, 0, len(t.Fields))
	for _, f := range t.Fields {
		if f.Type != nil && isHandleType(f.Type) {
			return Value{}, Errorf(x.GetPos(), "结构体常量不能包含句柄字段 '%s'", f.Name)
		}
		ex, ok := x.Fields[f.Name]
		if !ok {
			zv, err := ZeroValue(f.Type)
			if err != nil {
				return Value{}, Errorf(x.GetPos(), "结构体字段 '%s'：%v", f.Name, err)
			}
			fields = append(fields, FieldValue{Name: f.Name, Value: zv})
			continue
		}
		v, err := Eval(ex, env)
		if err != nil {
			return Value{}, err
		}
		conv, err := Convert(v, f.Type, ex.GetPos())
		if err != nil {
			return Value{}, err
		}
		fields = append(fields, FieldValue{Name: f.Name, Value: conv})
	}
	for name := range x.Fields {
		if !structHasField(t, name) {
			return Value{}, Errorf(x.GetPos(), "结构体 '%s' 没有字段 '%s'", t.Name, name)
		}
	}
	return Value{Kind: KindStruct, Type: t, Name: t.Name, Fields: fields}, nil
}

func isHandleType(t *core.Type) bool {
	if t == nil {
		return false
	}
	return t.Kind == core.TypeChan || t.Kind == core.TypeTask || t.Kind == core.TypeShared
}

func structHasField(t *core.Type, name string) bool {
	for _, f := range t.Fields {
		if f.Name == name {
			return true
		}
	}
	return false
}

func fval(v float64) Value {
	return Value{Kind: KindFloat, Type: core.F64Type, Float: v}
}

func toFloat(v Value) float64 {
	if v.Kind == KindFloat {
		return v.Float
	}
	return float64(v.Int)
}

// unifyValues 把一组常量统一到同一类型（数值按提升规则，其余要求完全相等）。
func unifyValues(vals []Value, pos core.SourcePos) (*core.Type, error) {
	t := vals[0].Type
	for _, v := range vals[1:] {
		var err error
		t, err = commonType(t, v.Type)
		if err != nil {
			return nil, Errorf(pos, "%v", err)
		}
	}
	return t, nil
}

// commonType 返回两个类型统一后的类型。数值提升，其他类型必须相等。
func commonType(a, b *core.Type) (*core.Type, error) {
	if a == nil || b == nil {
		return nil, Errorf(core.SourcePos{}, "无法确定常量类型")
	}
	if a.Equals(b) {
		return a, nil
	}
	if a.IsNumeric() && b.IsNumeric() {
		if a.IsFloat() || b.IsFloat() {
			return core.F64Type, nil
		}
		return promoteInt(a, b)
	}
	return nil, Errorf(core.SourcePos{}, "常量类型不一致：'%s' 与 '%s'", a, b)
}

// promoteInt 同符号整数取较宽类型；混合符号报错。
func promoteInt(a, b *core.Type) (*core.Type, error) {
	if !a.IsInteger() || !b.IsInteger() {
		return nil, Errorf(core.SourcePos{}, "整数提升要求整数类型")
	}
	if a.IsSigned() != b.IsSigned() {
		return nil, Errorf(core.SourcePos{}, "常量表达式不能混合有符号与无符号整数")
	}
	if intBits(a) >= intBits(b) {
		return a, nil
	}
	return b, nil
}

func intBits(t *core.Type) int {
	switch t.Kind {
	case core.TypeI8, core.TypeU8:
		return 8
	case core.TypeI16, core.TypeU16:
		return 16
	case core.TypeI32, core.TypeU32:
		return 32
	case core.TypeI64, core.TypeU64:
		return 64
	case core.TypeI128, core.TypeU128:
		return 128
	}
	return 64
}

// ZeroValue 生成类型的零值常量。
func ZeroValue(t *core.Type) (Value, error) {
	if t == nil {
		return Value{}, Errorf(core.SourcePos{}, "零值类型未知")
	}
	switch {
	case t.IsInteger():
		return Value{Kind: KindInt, Type: t}, nil
	case t.IsFloat():
		return Value{Kind: KindFloat, Type: t}, nil
	case t.Kind == core.TypeBool:
		return Value{Kind: KindBool, Type: t}, nil
	case t.Kind == core.TypeString:
		return Value{Kind: KindString, Type: t}, nil
	case t.Kind == core.TypeArray:
		return Value{Kind: KindArray, Type: t}, nil
	case t.Kind == core.TypeMap:
		return Value{Kind: KindMap, Type: t}, nil
	case t.Kind == core.TypeStruct:
		fields := make([]FieldValue, 0, len(t.Fields))
		for _, f := range t.Fields {
			zv, err := ZeroValue(f.Type)
			if err != nil {
				return Value{}, err
			}
			fields = append(fields, FieldValue{Name: f.Name, Value: zv})
		}
		return Value{Kind: KindStruct, Type: t, Name: t.Name, Fields: fields}, nil
	}
	return Value{}, Errorf(core.SourcePos{}, "类型 '%s' 没有常量零值", t)
}

// truncToWidth 按位宽截断到有符号/无符号表示。
func truncToWidth(v int64, bits int) int64 {
	if bits >= 64 {
		return v
	}
	mask := int64(1)<<uint(bits) - 1
	v &= mask
	if v&(1<<uint(bits-1)) != 0 {
		v -= int64(1) << uint(bits)
	}
	return v
}


// evalBigIntBinop 用 math/big 对含 128 位大常量的整数二元运算精确求值。
// 结果以十进制串回填 Big 字段（保持 128 位精度）。
func evalBigIntBinop(x *parser.InfixExpr, l, r Value, t *core.Type) (Value, error) {
	toBig := func(v Value) *big.Int {
		if v.Big != "" {
			if n, ok := new(big.Int).SetString(v.Big, 10); ok {
				return n
			}
		}
		return big.NewInt(v.Int)
	}
	a, b := toBig(l), toBig(r)
	res := new(big.Int)
	switch x.Operator {
	case "+":
		res.Add(a, b)
	case "-":
		res.Sub(a, b)
	case "*":
		res.Mul(a, b)
	case "/":
		if b.Sign() == 0 {
			return Value{}, Errorf(x.GetPos(), "常量表达式除以零")
		}
		res.Quo(a, b)
	case "%":
		if b.Sign() == 0 {
			return Value{}, Errorf(x.GetPos(), "常量表达式对零取模")
		}
		res.Rem(a, b)
	default:
		return Value{}, Errorf(x.GetPos(), "不支持的常量运算 '%s'", x.Operator)
	}
	// 能装进 int64 时回落 Int（保持下游 int 路径），否则保留 Big。
	if res.IsInt64() {
		return Value{Kind: KindInt, Type: t, Int: res.Int64()}, nil
	}
	return Value{Kind: KindInt, Type: t, Big: res.String()}, nil
}
