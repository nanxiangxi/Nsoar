package nirlower

import (
	"Nsoar/nir"
	"strings"
	"testing"
)

// §8 D3：desc 字符串解析已删除；测试直接构造等价 descNode
// （形状与旧 desc 串 S1 D<drop>...、T3-2-2-@0-@0-1-i、S2mssamss 一致）。
const (
	testDropID   = "aa13e288701476f2"
	testDropFunc = "Inner.drop"
)

func newTestLowerer() *lowerer {
	l := &lowerer{module: &nir.Module{}, dropperFuncs: map[string]string{testDropID: testDropFunc}, clonerFuncs: map[string]string{}}
	l.arrayDrops = map[string]string{}
	l.structDrops = map[string]string{}
	l.enumDrops = map[string]string{}
	l.mapDrops = map[string]string{}
	l.mapCbs = map[string]string{}
	l.userDrops = map[string]string{}
	l.fragDrops = map[string]string{}
	l.arrayClones = map[string]string{}
	l.structClones = map[string]string{}
	l.enumClones = map[string]string{}
	l.mapClones = map[string]string{}
	l.mapCloneCbs = map[string]string{}
	l.userClones = map[string]string{}
	l.fragClones = map[string]string{}
	return l
}

// testDropRoot 结构体 { Inner }，Inner 带用户析构。
func testDropRoot(dropper string) descNode {
	inner := descNode{kind: 'S', fields: []descNode{{kind: 'i'}}}
	return descNode{kind: 'S', fields: []descNode{
		{kind: 'D', dropper: dropper, fields: []descNode{inner}},
	}}
}

func TestUserDropperSupported(t *testing.T) {
	root := testDropRoot(testDropFunc)
	if root.kind != 'S' || len(root.fields) != 1 {
		t.Fatalf("root = %+v", root)
	}
	f := root.fields[0]
	if f.kind != 'D' || f.dropper != testDropFunc {
		t.Fatalf("field = %+v, want D(%s)", f, testDropFunc)
	}
	if !newTestLowerer().nodeSupported(root) {
		t.Fatal("root not supported")
	}
}

func TestPlanDropperStruct(t *testing.T) {
	l := newTestLowerer()
	name, ok := l.ensureStructDrop(testDropRoot(testDropFunc))
	if !ok || name == "" {
		t.Fatalf("ensureStructDrop failed (name=%q ok=%v)", name, ok)
	}
	// 应生成两个函数：用户析构包装 + 结构体析构。
	if got := len(l.module.Functions); got != 2 {
		t.Fatalf("generated %d functions, want 2", got)
	}
}

// 未知 dropID：类型不可展开。
func TestUnknownDropperFallsBack(t *testing.T) {
	if newTestLowerer().nodeSupported(testDropRoot("")) {
		t.Fatal("unknown dropper must be unsupported")
	}
}

// 递归枚举（`enum Tree { Node(l Tree, r Tree) Leaf(v i64) }`）：成环字段
// 是 'R' 节点，生成自递归 fragdrop。
const testRecEnumTable = "T3-2-2-@0-@0-1-i"

func testRecEnumRoot() descNode {
	r := func() descNode { return descNode{kind: 'R', frag: 0, table: testRecEnumTable} }
	return descNode{kind: 'T', bodySlots: 3, variants: [][]descNode{
		{r(), r()},
		{{kind: 'i'}},
	}}
}

func TestRecursiveEnumSupported(t *testing.T) {
	l := newTestLowerer()
	root := testRecEnumRoot()
	if root.kind != 'T' || len(root.variants) != 2 {
		t.Fatalf("root = %+v", root)
	}
	for i, f := range root.variants[0] {
		if f.kind != 'R' || f.frag != 0 || f.table != testRecEnumTable {
			t.Fatalf("variant0 field%d = %+v, want R(0)", i, f)
		}
	}
	if !l.nodeSupported(root) {
		t.Fatal("recursive enum must be supported")
	}
}

func TestPlanRecursiveEnum(t *testing.T) {
	l := newTestLowerer()
	name, ok := l.ensureEnumDrop(testRecEnumRoot())
	if !ok || name == "" {
		t.Fatalf("ensureEnumDrop failed (name=%q ok=%v)", name, ok)
	}
	// enumdrop + 自递归 fragdrop
	if got := len(l.module.Functions); got != 2 {
		t.Fatalf("generated %d functions, want 2", got)
	}
	var frag *nir.Function
	for _, fn := range l.module.Functions {
		if strings.HasPrefix(fn.Name, "fragdrop_") {
			frag = fn
		}
	}
	if frag == nil {
		t.Fatal("fragdrop not generated")
	}
	calls := 0
	for _, b := range frag.Blocks {
		for _, inst := range b.Instrs {
			if c, ok := inst.(*nir.CallInst); ok && c.Func == frag.Name {
				calls++
			}
		}
	}
	if calls != 2 {
		t.Fatalf("self calls = %d, want 2 (Node payload)", calls)
	}
}

// Map 作为结构体字段 / 数组元素（S2-E1）：'m' 节点带键种类，数组元素
// 是 Map 句柄，析构走 nsoar_map_walk_h + 生成的遍历回调。
func testMapRoot() descNode {
	m := descNode{kind: 'm', keyKind: 's', fields: []descNode{{kind: 's'}}}
	return descNode{kind: 'S', fields: []descNode{m, {kind: 'a', fields: []descNode{m}}}}
}

func TestNestedMapShape(t *testing.T) {
	root := testMapRoot()
	if root.kind != 'S' || len(root.fields) != 2 {
		t.Fatalf("root = %+v", root)
	}
	m := root.fields[0]
	if m.kind != 'm' || m.keyKind != 's' || m.fields[0].kind != 's' {
		t.Fatalf("field0 = %+v, want m(s,s)", m)
	}
	a := root.fields[1]
	if a.kind != 'a' || a.fields[0].kind != 'm' {
		t.Fatalf("field1 = %+v, want a(m)", a)
	}
}

func TestPlanNestedMap(t *testing.T) {
	l := newTestLowerer()
	name, ok := l.ensureStructDrop(testMapRoot())
	if !ok || name == "" {
		t.Fatalf("ensureStructDrop failed (name=%q ok=%v)", name, ok)
	}
	// structdrop + mapdrop（字段 Map）+ mapdrop 遍历回调 + arrdrop（[]Map 元素）
	// 注：Map 析构现在同时负责存储回收，因此每个 Map 形态都生成独立
	// mapdrop（有键/值析构时再生成遍历回调）。
	if got := len(l.module.Functions); got != 4 {
		t.Fatalf("generated %d functions, want 4", got)
	}
}
