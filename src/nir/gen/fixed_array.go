package nirgen

import (
	"Nsoar/core"
	"Nsoar/nir"
	"Nsoar/parser"
	"strconv"
	"strings"
)

// 定长数组在 NIR 中的类型串写法为 "[N]elem"（elem 为 NIR 类型名，
// 可递归嵌套，如 "[2][3]i64"）。运行时表示与切片相同（数组描述符 +
// 元素槽），区别只体现在语义与翻译器的复制点。
//
// parseArrayNIRType 解析数组/切片类型串：
//   - "[]elem"  → (elem, 0, true, true)
//   - "[N]elem" → (elem, N, false, true)
func parseArrayNIRType(typ string) (elem string, fixedLen int, isSlice bool, ok bool) {
	if strings.HasPrefix(typ, "[]") {
		if len(typ) <= 2 {
			return "", 0, true, false
		}
		return typ[2:], 0, true, true
	}
	if n, rest, ok := core.ParseFixedArrayType(typ); ok {
		return rest, n, false, true
	}
	return "", 0, false, false
}

// isArrayNIRType 判断类型串是否为数组/切片（含定长）。
func isArrayNIRType(typ string) bool {
	_, _, _, ok := parseArrayNIRType(typ)
	return ok
}

// arrayElemNIRType 返回数组/切片元素类型串。
func arrayElemNIRType(typ string) string {
	elem, _, _, ok := parseArrayNIRType(typ)
	if !ok {
		return ""
	}
	return elem
}

// fixedArrayNIRLen 返回定长数组长度；非定长返回 (0,false)。
func fixedArrayNIRLen(typ string) (int, bool) {
	_, n, isSlice, ok := parseArrayNIRType(typ)
	if !ok || isSlice {
		return 0, false
	}
	return n, true
}

// fixedArrayNIRType 构造定长数组 NIR 类型串。
func fixedArrayNIRType(n int, elem string) string {
	return "[" + strconv.Itoa(n) + "]" + elem
}

// isFreshFixedArrayExpr 判断表达式产出的定长数组是否已是独立副本：
// 数组字面量与（已按值返回的）函数调用结果可直接转移，无需再克隆。
func (t *Translator) isFreshFixedArrayExpr(expr parser.Expr) bool {
	switch expr.(type) {
	case *parser.ArrayLit, *parser.CallExpr:
		return true
	}
	return false
}

// cloneFixedArrayValue 深克隆定长数组值（值语义的复制点）。
func (t *Translator) cloneFixedArrayValue(block *nir.BasicBlock, val nir.Value, typ string) nir.Value {
	dt := t.cloneTypeFor(typ)
	if dt == nil {
		return val
	}
	return t.emitArenaClone(block, val, arenaDesc{Type: dt})
}

// isMapTypeName 判断类型串是否**本身**是 Map（`map[K]V` / `map`）。
// 不能用 strings.Contains：`[]map[K]V`、`[N]map[K]V` 是数组，包含 "map"
// 但不是 Map（for-in/len 误判会生成错误的 Map 指令）。
func isMapTypeName(typ string) bool {
	return typ == "map" || strings.HasPrefix(typ, "map[")
}

// splitMapNIRType 拆开 NIR 的 Map 类型串 `map[K]V`，返回键与值的类型串。
//
// 为什么不能简单 TrimPrefix("map[string]")：键类型现在是**泛型参数**
// （`map[int]string` / `map[Color]bool`），键名长度不固定，必须找到与
// `[` 配对的 `]`。键类型本身可能嵌套（`map[ptr<int>]V`），所以按
// 方括号深度配对而不是找第一个 `]`。
func splitMapNIRType(typ string) (key string, val string) {
	if !strings.HasPrefix(typ, "map[") {
		return "", ""
	}
	rest := typ[len("map["):]
	depth := 1
	for i := 0; i < len(rest); i++ {
		switch rest[i] {
		case '[':
			depth++
		case ']':
			depth--
			if depth == 0 {
				return rest[:i], rest[i+1:]
			}
		}
	}
	return "", ""
}
