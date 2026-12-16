// fuzzdiff —— 静默错值差分生成器（A 项：正确性加固）
//
// 思路：用 **Go 侧独立实现的一份语义** 作为 oracle，生成随机但确定的
// Nsoar 程序，同时产出：
//
//	main.nsr       —— 被测程序
//	main.expected  —— oracle 逐行算出的期望输出
//
// 然后交给 `nsoar test <outdir>` 对比。任何不一致 = 编译器在某个位置静默
// 给出了错值，正是历史上 D 系列缺陷的模式：
//
//   - 窄类型写宽槽（map[string]bool 读 false 得 true、i8/i16/u8 同理）
//   - 别名泄漏（for-in 迭代变量、同名遮蔽、作用域残留）
//   - 容器元素密集存储（窄元素相邻覆盖）
//
// **oracle 必须独立**：wraparound / 窄化 / 容器读写全部在 Go 里重写一遍，
// 不复用编译器任何代码。两边同时错成一样的概率极低。
//
// 用法：
//
//	go run ./difftool/fuzzdiff -seed 1 -count 200 -out /tmp/fuzzdiff
//	./Nsoar/bin/nsoar.exe test /tmp/fuzzdiff
package main

import (
	"flag"
	"fmt"
	"math/big"
	"math/rand"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// ---------- oracle：独立的一份整数语义 ----------

// narrow 描述一个窄整数类型：位宽 + 是否有符号。
type narrow struct {
	name   string
	bits   uint
	signed bool
}

// wrap 把 v 按该类型宽度/符号回绕。
func (n narrow) wrap(v int64) int64 {
	if n.bits >= 64 {
		return v
	}
	mask := int64(1)<<n.bits - 1
	v &= mask
	if n.signed && v&(int64(1)<<(n.bits-1)) != 0 {
		v -= int64(1) << n.bits
	}
	return v
}

// repr 返回该窄类型下 v 的十进制字符串（与 fmt.ToString 一致）。
func (n narrow) repr(v int64) string { return strconv.FormatInt(n.wrap(v), 10) }

var narrows = []narrow{
	{"i8", 8, true}, {"u8", 8, false},
	{"i16", 16, true}, {"u16", 16, false},
	{"i32", 32, true}, {"u32", 32, false},
}

// ---------- 单用例程序生成 ----------

type prog struct {
	r    *rand.Rand
	uid  int             // 每个用例内的唯一后缀，避免变量名冲突
	decl strings.Builder // 顶层声明（结构体等）
	body strings.Builder
	out  strings.Builder

	// 结构体用例跨两个阶段（类型声明在顶层、读写体在 main 里），
	// 生成参数先存在这里。
	structType   string
	structNarrow narrow
	structV0     int64
	structV1     int64

	// 「结构体字段里放 Map」用例的类型声明也在顶层，同样先规划。
	structFieldMapType   string
	structFieldMapNarrow narrow

	// 带载荷枚举的类型声明同样在顶层，先规划。
	structEnumType   string
	structEnumNarrow narrow

	// interface 用例的结构体类型 + 字段窄类型（顶层声明）。
	ifaceType   string
	ifaceNarrow narrow

	// embed 用例的数据文件（文件名 → 内容），主循环写到用例目录。
	extraFiles map[string]string
	// embed 用例：嵌入内容 + 变量名。
	embedContent string
	embedVar     string

	// 最近一次 name() 生成的名字（并发用例里要复用）。
	lastName string
}

func (p *prog) emit(format string, args ...any) { fmt.Fprintf(&p.body, format, args...) }
func (p *prog) expect(line string)              { p.out.WriteString(line); p.out.WriteString("\n") }

// name 生成一个唯一局部名（base + 自增序号）。
// 必须自增：同一个 base 在循环里多次调用时，若返回同名会生成重复声明。
func (p *prog) name(base string) string {
	p.uid++
	p.lastName = fmt.Sprintf("%s%d", base, p.uid)
	return p.lastName
}

func (p *prog) pickNarrow() narrow { return narrows[p.r.Intn(len(narrows))] }

// pickValue 取边界敏感的值：最小/最大/0/±1/越界一位。
func (p *prog) pickValue(n narrow) int64 {
	var minV, maxV int64
	if n.signed {
		maxV = int64(1)<<(n.bits-1) - 1
		minV = -(int64(1) << (n.bits - 1))
	} else {
		maxV = int64(1)<<n.bits - 1
	}
	cand := []int64{minV, maxV, 0, 1, -1, minV - 1, maxV + 1, maxV / 2, minV / 2}
	return cand[p.r.Intn(len(cand))]
}

// caseMapNarrow：Map 窄值逐项 set + 读回。
func (p *prog) caseMapNarrow() {
	n := p.pickNarrow()
	m := p.name("m")
	keys := []string{"a", "b", "c", "d"}
	p.emit("    val mut %s map[string]%s = {}\n", m, n.name)
	vals := make([]int64, 0, len(keys))
	for _, k := range keys {
		v := p.pickValue(n)
		vals = append(vals, v)
		p.emit("    %s[\"%s\"] = %s(%d)\n", m, k, n.name, v)
	}
	for i, k := range keys {
		p.emit("    fmt.Println(fmt.ToString(%s[\"%s\"]))\n", m, k)
		p.expect(n.repr(vals[i]))
	}
}

// caseMapLiteral：Map 字面量（独立代码路径）。
func (p *prog) caseMapLiteral() {
	n := p.pickNarrow()
	m := p.name("lit")
	v1, v2 := p.pickValue(n), p.pickValue(n)
	p.emit("    val %s map[string]%s = {\"x\": %s(%d), \"y\": %s(%d)}\n",
		m, n.name, n.name, v1, n.name, v2)
	p.emit("    fmt.Println(fmt.ToString(%s[\"x\"]))\n", m)
	p.expect(n.repr(v1))
	p.emit("    fmt.Println(fmt.ToString(%s[\"y\"]))\n", m)
	p.expect(n.repr(v2))
}

// caseArrayNarrow：数组窄元素密集存储 + 逐项读回。
func (p *prog) caseArrayNarrow() {
	n := p.pickNarrow()
	a := p.name("a")
	cnt := 2 + p.r.Intn(5)
	p.emit("    val mut %s []%s = []\n", a, n.name)
	vals := make([]int64, 0, cnt)
	for i := 0; i < cnt; i++ {
		v := p.pickValue(n)
		vals = append(vals, v)
		p.emit("    %s.push(%s(%d))\n", a, n.name, v)
	}
	p.emit("    fmt.Println(fmt.ToString(%s.len()))\n", a)
	p.expect(strconv.Itoa(cnt))
	for i := 0; i < cnt; i++ {
		p.emit("    assume(%s.len() > %d)\n", a, i)
		p.emit("    fmt.Println(fmt.ToString(%s[%d]))\n", a, i)
		p.expect(n.repr(vals[i]))
	}
}

// caseStructNarrow：结构体窄字段的读写（字段偏移 + 窄写槽）。
// 类型声明由 planStructNarrow 在顶层生成。
func (p *prog) caseStructNarrow() {
	typ, n := p.structType, p.structNarrow
	sv := p.name("sv")
	p.emit("    val mut %s := %s { f: %s(%d) }\n", sv, typ, n.name, p.structV0)
	p.emit("    fmt.Println(fmt.ToString(%s.f))\n", sv)
	p.expect(n.repr(p.structV0))
	p.emit("    %s.f = %s(%d)\n", sv, n.name, p.structV1)
	p.emit("    fmt.Println(fmt.ToString(%s.f))\n", sv)
	p.expect(n.repr(p.structV1))
}

// caseForShadow：for-in 迭代变量作用域（别名泄漏形态）。
// Map 遍历顺序未指定，因此只比较循环外的短名与键数量。
func (p *prog) caseForShadow() {
	keys := p.name("keys")
	src := p.name("src")
	outer := p.name("outer")
	p.emit("    val mut %s []string = []\n", keys)
	p.emit("    val mut %s map[string]i64 = {\"a\": 1, \"b\": 2, \"c\": 3}\n", src)
	p.emit("    val %s := \"outer\"\n", outer)
	iter := p.name("k")
	p.emit("    for %s in %s\n    {\n        %s.push(%s)\n    }\n", iter, src, keys, iter)
	p.emit("    fmt.Println(%s)\n", outer)
	p.expect("outer")
	p.emit("    fmt.Println(fmt.ToString(%s.len()))\n", keys)
	p.expect("3")
}

// caseLoopPushFresh：循环里**新建**的值被 push 进循环外数组。
//
// 历史缺陷（enum/71）：循环内 push 新建枚举/结构体时，本体被分配进循环体
// 的 arena region，每轮块退出即回收；数组元素句柄指向复用内存 → 读回全是
// 最后一轮的值。这里用「每轮不同的值」直接暴露该形态。
//
// oracle：容器内容 = 每轮 push 的值（顺序固定，无副作用）。
func (p *prog) caseLoopPushFresh() {
	n := p.pickNarrow()
	arr := p.name("lp")
	idx := p.name("lpi")
	cnt := 3 + p.r.Intn(4)
	p.emit("    val mut %s []%s = []\n", arr, n.name)
	p.emit("    val mut %s := i64(0)\n", idx)
	p.emit("    for %s < %d\n    {\n", idx, cnt)
	p.emit("        %s.push(%s(i64(%s) * 7))\n", arr, n.name, idx)
	p.emit("        %s = %s + 1\n    }\n", idx, idx)
	p.emit("    fmt.Println(fmt.ToString(%s.len()))\n", arr)
	p.expect(strconv.Itoa(cnt))
	for i := 0; i < cnt; i++ {
		p.emit("    assume(%s.len() > %d)\n", arr, i)
		p.emit("    fmt.Println(fmt.ToString(%s[%d]))\n", arr, i)
		p.expect(n.repr(int64(i) * 7))
	}
}

// caseBlockEscape：块内新建容器并写回外层变量，块退出后仍能正确读。
//
// 历史缺陷（memory/112）：块内新建 arena 值写回外层变量后，块退出时 arena
// 整块释放 → 外层变量悬垂（ASan 报 use-after-free）。这里在块内新建 Map、
// 写入键值、赋给外层变量，块外按键读回。
func (p *prog) caseBlockEscape() {
	m := p.name("be")
	t := p.name("bet")
	nm := p.name("benm")
	v := int64(11 + p.r.Intn(50))
	p.emit("    val mut %s map[string]i64 = {}\n", m)
	p.emit("    %s[\"a\"] = 1\n", m)
	p.emit("    val mut %s := i64(0)\n", t)
	p.emit("    for %s < 3\n    {\n", t)
	p.emit("        if %s == 1\n        {\n", t)
	p.emit("            val mut %s map[string]i64 = {}\n", nm)
	p.emit("            %s[\"z\"] = %d\n", nm, v)
	p.emit("            %s = %s\n", m, nm)
	p.emit("        }\n")
	p.emit("        %s = %s + 1\n", t, t)
	p.emit("    }\n")
	p.emit("    fmt.Println(fmt.ToString(%s[\"z\"]))\n", m)
	p.expect(strconv.FormatInt(v, 10))
}

// caseArithWrap：运行期窄算术回绕。
func (p *prog) caseArithWrap() {
	n := p.pickNarrow()
	w := p.name("w")
	v := p.pickValue(n)
	d := int64(1 + p.r.Intn(3))
	p.emit("    val %s %s = %s(%d) + %s(%d)\n", w, n.name, n.name, v, n.name, d)
	p.emit("    fmt.Println(fmt.ToString(%s))\n", w)
	p.expect(n.repr(v + d))
}

// caseU64：u64 边界打印（历史缺陷：u64 复用有符号 intToStr，
// > 2^63 打印成负数）。
func (p *prog) caseU64() {
	// 边界：0、1、2^63-1、2^63、2^63+1、u64max、u64max-1
	vals := []uint64{0, 1, 1<<63 - 1, 1 << 63, 1<<63 + 1, ^uint64(0), ^uint64(0) - 1}
	shuffled := make([]uint64, len(vals))
	copy(shuffled, vals)
	p.r.Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
	for _, v := range shuffled {
		p.emit("    fmt.Println(fmt.ToString(u64(%d)))\n", v)
		p.expect(strconv.FormatUint(v, 10))
	}
	// 变量路径 + 算术（u64 加法的无符号语义）
	a := uint64(1)<<63 + uint64(p.r.Intn(1000))
	b := uint64(p.r.Intn(1000))
	uv := p.name("u")
	p.emit("    val %s u64 = u64(%d) + u64(%d)\n", uv, a, b)
	p.emit("    fmt.Println(fmt.ToString(%s))\n", uv)
	p.expect(strconv.FormatUint(a+b, 10))
}

// caseI128：128 位边界与算术（历史缺陷：i128 常量按 i64 回绕、
// 128 位值写入单字槽越界）。oracle 用 math/big 精确计算。
func (p *prog) caseI128() {
	two127 := new(big.Int).Lsh(big.NewInt(1), 127)
	vals := []*big.Int{
		big.NewInt(0),
		big.NewInt(1),
		big.NewInt(-1),
		new(big.Int).Sub(two127, big.NewInt(1)), // i128 max
		new(big.Int).Neg(two127),                // i128 min
		new(big.Int).Lsh(big.NewInt(1), 64),     // 2^64（超过 i64）
		new(big.Int).Neg(new(big.Int).Lsh(big.NewInt(1), 64)),
	}
	p.r.Shuffle(len(vals), func(i, j int) { vals[i], vals[j] = vals[j], vals[i] })
	for _, v := range vals {
		name := p.name("i128v")
		p.emit("    val %s i128 = i128(%s)\n", name, v.String())
		p.emit("    fmt.Println(fmt.ToString(%s))\n", name)
		p.expect(v.String())
	}
	// i128 加法：2^64 + 1 必须保留高位（旧缺陷会回绕成 1）
	base := new(big.Int).Lsh(big.NewInt(1), 64)
	add := big.NewInt(int64(p.r.Intn(1000)))
	sum := new(big.Int).Add(base, add)
	name := p.name("i128s")
	p.emit("    val %s i128 = i128(%s) + i128(%s)\n", name, base.String(), add.String())
	p.emit("    fmt.Println(fmt.ToString(%s))\n", name)
	p.expect(sum.String())
}

// caseU128：无符号 128 位（零扩展与最大值的十进制表示）。
func (p *prog) caseU128() {
	one28 := new(big.Int).Lsh(big.NewInt(1), 128)
	vals := []*big.Int{
		big.NewInt(0),
		big.NewInt(1),
		new(big.Int).Lsh(big.NewInt(1), 64),
		new(big.Int).Sub(one28, big.NewInt(1)), // u128 max
		new(big.Int).Sub(one28, big.NewInt(2)),
	}
	p.r.Shuffle(len(vals), func(i, j int) { vals[i], vals[j] = vals[j], vals[i] })
	for _, v := range vals {
		name := p.name("u128v")
		p.emit("    val %s u128 = u128(%s)\n", name, v.String())
		p.emit("    fmt.Println(fmt.ToString(%s))\n", name)
		p.expect(v.String())
	}
}

// caseMultiContainer：Map 里放数组（值槽 + 元素槽双重复合）。
//
// 这一形态直接抓到了真实缺陷 D432：`m[k].push(v)` 的回写分支重新用
// `m[k]`（值类型 []T）去推 Map 键类型 → 发出无后缀 `nsoar_map_set`
// （运行时不导出）→ 链接期 undefined symbol。生成器覆盖 string 键与
// i64 键两条单态化路径。
func (p *prog) caseMultiContainer() {
	n := p.pickNarrow()
	m := p.name("mm")
	p.emit("    val mut %s map[string][]%s = {}\n", m, n.name)
	lists := [][]int64{}
	for i := 0; i < 2; i++ {
		var vs []int64
		p.emit("    %s[\"k%d\"] = []%s{}\n", m, i, n.name)
		cnt := 1 + p.r.Intn(3)
		for j := 0; j < cnt; j++ {
			v := p.pickValue(n)
			vs = append(vs, v)
			p.emit("    %s[\"k%d\"].push(%s(%d))\n", m, i, n.name, v)
		}
		lists = append(lists, vs)
	}
	for i, vs := range lists {
		p.emit("    fmt.Println(fmt.ToString(%s[\"k%d\"].len()))\n", m, i)
		p.expect(strconv.Itoa(len(vs)))
		for j, v := range vs {
			p.emit("    assume(%s[\"k%d\"].len() > %d)\n", m, i, j)
			p.emit("    fmt.Println(fmt.ToString(%s[\"k%d\"][%d]))\n", m, i, j)
			p.expect(n.repr(v))
		}
	}
}

// caseMapIntKeyValuePush：整数键的 Map 值数组 push（另一条单态化后缀）。
func (p *prog) caseMapIntKeyValuePush() {
	n := p.pickNarrow()
	m := p.name("mk")
	alias := p.name("mkv")
	p.emit("    val mut %s map[i64][]%s = {}\n", m, n.name)
	var vs []int64
	p.emit("    %s[3] = []%s{}\n", m, n.name)
	cnt := 1 + p.r.Intn(3)
	for j := 0; j < cnt; j++ {
		v := p.pickValue(n)
		vs = append(vs, v)
		p.emit("    %s[3].push(%s(%d))\n", m, n.name, v)
	}
	p.emit("    val %s := %s[3]\n", alias, m)
	p.emit("    fmt.Println(fmt.ToString(%s.len()))\n", alias)
	p.expect(strconv.Itoa(len(vs)))
	for j, v := range vs {
		p.emit("    assume(%s.len() > %d)\n", alias, j)
		p.emit("    fmt.Println(fmt.ToString(%s[%d]))\n", alias, j)
		p.expect(n.repr(v))
	}
}

// caseEnumPayload：带载荷枚举的构造（`Enum.Variant(x)`）与 match 取载荷。
//
// 覆盖的是「枚举变体构造」这条代码路径。历史上这里出过：`::` 与 `.` 混用
// 生成非法 IR（D433）、泛型枚举构造在各值位置退化（D381）、循环内 push
// 枚举本体落错 region（enum/71）。oracle：构造什么就取回什么。
func (p *prog) caseEnumPayload() {
	n := p.structEnumNarrow
	typ := p.structEnumType
	v := p.pickValue(n)
	ev := p.name("ev")
	p.emit("    val %s := %s.Num(%s(%d))\n", ev, typ, n.name, v)
	p.emit("    match %s\n    {\n", ev)
	p.emit("        %s.Num(x) => { fmt.Println(fmt.ToString(x)) }\n", typ)
	p.emit("        %s.Nil => { fmt.Println(\"nil\") }\n", typ)
	p.emit("    }\n")
	p.expect(n.repr(v))

	// 空变体分支
	ev2 := p.name("ev")
	p.emit("    val %s := %s.Nil\n", ev2, typ)
	p.emit("    match %s\n    {\n", ev2)
	p.emit("        %s.Num(x) => { fmt.Println(fmt.ToString(x)) }\n", typ)
	p.emit("        %s.Nil => { fmt.Println(\"nil\") }\n", typ)
	p.emit("    }\n")
	p.expect("nil")

	// 循环内 push 新建枚举（区域归属，enum/71 的形态）
	arr := p.name("ea")
	idx := p.name("eai")
	cnt := 2 + p.r.Intn(3)
	p.emit("    val mut %s []%s = []\n", arr, typ)
	p.emit("    val mut %s := i64(0)\n", idx)
	p.emit("    for %s < %d\n    {\n", idx, cnt)
	p.emit("        %s.push(%s.Num(%s(i64(%s) + 5)))\n", arr, typ, n.name, idx)
	p.emit("        %s = %s + 1\n    }\n", idx, idx)
	p.emit("    fmt.Println(fmt.ToString(%s.len()))\n", arr)
	p.expect(strconv.Itoa(cnt))
	for i := 0; i < cnt; i++ {
		p.emit("    assume(%s.len() > %d)\n", arr, i)
		item := p.name("eitem")
		p.emit("    val %s := %s[%d]\n", item, arr, i)
		p.emit("    match %s\n    {\n", item)
		p.emit("        %s.Num(x) => { fmt.Println(fmt.ToString(x)) }\n", typ)
		p.emit("        %s.Nil => { fmt.Println(\"nil\") }\n", typ)
		p.emit("    }\n")
		p.expect(n.repr(int64(i) + 5))
	}
}

// planStructEnum 规划带载荷枚举的类型声明（顶层）。
func (p *prog) planStructEnum() {
	n := p.pickNarrow()
	typ := p.name("E")
	p.structEnumType = typ
	p.structEnumNarrow = n
	p.decl.WriteString(fmt.Sprintf("enum %s\n{\n    Num(v %s)\n    Nil\n}\n\n", typ, n.name))
}

// planInterface 规划 interface 用例的顶层声明：结构体 + impl fmt.Display +
// 泛型约束函数。interface 是编译期约束（单态化后静态解析），结果确定。
func (p *prog) planInterface() {
	n := p.pickNarrow()
	typ := p.name("I")
	p.ifaceType = typ
	p.ifaceNarrow = n
	// 结构体 + impl Display
	p.decl.WriteString(fmt.Sprintf("struct %s\n{\n    name string\n    cnt %s\n}\n\n", typ, n.name))
	p.decl.WriteString(fmt.Sprintf("impl %s : fmt.Display\n{\n    fn self toString() : string\n    {\n        r> self.name + \"#\" + fmt.ToString(self.cnt)\n    }\n}\n\n", typ))
	// 泛型约束函数：调用约束方法
	p.decl.WriteString(fmt.Sprintf("fn %sDescribe<T: fmt.Display>(v T) : string\n{\n    r> \"v=\" + v.toString()\n}\n\n", typ))
}

// planEmbed 规划 embed 用例：写一个数据文件 + 顶层 `embed(...)` + `val` 声明。
//
// embed 是编译期文件内容嵌入（静态常量），输出就是文件内容——差分用随机
// 内容（确定性 oracle = 内容本身）。数据文件由主循环写入用例目录。
func (p *prog) planEmbed() {
	// 生成确定的数据文件内容（可含换行、多字节）
	lines := 1 + p.r.Intn(3)
	var content string
	for i := 0; i < lines; i++ {
		content += p.pickStr()
		if i < lines-1 {
			content += "\n"
		}
	}
	if p.extraFiles == nil {
		p.extraFiles = make(map[string]string)
	}
	p.extraFiles["data.txt"] = content
	p.embedContent = content
	p.embedVar = p.name("EmbData")
	p.decl.WriteString(fmt.Sprintf("embed(\"data.txt\")\nval %s string = \"\"\n\n", p.embedVar))
}

// caseEmbed：embed 嵌入内容的读取（确定性 = 文件内容本身）。
func (p *prog) caseEmbed() {
	// 打印嵌入内容 + 长度（换行在 Println 里原样输出，逐行比对）
	p.emit("    fmt.Println(%s)\n", p.embedVar)
	for _, line := range strings.Split(p.embedContent, "\n") {
		p.expect(line)
	}
	p.emit("    fmt.Println(fmt.ToString(%s.len()))\n", p.embedVar)
	p.expect(strconv.Itoa(len(p.embedContent)))
}

// caseInterface：interface 约束 + impl 的确定性行为。
//
// 覆盖：`impl Type : fmt.Display` 的 toString、泛型约束 `<T: fmt.Display>`
// 体内调用约束方法、内置类型自动实现 Display。结果完全确定。
func (p *prog) caseInterface() {
	typ := p.ifaceType
	n := p.ifaceNarrow
	name := p.pickStr()
	cnt := p.pickValue(n)
	obj := p.name("iv")
	p.emit("    val %s := %s { name: %q, cnt: %s(%d) }\n", obj, typ, name, n.name, cnt)
	// 直接调用 toString
	want := name + "#" + n.repr(cnt)
	p.emit("    fmt.Println(%s.toString())\n", obj)
	p.expect(want)
	// 泛型约束函数体内调用
	p.emit("    fmt.Println(%sDescribe(%s))\n", typ, obj)
	p.expect("v=" + want)
	// 内置类型自动实现 Display
	iv := p.pickValue(n)
	p.emit("    fmt.Println(%sDescribe(%s(%d)))\n", typ, n.name, iv)
	p.expect("v=" + n.repr(iv))
}

// caseClosure：闭包捕获外部变量 + 复制 + 容器存放（确定性）。
//
// 覆盖：闭包捕获（值捕获，捕获时快照）、闭包赋值/复制（ARC 副本独立）、
// 闭包存入数组后调用、闭包作函数值传给高阶函数。结果完全确定。
func (p *prog) caseClosure() {
	// 1) 捕获外部变量：makeAdder(n) 返回 x+n
	n := int64(p.r.Intn(100))
	x := int64(p.r.Intn(100))
	p.emit("    val %s := fzAdder(i64(%d))\n", p.name("ca"), n)
	ca := p.lastName
	p.emit("    fmt.Println(fmt.ToString(%s(i64(%d))))\n", ca, x)
	p.expect(strconv.FormatInt(x+n, 10))

	// 2) 闭包复制：b := a，两者独立可调用
	p.emit("    val %s := %s\n", p.name("cb"), ca)
	cb := p.lastName
	x2 := int64(p.r.Intn(100))
	p.emit("    fmt.Println(fmt.ToString(%s(i64(%d))) + \" \" + fmt.ToString(%s(i64(%d))))\n", ca, x2, cb, x2)
	p.expect(strconv.FormatInt(x2+n, 10) + " " + strconv.FormatInt(x2+n, 10))

	// 3) 闭包存入数组，遍历调用求和
	k := 2 + p.r.Intn(3)
	p.emit("    val mut %s []fn(i64) : i64 = []\n", p.name("carr"))
	carr := p.lastName
	var sum int64
	for i := 0; i < k; i++ {
		ni := int64(p.r.Intn(50))
		sum += ni // 每个闭包是 x+ni，在 x=0 处调用得 ni
		p.emit("    %s.push(fzAdder(i64(%d)))\n", carr, ni)
	}
	p.emit("    val mut %s := i64(0)\n", p.name("csum"))
	csum := p.lastName
	p.emit("    for %s in %s\n    {\n", p.name("cf"), carr)
	cf := p.lastName
	p.emit("        %s = %s + %s(i64(0))\n", csum, csum, cf)
	p.emit("    }\n")
	p.emit("    fmt.Println(fmt.ToString(%s))\n", csum)
	p.expect(strconv.FormatInt(sum, 10))

	// 4) 闭包作函数值传给高阶函数
	p.emit("    fmt.Println(fmt.ToString(fzApplyTwice(fzAdder(i64(%d)), i64(%d))))\n", n, x)
	p.expect(strconv.FormatInt((x+n)+n, 10))
}

// caseGenericHigherOrder：泛型函数 + 闭包 + 容器的组合（确定性）。
//
// 覆盖：泛型函数接收闭包参数、泛型函数体内遍历容器调用闭包、泛型实例化
// （mapArr<i64> / reduce<i64>）、泛型 + 高阶 + 容器的组合。结果完全确定。
func (p *prog) caseGenericHigherOrder() {
	k := 2 + p.r.Intn(4)
	// 生成输入数组
	vals := make([]int64, k)
	p.emit("    val mut %s []i64 = []\n", p.name("gho"))
	arr := p.lastName
	var origSum int64
	for i := 0; i < k; i++ {
		vals[i] = int64(p.r.Intn(50) - 25)
		origSum += vals[i]
		p.emit("    %s.push(i64(%d))\n", arr, vals[i])
	}
	// 1) mapArr：每个元素 *2 + 1，求和
	p.emit("    val %s := fzMapArr<i64>(%s, fn(x i64) : i64 { r> x * 2 + 1 })\n", p.name("ghm"), arr)
	ghm := p.lastName
	p.emit("    val mut %s := i64(0)\n", p.name("ghs"))
	ghs := p.lastName
	p.emit("    for %s in %s\n    {\n", p.name("ghv"), ghm)
	ghv := p.lastName
	p.emit("        %s = %s + %s\n", ghs, ghs, ghv)
	p.emit("    }\n")
	p.emit("    fmt.Println(fmt.ToString(%s))\n", ghs)
	var mapped int64
	for _, v := range vals {
		mapped += v*2 + 1
	}
	p.expect(strconv.FormatInt(mapped, 10))

	// 2) reduce：求和（闭包 a+b）
	p.emit("    val %s := fzReduce<i64>(%s, i64(0), fn(a i64, b i64) : i64 { r> a + b })\n", p.name("ghr"), arr)
	ghr := p.lastName
	p.emit("    fmt.Println(fmt.ToString(%s))\n", ghr)
	p.expect(strconv.FormatInt(origSum, 10))

	// 3) 嵌套泛型：先 mapArr +1 绑定到中间变量，再 mapArr *10
	p.emit("    val %s := fzMapArr<i64>(%s, fn(x i64) : i64 { r> x + 1 })\n", p.name("ghmid"), arr)
	ghmid := p.lastName
	p.emit("    val %s := fzMapArr<i64>(%s, fn(x i64) : i64 { r> x * 10 })\n", p.name("ghn"), ghmid)
	ghn := p.lastName
	p.emit("    val mut %s := i64(0)\n", p.name("ghns"))
	ghns := p.lastName
	p.emit("    for %s in %s\n    {\n", p.name("ghnv"), ghn)
	ghnv := p.lastName
	p.emit("        %s = %s + %s\n", ghns, ghns, ghnv)
	p.emit("    }\n")
	p.emit("    fmt.Println(fmt.ToString(%s))\n", ghns)
	var nested int64
	for _, v := range vals {
		nested += (v + 1) * 10
	}
	p.expect(strconv.FormatInt(nested, 10))
}

// caseStructFieldMapPush：结构体字段里的 Map 值数组 push。
// 类型声明由 planStructFieldMap 在顶层生成。
func (p *prog) caseStructFieldMapPush() {
	n := p.structFieldMapNarrow
	typ := p.structFieldMapType
	obj := p.name("mbv")
	p.emit("    val mut %s := %s { items: {} }\n", obj, typ)
	m := obj + ".items"
	var vs []int64
	p.emit("    %s[\"z\"] = []%s{}\n", m, n.name)
	cnt := 1 + p.r.Intn(3)
	for j := 0; j < cnt; j++ {
		v := p.pickValue(n)
		vs = append(vs, v)
		p.emit("    %s[\"z\"].push(%s(%d))\n", m, n.name, v)
	}
	alias := p.name("mbz")
	p.emit("    val %s := %s[\"z\"]\n", alias, m)
	p.emit("    fmt.Println(fmt.ToString(%s.len()))\n", alias)
	p.expect(strconv.Itoa(len(vs)))
	for j, v := range vs {
		p.emit("    assume(%s.len() > %d)\n", alias, j)
		p.emit("    fmt.Println(fmt.ToString(%s[%d]))\n", alias, j)
		p.expect(n.repr(v))
	}
}

// planStructFieldMap 规划「结构体字段里放 Map」的类型声明。
func (p *prog) planStructFieldMap() {
	n := p.pickNarrow()
	typ := p.name("MB")
	p.structFieldMapType = typ
	p.structFieldMapNarrow = n
	p.decl.WriteString(fmt.Sprintf("struct %s\n{\n    items map[string][]%s\n}\n\n", typ, n.name))
}

// ---------- 字符串操作 ----------

// pickStr 取一个确定的字符串（含空串、边界形态）。
func (p *prog) pickStr() string {
	cands := []string{
		"", "a", "ab", "abc", "hello", "aaa", "xyxy", " a b ", "AAA", "ababab",
	}
	return cands[p.r.Intn(len(cands))]
}

// caseString 覆盖 strlib 的确定性操作。oracle 用 Go 的 strings 包独立实现
// （不复用编译器代码）：Len/SubStr/Index/Contains/Replace/Repeat/Split/Trim/
// Compare/Equal。每个操作生成后立即打印，oracle 按同一语义算期望。
//
// 这是「字符串 ARC + 生命周期」的差分：拼接/替换/切片/重复都会新建字符串，
// 任何引用计数/所有权错误都会表现为内容错乱或崩溃。
func (p *prog) caseString() {
	// Len
	s := p.pickStr()
	p.emit("    fmt.Println(fmt.ToString(strlib.Len(%q)))\n", s)
	p.expect(strconv.Itoa(len(s)))

	// SubStr：取合法范围 [start, start+l)，l 从 0 到剩余
	if len(s) > 0 {
		start := p.r.Intn(len(s))
		maxL := len(s) - start
		l := p.r.Intn(maxL + 1)
		p.emit("    fmt.Println(\"[\" + strlib.SubStr(%q, %d, %d) + \"]\")\n", s, start, l)
		p.expect("[" + s[start:start+l] + "]")
	}

	// Index（找到 / 找不到）
	sub := p.pickStr()
	p.emit("    fmt.Println(fmt.ToString(strlib.Index(%q, %q)))\n", s, sub)
	p.expect(strconv.Itoa(strings.Index(s, sub)))

	// Contains
	p.emit("    fmt.Println(fmt.ToString(strlib.Contains(%q, %q)))\n", s, sub)
	p.expect(strconv.FormatBool(strings.Contains(s, sub)))

	// Replace（全替换）
	old := p.pickStr()
	if old != "" {
		neu := p.pickStr()
		p.emit("    fmt.Println(\"[\" + strlib.Replace(%q, %q, %q) + \"]\")\n", s, old, neu)
		p.expect("[" + strings.ReplaceAll(s, old, neu) + "]")
	}

	// Repeat（含 0 次）
	n := p.r.Intn(4)
	p.emit("    fmt.Println(\"[\" + strlib.Repeat(%q, %d) + \"]\")\n", s, n)
	p.expect("[" + strings.Repeat(s, n) + "]")

	// Trim（空白）
	p.emit("    fmt.Println(\"[\" + strlib.Trim(%q) + \"]\")\n", s)
	p.expect("[" + strings.TrimSpace(s) + "]")

	// Compare（符号）
	other := p.pickStr()
	p.emit("    fmt.Println(fmt.ToString(strlib.Compare(%q, %q)))\n", s, other)
	p.expect(strconv.Itoa(sign(strings.Compare(s, other))))

	// Equal
	p.emit("    fmt.Println(fmt.ToString(strlib.Equal(%q, %q)))\n", s, other)
	p.expect(strconv.FormatBool(s == other))

	// Split（非空分隔符）
	sep := p.pickStr()
	if sep != "" {
		parts := strings.Split(s, sep)
		alias := p.name("sp")
		p.emit("    val %s := strlib.Split(%q, %q)\n", alias, s, sep)
		p.emit("    fmt.Println(fmt.ToString(%s.len()))\n", alias)
		p.expect(strconv.Itoa(len(parts)))
		for i, part := range parts {
			if i >= 4 {
				break
			}
			p.emit("    assume(%s.len() > %d)\n", alias, i)
			p.emit("    fmt.Println(\"[\" + %s[%d] + \"]\")\n", alias, i)
			p.expect("[" + part + "]")
		}
	}

	// 拼接链 + 相等（ARC retain/release 路径）
	a, b := p.pickStr(), p.pickStr()
	concat := p.name("cat")
	p.emit("    val %s := %q + %q\n", concat, a, b)
	p.emit("    fmt.Println(\"[\" + %s + \"]\")\n", concat)
	p.expect("[" + a + b + "]")
	// concat 的内容就是 a+b，与字面量 a+b 相等 → true
	p.emit("    fmt.Println(fmt.ToString(strlib.Equal(%s, %q)))\n", concat, a+b)
	p.expect("true")
}

// sign 把三向比较结果归一为 -1/0/1。
func sign(n int) int {
	switch {
	case n < 0:
		return -1
	case n > 0:
		return 1
	}
	return 0
}

// ---------- 浮点 ----------

// f64Repr 模拟 Nsoar 的 f64 → string（运行时 snprintf("%.6g")）：
// Go 的 fmt %.6g 与 C 一致，但 inf/nan 的拼写不同——Nsoar 用
// `inf` / `-inf` / `nan`（小写），Go 用 `+Inf` / `-Inf` / `NaN`。
// -0.0 两者都打印 `0`（%g 不保留负零符号）。
func f64Repr(v float64) string {
	s := strconv.FormatFloat(v, 'g', 6, 64)
	switch s {
	case "+Inf":
		return "inf"
	case "-Inf":
		return "-inf"
	case "NaN":
		return "nan"
	}
	return s
}

// pickF64 取边界敏感的浮点值：0、-0、1、小数、大数、小数位、inf、nan。
func (p *prog) pickF64() (lit string, val float64) {
	type cand struct {
		lit string
		val float64
	}
	cs := []cand{
		{"0.0", 0.0},
		{"1.0", 1.0},
		{"1.5", 1.5},
		{"0.1", 0.1},
		{"0.2", 0.2},
		{"3.25", 3.25},
		{"100.0", 100.0},
		{"1e10", 1e10},
		{"1e-5", 1e-5},
		{"123.456", 123.456},
		{"0.000123456", 0.000123456},
		{"9999999.0", 9999999.0},
	}
	c := cs[p.r.Intn(len(cs))]
	return c.lit, c.val
}

// emitFloat 发射「打印浮点表达式」并记录期望。
// D437 已修（floatToString 委托 C 的 snprintf("%.6g")），临界值舍入与
// Go 的 %g 一致，因此不再跳过任何值。
func (p *prog) emitFloat(expr string, val float64) {
	p.emit("    fmt.Println(fmt.ToString(%s))\n", expr)
	p.expect(f64Repr(val))
}

// caseFloat 覆盖 f64 的格式化与算术（经典 bug 高发区：%g 精度、
// inf/nan 拼写、-0.0、大数指数形式、除零）。
func (p *prog) caseFloat() {
	// 字面量格式化（直接 %g）
	for i := 0; i < 3; i++ {
		lit, val := p.pickF64()
		p.emitFloat(lit, val)
	}

	// 加减乘：结果按 %g
	la, va := p.pickF64()
	lb, vb := p.pickF64()
	op := p.r.Intn(3)
	switch op {
	case 0:
		p.emitFloat(la+" + "+lb, va+vb)
	case 1:
		p.emitFloat(la+" - "+lb, va-vb)
	case 2:
		p.emitFloat(la+" * "+lb, va*vb)
	}

	// 除法：含除零 → inf/-inf/nan
	den := []string{"1.0", "2.0", "3.0", "0.0"}
	dv := map[string]float64{"1.0": 1.0, "2.0": 2.0, "3.0": 3.0, "0.0": 0.0}
	dl := den[p.r.Intn(len(den))]
	p.emitFloat(la+" / "+dl, va/dv[dl])

	// 0/0 → nan（若 la 是 0）
	p.emit("    fmt.Println(fmt.ToString(0.0 / 0.0))\n")
	p.expect("nan")

	// 大数溢出 → inf
	p.emit("    fmt.Println(fmt.ToString(1e300 * 1e300))\n")
	p.expect("inf")

	// 整数除法转浮点
	ia := int64(p.r.Intn(1000))
	ib := int64(1 + p.r.Intn(1000))
	p.emitFloat(fmt.Sprintf("f64(i64(%d)) / f64(i64(%d))", ia, ib), float64(ia)/float64(ib))

	// 浮点比较（确定性）
	l2, v2 := p.pickF64()
	p.emit("    fmt.Println(fmt.ToString(%s < %s))\n", la, l2)
	p.expect(strconv.FormatBool(va < v2))
	p.emit("    fmt.Println(fmt.ToString(%s == %s))\n", la, l2)
	p.expect(strconv.FormatBool(va == v2))
}

// ---------- 并发 ----------

// caseSpawnJoin：spawn 多个独立任务，wait 汇总。结果与调度无关（确定性）。
//
// 覆盖 spawn 的任务创建、结果槽传递、scope 收尾、wait 取值。任何结果槽
// 错位/所有权转移错误都会表现为汇总值错乱。
func (p *prog) caseSpawnJoin() {
	// 生成 N 个 spawn，每个 work(x) 返回确定值，汇总。
	nTasks := 2 + p.r.Intn(3)
	args := make([]int64, nTasks)
	for i := range args {
		args[i] = int64(p.r.Intn(20) - 10)
	}
	p.emit("    val mut %s := i64(0)\n", p.name("acc"))
	acc := p.lastName
	p.emit("    scope\n    {\n")
	handles := make([]string, nTasks)
	for i, a := range args {
		handles[i] = p.name("tk")
		p.emit("        val %s := spawn fzWork(i64(%d))\n", handles[i], a)
	}
	for _, h := range handles {
		p.emit("        %s = %s + %s.wait()!\n", acc, acc, h)
	}
	p.emit("    }\n")
	p.emit("    fmt.Println(fmt.ToString(%s))\n", acc)
	var sum int64
	for _, a := range args {
		sum += a*2 + 1
	}
	p.expect(strconv.FormatInt(sum, 10))
}

// caseChanSum：单生产者单消费者，通道求和。结果确定（消息一条不丢）。
//
// 覆盖通道创建、spawn 传参（clone）、send/recv 挂起、消息完整性。
// 丢消息或重复会直接让和错误（不丢唤醒是并发核心不变量）。
func (p *prog) caseChanSum() {
	n := 3 + p.r.Intn(6)
	cap := 1 + p.r.Intn(4)
	ch := p.name("ch")
	p.emit("    val %s Chan<i64> = chan.new(%d)\n", ch, cap)
	p.emit("    val mut %s := i64(0)\n", p.name("csum"))
	csum := p.lastName
	p.emit("    scope\n    {\n")
	tk := p.name("pt")
	p.emit("        val %s := spawn fzProducer(%s.clone(), i64(%d))\n", tk, ch, n)
	p.emit("        val mut %s := i64(0)\n", p.name("k"))
	k := p.lastName
	p.emit("        for %s < %d\n        {\n", k, n)
	p.emit("            val %s := %s.recv()!\n", p.name("msg"), ch)
	msg := p.lastName
	p.emit("            if %s.ok\n            {\n", msg)
	p.emit("                %s = %s + %s.value\n", csum, csum, msg)
	p.emit("            }\n")
	p.emit("            %s = %s + 1\n", k, k)
	p.emit("        }\n")
	p.emit("        %s.wait()!\n", tk)
	p.emit("    }\n")
	p.emit("    fmt.Println(fmt.ToString(%s))\n", csum)
	// 生产者发送 0..n-1，和 = n(n-1)/2
	p.expect(strconv.Itoa(n * (n - 1) / 2))
}

// caseMultiProducer：多个生产者并发发送到同一通道，主任务在 scope 内收齐。
//
// 严格保证不死锁：生产消息总数（nProd × perProd）== 接收次数，且接收在
// scope 内、spawn 之后（scope 结束会等所有子任务，若子任务阻塞在 send 上
// 而没人接收 → 死锁）。结果与发送顺序无关（求和确定）。
func (p *prog) caseMultiProducer() {
	nProd := 2 + p.r.Intn(3) // 2–4 个生产者
	perProd := 2 + p.r.Intn(3)
	cap := 1 + p.r.Intn(4)
	ch := p.name("mp")
	p.emit("    val %s Chan<i64> = chan.new(%d)\n", ch, cap)
	p.emit("    val mut %s := i64(0)\n", p.name("mpsum"))
	msum := p.lastName
	p.emit("    scope\n    {\n")
	bases := make([]int64, nProd)
	for i := 0; i < nProd; i++ {
		bases[i] = int64((i + 1) * 100)
		p.emit("        spawn fzProdBase(%s.clone(), i64(%d), i64(%d))\n", ch, bases[i], perProd)
	}
	total := nProd * perProd
	p.emit("        val mut %s := i64(0)\n", p.name("mk"))
	mk := p.lastName
	p.emit("        for %s < %d\n        {\n", mk, total)
	p.emit("            val %s := %s.recv()!\n", p.name("mm"), ch)
	mm := p.lastName
	p.emit("            if %s.ok\n            {\n", mm)
	p.emit("                %s = %s + %s.value\n", msum, msum, mm)
	p.emit("            }\n")
	p.emit("            %s = %s + 1\n", mk, mk)
	p.emit("        }\n")
	p.emit("    }\n")
	p.emit("    fmt.Println(fmt.ToString(%s))\n", msum)
	// 每个生产者发 base..base+perProd-1，总和 = Σ_prod (perProd*base + perProd(perProd-1)/2)
	var sum int64
	for _, b := range bases {
		sum += int64(perProd)*b + int64(perProd*(perProd-1)/2)
	}
	p.expect(strconv.FormatInt(sum, 10))
}

// caseAutoCloseInvariant：时序竞争不变量——多生产者 + 通道自动关闭。
//
// 与 caseMultiProducer（固定收 N 次）不同：这里靠 `ok == false`（发送端全部
// 释放 → 通道自动关闭）驱动循环结束。断言两个**与调度顺序无关**的不变量：
//
//	① 收到的消息总数 == 发送总数（丢唤醒 → 挂死或少数；重复投递 → 多数）；
//	② 校验和 == 所有消息值之和（错值/丢消息/重复都会破坏）。
//
// 容量取小（1–2）+ 多生产者，使每条消息都经历完整的挂起/唤醒，最大化竞争
// 窗口。这是「时序竞争」在差分框架里可判定的形态：竞争缺陷表现为不变量
// 违反（挂死/计数错/校验和错），而非依赖具体调度顺序。
func (p *prog) caseAutoCloseInvariant() {
	nProd := 2 + p.r.Intn(3) // 2–4 个生产者
	perProd := 2 + p.r.Intn(4)
	cap := 1 + p.r.Intn(2) // 容量 1–2：最大化挂起/唤醒
	ch := p.name("ac")
	p.emit("    val mut %s := i64(0)\n", p.name("accnt"))
	cnt := p.lastName
	p.emit("    val mut %s := i64(0)\n", p.name("acsum"))
	sum := p.lastName
	p.emit("    scope\n    {\n")
	p.emit("        val %s Chan<i64> = chan.new(%d)\n", ch, cap)
	bases := make([]int64, nProd)
	for i := 0; i < nProd; i++ {
		bases[i] = int64((i + 1) * 100)
		p.emit("        spawn fzProdBase(%s.clone(), i64(%d), i64(%d))\n", ch, bases[i], perProd)
	}
	p.emit("        val mut %s := true\n", p.name("run"))
	run := p.lastName
	p.emit("        for %s\n        {\n", run)
	p.emit("            val %s := %s.recv()!\n", p.name("arm"), ch)
	arm := p.lastName
	p.emit("            if %s.ok\n            {\n", arm)
	p.emit("                %s = %s + 1\n", cnt, cnt)
	p.emit("                %s = %s + %s.value\n", sum, sum, arm)
	p.emit("            }\n")
	p.emit("            else\n            {\n")
	p.emit("                %s = false\n", run)
	p.emit("            }\n")
	p.emit("        }\n")
	p.emit("    }\n")
	p.emit("    fmt.Println(fmt.ToString(%s) + \" \" + fmt.ToString(%s))\n", cnt, sum)
	// 不变量：消息总数 = nProd*perProd；校验和 = Σ(perProd*base + perProd(perProd-1)/2)
	var total int64
	for _, b := range bases {
		total += int64(perProd)*b + int64(perProd*(perProd-1)/2)
	}
	p.expect(strconv.Itoa(nProd*perProd) + " " + strconv.FormatInt(total, 10))
}

// caseDefer：defer 的执行顺序与时机（确定性，靠打印顺序做 oracle）。
//
// 覆盖：LIFO（同块后注册先执行）、内层块先于外层、提前返回 `r>` 也执行、
// 循环体每轮各执行一次。defer 的实参在**注册处**求值。
//
// 输出通过 `fzNote(i64)` 打印，顺序完全确定。这些用例放在 main 末尾，
// 其输出是连续几行，与前面用例的逐行比对不冲突。
func (p *prog) caseDefer() {
	// 1) LIFO + 内层先于外层（一个独立函数里）
	n := int64(p.r.Intn(1000))
	p.emit("    fzDeferLifo(i64(%d))\n", n)
	// 函数体：先打印 n（函数体最后一句），函数退出时 defer LIFO：3,2,1
	p.expect(strconv.FormatInt(n, 10))
	p.expect("3")
	p.expect("2")
	p.expect("1")

	// 2) 循环体每轮各 defer 一次（LIFO 在每轮块内）
	iters := 2 + p.r.Intn(3)
	p.emit("    fzDeferLoop(i64(%d))\n", iters)
	// 每轮：defer 打印本轮序号，循环体内先打印 "body"
	for i := 0; i < iters; i++ {
		p.expect("body")
		p.expect(strconv.Itoa(i))
	}

	// 3) 提前返回 r> 也执行 defer（fzNote 打印数字）
	p.emit("    fmt.Println(fmt.ToString(fzDeferReturn()))\n")
	p.expect("2")  // defer fzNote(2) 先（LIFO）
	p.expect("1")  // defer fzNote(1) 后
	p.expect("99") // 返回值
}

// caseSelect：select 多路复用的**确定性形态**。
//
// 两个子用例：
//  1. 单通道已就绪 → select 必选该分支（值确定）；
//  2. 空通道 + default → 必走 default（不挂起）。
//
// 刻意**不**生成「多个通道同时就绪」的 select——那样选哪个分支取决于调度
// 顺序，结果不确定，差分 oracle 无法判定。
func (p *prog) caseSelect() {
	// 1) 就绪通道
	v := int64(p.r.Intn(1000))
	ch := p.name("sc")
	p.emit("    val %s Chan<i64> = chan.new(2)\n", ch)
	p.emit("    %s.send(i64(%d))!\n", ch, v)
	p.emit("    select {\n")
	p.emit("    case %s := %s.recv(): {\n", p.name("sm"), ch)
	sm := p.lastName
	p.emit("        if %s.ok\n        {\n", sm)
	p.emit("            fmt.Println(fmt.ToString(%s.value))\n", sm)
	p.emit("        }\n")
	p.emit("    }\n")
	p.emit("    }\n")
	p.expect(strconv.FormatInt(v, 10))

	// 2) 空通道 + default
	ch2 := p.name("se")
	p.emit("    val %s Chan<i64> = chan.new(1)\n", ch2)
	p.emit("    select {\n")
	p.emit("    case %s := %s.recv(): {\n", p.name("sm2"), ch2)
	sm2 := p.lastName
	p.emit("        fmt.Println(\"got \" + fmt.ToString(%s.value))\n", sm2)
	p.emit("    }\n")
	p.emit("    default: {\n")
	p.emit("        fmt.Println(\"empty\")\n")
	p.emit("    }\n")
	p.emit("    }\n")
	p.expect("empty")
}

// caseStringAcrossTasks：字符串跨任务边界（所有权/ARC 在任务间转移）。
//
// 两个子用例：
//  1. 任务返回字符串 → wait 取回 → 用其长度；
//  2. 字符串经通道传递 → recv 取回 → 用其长度。
//
// 覆盖任务结果槽的字符串所有权、通道消息的字符串 ARC。任何引用计数错误会
// 表现为内容错乱/长度错误，或 ASan 下的 use-after-free。
func (p *prog) caseStringAcrossTasks() {
	// 1) 任务返回字符串
	n := int64(p.r.Intn(1000))
	want := "v" + strconv.FormatInt(n, 10)
	p.emit("    val mut %s := i64(0)\n", p.name("tasum"))
	tasum := p.lastName
	p.emit("    scope\n    {\n")
	tk := p.name("tatk")
	p.emit("        val %s := spawn fzMakeStr(i64(%d))\n", tk, n)
	p.emit("        val %s := %s.wait()!\n", p.name("tas"), tk)
	tas := p.lastName
	p.emit("        %s = %s.len()\n", tasum, tas)
	p.emit("    }\n")
	p.emit("    fmt.Println(fmt.ToString(%s))\n", tasum)
	p.expect(strconv.Itoa(len(want)))

	// 2) 字符串经通道传递
	str := p.pickStr()
	p.emit("    val %s Chan<string> = chan.new(2)\n", p.name("tsch"))
	tsch := p.lastName
	p.emit("    val mut %s := i64(0)\n", p.name("tssum"))
	tssum := p.lastName
	p.emit("    scope\n    {\n")
	p.emit("        spawn fzSendStr(%s.clone(), %q)\n", tsch, str)
	p.emit("        val %s := %s.recv()!\n", p.name("tsm"), tsch)
	tsm := p.lastName
	p.emit("        if %s.ok\n        {\n", tsm)
	p.emit("            %s = %s.value.len()\n", tssum, tsm)
	p.emit("        }\n")
	p.emit("    }\n")
	p.emit("    fmt.Println(fmt.ToString(%s))\n", tssum)
	p.expect(strconv.Itoa(len(str)))
}

// caseContainerAcrossTasks：容器（数组 / Map）跨任务边界。
//
// 任务在子堆构造容器并返回，调用方 wait 取回后读内容。覆盖容器本体的跨任务
// 所有权转移、元素/值的引用计数。错误会表现为求和错或 ASan UAF/泄漏。
func (p *prog) caseContainerAcrossTasks() {
	// 1) 数组跨任务
	n := 2 + p.r.Intn(4)
	p.emit("    val mut %s := i64(0)\n", p.name("ctasum"))
	ctasum := p.lastName
	p.emit("    scope\n    {\n")
	tk := p.name("ctatk")
	p.emit("        val %s := spawn fzBuildArr(i64(%d))\n", tk, n)
	p.emit("        val %s := %s.wait()!\n", p.name("ctaarr"), tk)
	ctaarr := p.lastName
	p.emit("        %s = fzSumArr(%s)\n", ctasum, ctaarr)
	p.emit("    }\n")
	p.emit("    fmt.Println(fmt.ToString(%s))\n", ctasum)
	var asum int64
	for i := 0; i < n; i++ {
		asum += int64(i) * 10
	}
	p.expect(strconv.FormatInt(asum, 10))

	// 2) Map 跨任务
	mn := 2 + p.r.Intn(3)
	p.emit("    val mut %s := i64(0)\n", p.name("ctmsum"))
	ctmsum := p.lastName
	p.emit("    scope\n    {\n")
	tk2 := p.name("ctmtk")
	p.emit("        val %s := spawn fzBuildMap(i64(%d))\n", tk2, mn)
	p.emit("        val %s := %s.wait()!\n", p.name("ctmmap"), tk2)
	ctmmap := p.lastName
	p.emit("        %s = fzSumMap(%s, i64(%d))\n", ctmsum, ctmmap, mn)
	p.emit("    }\n")
	p.emit("    fmt.Println(fmt.ToString(%s))\n", ctmsum)
	var msum int64
	for i := 0; i < mn; i++ {
		msum += int64(i) * 5
	}
	p.expect(strconv.FormatInt(msum, 10))
}

// build 生成一个完整程序（源码 + 期望输出）。
func build(r *rand.Rand) (src, exp string, extraFiles map[string]string) {
	p := &prog{r: r, extraFiles: make(map[string]string)}
	// 顶层类型声明（结构体等）必须在读取 decl 之前全部规划完。
	p.planStructNarrow()
	p.planStructFieldMap()
	p.planStructEnum()
	p.planInterface()
	p.planEmbed()

	var prog strings.Builder
	prog.WriteString("package main\n\nimpt \"fmt\"\nimpt \"strlib\"\n\n")
	prog.WriteString(p.decl.String())
	prog.WriteString("fn fzWork(x i64) : i64\n{\n    r> x * 2 + 1\n}\n\n")
	prog.WriteString("fn fzProducer(ch Chan<i64>, n i64)\n{\n    val mut i := i64(0)\n    for i < n\n    {\n        ch.send(i)!\n        i = i + 1\n    }\n}\n\n")
	prog.WriteString("fn fzProdBase(ch Chan<i64>, base i64, n i64)\n{\n    val mut i := i64(0)\n    for i < n\n    {\n        ch.send(base + i)!\n        i = i + 1\n    }\n}\n\n")
	prog.WriteString("fn fzMakeStr(x i64) : string\n{\n    r> \"v\" + fmt.ToString(x)\n}\n\n")
	prog.WriteString("fn fzSendStr(ch Chan<string>, s string)\n{\n    ch.send(s)!\n}\n\n")
	prog.WriteString("fn fzBuildArr(n i64) : []i64\n{\n    val mut a := []i64{}\n    val mut i := i64(0)\n    for i < n\n    {\n        a.push(i * 10)\n        i = i + 1\n    }\n    r> a\n}\n\n")
	prog.WriteString("fn fzSumArr(xs []i64) : i64\n{\n    val mut s := i64(0)\n    val mut i := i64(0)\n    for i < xs.len()\n    {\n        assume(i >= 0)\n        assume(i < xs.len())\n        s = s + xs[i]\n        i = i + 1\n    }\n    r> s\n}\n\n")
	prog.WriteString("fn fzBuildMap(n i64) : map[string]i64\n{\n    val mut m map[string]i64 = {}\n    val mut i := i64(0)\n    for i < n\n    {\n        m[\"k\" + fmt.ToString(i)] = i * 5\n        i = i + 1\n    }\n    r> m\n}\n\n")
	prog.WriteString("fn fzSumMap(m map[string]i64, n i64) : i64\n{\n    val mut s := i64(0)\n    val mut i := i64(0)\n    for i < n\n    {\n        s = s + m[\"k\" + fmt.ToString(i)]\n        i = i + 1\n    }\n    r> s\n}\n\n")
	prog.WriteString("fn fzNote(v i64)\n{\n    fmt.Println(fmt.ToString(v))\n}\n\n")
	prog.WriteString("fn fzDeferLifo(n i64)\n{\n    defer fzNote(1)\n    defer fzNote(2)\n    defer fzNote(3)\n    fmt.Println(fmt.ToString(n))\n}\n\n")
	prog.WriteString("fn fzDeferLoop(iters i64)\n{\n    val mut i := i64(0)\n    for i < iters\n    {\n        defer fzNote(i)\n        fmt.Println(\"body\")\n        i = i + 1\n    }\n}\n\n")
	prog.WriteString("fn fzDeferReturn() : i64\n{\n    defer fzNote(1)\n    defer fzNote(2)\n    r> 99\n}\n\n")
	prog.WriteString("fn fzAdder(n i64) : fn(i64) : i64\n{\n    r> fn(x i64) : i64 { r> x + n }\n}\n\n")
	prog.WriteString("fn fzApplyTwice(f fn(i64) : i64, x i64) : i64\n{\n    r> f(f(x))\n}\n\n")
	prog.WriteString("fn fzMapArr<T>(xs []T, f fn(T) : T) : []T\n{\n    val mut out := []T{}\n    for x in xs\n    {\n        out.push(f(x))\n    }\n    r> out\n}\n\n")
	prog.WriteString("fn fzReduce<T>(xs []T, init T, f fn(T, T) : T) : T\n{\n    val mut acc := init\n    for x in xs\n    {\n        acc = f(acc, x)\n    }\n    r> acc\n}\n\n")
	prog.WriteString("fn main()\n{\n")
	p.caseMapNarrow()
	p.caseMapLiteral()
	p.caseArrayNarrow()
	p.caseStructNarrow()
	p.caseForShadow()
	p.caseLoopPushFresh()
	p.caseBlockEscape()
	p.caseArithWrap()
	p.caseU64()
	p.caseI128()
	p.caseU128()
	p.caseMultiContainer()
	p.caseMapIntKeyValuePush()
	p.caseStructFieldMapPush()
	p.caseEnumPayload()
	p.caseInterface()
	p.caseEmbed()
	p.caseClosure()
	p.caseGenericHigherOrder()
	p.caseString()
	p.caseSpawnJoin()
	p.caseChanSum()
	p.caseMultiProducer()
	p.caseAutoCloseInvariant()
	p.caseDefer()
	p.caseSelect()
	p.caseStringAcrossTasks()
	p.caseContainerAcrossTasks()
	p.caseFloat()
	prog.WriteString(p.body.String())
	prog.WriteString("}\n")
	return prog.String(), p.out.String(), p.extraFiles
}

// planStructNarrow 决定本用例的结构体类型与取值（声明写入 decl），
// 在生成 main 体之前调用。
func (p *prog) planStructNarrow() {
	n := p.pickNarrow()
	typ := p.name("S")
	p.structType = typ
	p.structNarrow = n
	p.structV0 = p.pickValue(n)
	p.structV1 = p.pickValue(n)
	p.decl.WriteString(fmt.Sprintf("struct %s\n{\n    f %s\n}\n\n", typ, n.name))
}

// buildPanic 生成一个**独立**的 panic 用例（不能放进共享程序：panic 终止
// 进程，后面的输出都不跑）。返回源码 + 期望的 panic 消息子串。
//
// 覆盖的 panic 形态（运行时受控终止，非编译错误）：
//   - 整数除以零（除数是运行时变量，常量除零是编译错误）；
//   - 整数对零取模；
//   - 移位位数越界（>= 位宽）与为负；
//   - 数组 pop 空 / remove 越界（用 assume 外的越界形态）；
//   - 浮点转整数越界（f64→i64 超范围）。
func buildPanic(r *rand.Rand) (src, want string) {
	kind := r.Intn(6)
	switch kind {
	case 0: // 整数除以零
		a := int64(r.Intn(1000) + 1)
		src = fmt.Sprintf(`package main
impt "fmt"

fn main()
{
    val z := i64(0)
    fmt.Println(fmt.ToString(i64(%d) / z))
}
`, a)
		want = "整数除以零"
	case 1: // 整数对零取模
		a := int64(r.Intn(1000) + 1)
		src = fmt.Sprintf(`package main
impt "fmt"

fn main()
{
    val z := i64(0)
    fmt.Println(fmt.ToString(i64(%d) %% z))
}
`, a)
		want = "整数对零取模"
	case 2: // 移位位数越界
		a := int64(r.Intn(1000) + 1)
		sh := int64(64 + r.Intn(60))
		src = fmt.Sprintf(`package main
impt "fmt"

fn main()
{
    val s := i64(%d)
    fmt.Println(fmt.ToString(i64(%d) << s))
}
`, sh, a)
		want = "移位位数越界"
	case 3: // 移位位数为负
		a := int64(r.Intn(1000) + 1)
		sh := int64(-1 - r.Intn(60))
		src = fmt.Sprintf(`package main
impt "fmt"

fn main()
{
    val s := i64(%d)
    fmt.Println(fmt.ToString(i64(%d) << s))
}
`, sh, a)
		want = "移位位数为负"
	case 4: // 浮点转整数越界
		v := fmt.Sprintf("%de%d", int64(r.Intn(9)+1), r.Intn(20)+20) // 大数，超 i64
		src = fmt.Sprintf(`package main
impt "fmt"

fn main()
{
    val f := f64(%s)
    fmt.Println(fmt.ToString(i64(f)))
}
`, v)
		want = "浮点转整数超出可表示范围"
	default: // 数组 pop 空
		src = `package main
impt "fmt"

fn main()
{
    val mut a := []i64{}
    fmt.Println(fmt.ToString(a.pop()))
}
`
		want = "数组 pop 失败"
	}
	return src, want
}

func main() {
	seed := flag.Int64("seed", 1, "随机种子")
	count := flag.Int("count", 50, "生成用例数")
	out := flag.String("out", "", "输出目录（必填）")
	panicMode := flag.Bool("panic", false, "生成 panic 用例（独立程序 + main.expect_panic）")
	flag.Parse()
	if *out == "" {
		fmt.Fprintln(os.Stderr, "必须指定 -out <目录>")
		os.Exit(2)
	}

	r := rand.New(rand.NewSource(*seed))
	if *panicMode {
		for i := 0; i < *count; i++ {
			src, want := buildPanic(r)
			dir := filepath.Join(*out, fmt.Sprintf("p%03d_%03d", *seed, i))
			if err := os.MkdirAll(dir, 0o755); err != nil {
				fmt.Fprintf(os.Stderr, "创建目录失败: %v\n", err)
				os.Exit(1)
			}
			if err := os.WriteFile(filepath.Join(dir, "main.nsr"), []byte(src), 0o644); err != nil {
				fmt.Fprintf(os.Stderr, "写 main.nsr 失败: %v\n", err)
				os.Exit(1)
			}
			if err := os.WriteFile(filepath.Join(dir, "main.expect_panic"), []byte(want+"\n"), 0o644); err != nil {
				fmt.Fprintf(os.Stderr, "写 main.expect_panic 失败: %v\n", err)
				os.Exit(1)
			}
		}
		fmt.Printf("generated %d panic cases under %s\n", *count, *out)
		return
	}
	for i := 0; i < *count; i++ {
		src, exp, extra := build(r)
		dir := filepath.Join(*out, fmt.Sprintf("s%03d_%03d", *seed, i))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			fmt.Fprintf(os.Stderr, "创建目录失败: %v\n", err)
			os.Exit(1)
		}
		if err := os.WriteFile(filepath.Join(dir, "main.nsr"), []byte(src), 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "写 main.nsr 失败: %v\n", err)
			os.Exit(1)
		}
		if err := os.WriteFile(filepath.Join(dir, "main.expected"), []byte(exp), 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "写 main.expected 失败: %v\n", err)
			os.Exit(1)
		}
		for name, content := range extra {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
				fmt.Fprintf(os.Stderr, "写 %s 失败: %v\n", name, err)
				os.Exit(1)
			}
		}
	}
	fmt.Printf("generated %d cases under %s\n", *count, *out)
}
