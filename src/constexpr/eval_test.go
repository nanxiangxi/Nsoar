package constexpr

import (
	"Nsoar/core"
	"Nsoar/lexer"
	"Nsoar/parser"
	"strings"
	"testing"
)

type fakeEnv struct {
	consts    map[string]Value
	qualified map[string]Value
	types     map[string]*core.Type
}

func (e *fakeEnv) LookupConst(name string) (Value, bool, error) {
	v, ok := e.consts[name]
	return v, ok, nil
}

func (e *fakeEnv) LookupQualifiedConst(pkg, name string) (Value, bool, error) {
	v, ok := e.qualified[pkg+"."+name]
	return v, ok, nil
}

func (e *fakeEnv) ResolveType(name string) *core.Type {
	if t, ok := e.types[name]; ok {
		return t
	}
	return core.ResolveTypeName(name)
}

func evalSource(t *testing.T, src string, env *fakeEnv) (Value, error) {
	t.Helper()
	tokens := lexer.Tokenize("package main\nval x := "+src, "test.nsr")
	program, diags := parser.Parse(tokens, "test.nsr")
	if len(diags.Errors()) > 0 {
		t.Fatalf("解析失败: %v", diags.Errors())
	}
	if len(program.Stmts) == 0 {
		t.Fatal("没有语句")
	}
	vs, ok := program.Stmts[0].(*parser.ValStmt)
	if !ok || len(vs.Values) != 1 {
		t.Fatalf("期望 ValStmt，得到 %T", program.Stmts[0])
	}
	return Eval(vs.Values[0], env)
}

func TestEvalArithmetic(t *testing.T) {
	env := &fakeEnv{}
	v, err := evalSource(t, "1 + 2 * 3", env)
	if err != nil {
		t.Fatal(err)
	}
	if v.Kind != KindInt || v.Int != 7 {
		t.Fatalf("期望 7，得到 %+v", v)
	}
}

func TestEvalFloatPromotion(t *testing.T) {
	v, err := evalSource(t, "1 + 2.5", &fakeEnv{})
	if err != nil {
		t.Fatal(err)
	}
	if v.Kind != KindFloat || v.Float != 3.5 || v.Type.Kind != core.TypeF64 {
		t.Fatalf("期望 3.5 f64，得到 %+v", v)
	}
}

func TestEvalStringConcatAndCompare(t *testing.T) {
	v, err := evalSource(t, `"ab" + "cd"`, &fakeEnv{})
	if err != nil || v.Str != "abcd" {
		t.Fatalf("拼接失败: %+v %v", v, err)
	}
	v, err = evalSource(t, `"abc" == "abc"`, &fakeEnv{})
	if err != nil || !v.Bool {
		t.Fatalf("比较失败: %+v %v", v, err)
	}
}

func TestEvalBoolLogic(t *testing.T) {
	v, err := evalSource(t, "true && !false", &fakeEnv{})
	if err != nil || !v.Bool {
		t.Fatalf("逻辑失败: %+v %v", v, err)
	}
}

func TestEvalBitwise(t *testing.T) {
	v, err := evalSource(t, "(1 << 3) | 2", &fakeEnv{})
	if err != nil || v.Int != 10 {
		t.Fatalf("位运算失败: %+v %v", v, err)
	}
}

func TestEvalDivZero(t *testing.T) {
	if _, err := evalSource(t, "1 / 0", &fakeEnv{}); err == nil {
		t.Fatal("期望除零错误")
	}
	if _, err := evalSource(t, "1 % 0", &fakeEnv{}); err == nil {
		t.Fatal("期望取模零错误")
	}
}

func TestEvalCast(t *testing.T) {
	v, err := evalSource(t, "i64(3.9)", &fakeEnv{})
	if err != nil || v.Int != 3 {
		t.Fatalf("float→int 失败: %+v %v", v, err)
	}
	v, err = evalSource(t, "i8(300)", &fakeEnv{})
	if err != nil || v.Int != 44 {
		t.Fatalf("i8 截断失败: %+v %v", v, err)
	}
	v, err = evalSource(t, "f64(3)", &fakeEnv{})
	if err != nil || v.Float != 3 {
		t.Fatalf("int→float 失败: %+v %v", v, err)
	}
}

func TestConvertRange(t *testing.T) {
	v, err := evalSource(t, "100 + 100", &fakeEnv{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Convert(v, core.I8Type, core.SourcePos{}); err == nil {
		t.Fatal("期望 i8 溢出错误")
	}
	if got, err := Convert(v, core.I16Type, core.SourcePos{}); err != nil || got.Int != 200 {
		t.Fatalf("i16 转换失败: %+v %v", got, err)
	}
	if _, err := Convert(Value{Kind: KindFloat, Type: core.F64Type, Float: 3.9}, core.I64Type, core.SourcePos{}); err == nil {
		t.Fatal("浮点隐式转整数应失败")
	}
}

func TestEvalArrayLiteral(t *testing.T) {
	v, err := evalSource(t, "[1, 2, 3]", &fakeEnv{})
	if err != nil {
		t.Fatal(err)
	}
	if v.Kind != KindArray || len(v.Elems) != 3 || v.Elems[2].Int != 3 {
		t.Fatalf("数组常量错误: %+v", v)
	}
	v, err = evalSource(t, "[]i64{}", &fakeEnv{})
	if err != nil || v.Kind != KindArray || v.Type.ElemType.Kind != core.TypeI64 {
		t.Fatalf("空数组常量错误: %+v %v", v, err)
	}
}

func TestEvalMapLiteral(t *testing.T) {
	v, err := evalSource(t, `{"a": 1, "b": 2}`, &fakeEnv{})
	if err != nil {
		t.Fatal(err)
	}
	if v.Kind != KindMap || len(v.Vals) != 2 || v.Vals[1].Int != 2 {
		t.Fatalf("Map 常量错误: %+v", v)
	}
}

func TestEvalStructLiteral(t *testing.T) {
	point := core.NewStructType("Point", []core.StructField{
		{Name: "x", Type: core.I64Type, Index: 0},
		{Name: "y", Type: core.I64Type, Index: 1},
	})
	env := &fakeEnv{types: map[string]*core.Type{"Point": point}}
	v, err := evalSource(t, "Point{ x: 3 }", env)
	if err != nil {
		t.Fatal(err)
	}
	if v.Kind != KindStruct || len(v.Fields) != 2 || v.Fields[0].Value.Int != 3 || v.Fields[1].Value.Int != 0 {
		t.Fatalf("结构体常量错误: %+v", v)
	}
}

func TestEvalConstRefs(t *testing.T) {
	env := &fakeEnv{
		consts:    map[string]Value{"A": {Kind: KindInt, Type: core.I64Type, Int: 2}},
		qualified: map[string]Value{"m.Limit": {Kind: KindInt, Type: core.I64Type, Int: 10}},
	}
	v, err := evalSource(t, "A + 3", env)
	if err != nil || v.Int != 5 {
		t.Fatalf("常量引用失败: %+v %v", v, err)
	}
	v, err = evalSource(t, "m.Limit * 2", env)
	if err != nil || v.Int != 20 {
		t.Fatalf("包常量引用失败: %+v %v", v, err)
	}
}

func TestEvalNonConst(t *testing.T) {
	_, err := evalSource(t, "f(1)", &fakeEnv{})
	if err == nil || !strings.Contains(err.Error(), "不是编译期常量表达式") {
		t.Fatalf("期望非常量错误，得到 %v", err)
	}
}
