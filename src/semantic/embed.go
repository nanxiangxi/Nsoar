package semantic

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	"Nsoar/constexpr"
	"Nsoar/core"
	"Nsoar/parser"
)

// ============================================================================
// 编译期文件嵌入 embed（文档 01_语法/21_embed.md）
//
// `embed("glob") val X := T` 在编译期把文件内容变成常量，产物进 .rodata，
// 运行时不需要读磁盘。这是编译器内核自举（D246）的基础：用 Nsoar 写的
// 运行时源码必须随编译器分发，不能依赖安装目录里的 .a。
//
// 分工：
//   - parser 只绑定模式串与 val 声明（不碰 I/O）；
//   - 本文件负责模式展开、读文件、按目标类型决定结果形态；
//   - constexpr 把结果包装成常量值（string / 数组）。
// ============================================================================

// embedFile 一个被嵌入的文件。
type embedFile struct {
	// name 文件名（不含目录）
	name string
	// source 文件全文
	source string
}

// globMatch 判断文件名是否匹配简单 glob 模式。
//
// 支持的语法（刻意保持最小）：
//   - `*`  匹配任意个字符（不含 '/'）
//   - `?`  匹配单个字符
//   - 其余按字面比较
//
// 不支持 `**` / `[a-z]` / `{a,b}`：它们让「匹配确定性」难以说明，
// 而 embed 的场景（内嵌一个目录的源文件）用 `dir/*.nsr` 就够了。
//
// 实现是标准的「星号回溯」算法：记住最近一个 '*' 的位置与被匹配串位置，
// 失配时回退。O(n·m) 最坏，但文件名很短。
func globMatch(pattern, name string) bool {
	pi, ni := 0, 0
	starPi, starNi := -1, 0
	for ni < len(name) {
		if pi < len(pattern) {
			switch pattern[pi] {
			case '*':
				starPi, starNi = pi, ni
				pi++
				// 跳过连续的 '*'
				for pi < len(pattern) && pattern[pi] == '*' {
					pi++
				}
				continue
			case '?':
				pi++
				ni++
				continue
			default:
				if pattern[pi] == name[ni] {
					pi++
					ni++
					continue
				}
			}
		}
		// 失配：回退到上一个 '*'
		if starPi < 0 {
			return false
		}
		pi = starPi + 1
		starNi++
		ni = starNi
	}
	// 模式剩余部分必须全是 '*'
	for pi < len(pattern) {
		if pattern[pi] != '*' {
			return false
		}
		pi++
	}
	return true
}

// expandEmbedPattern 把 embed 模式展开成文件列表（按文件名升序）。
//
// 模式**相对当前源文件目录**解析（与 import 的相对路径规则一致）。
// 排序保证同一份源码在任何平台上编译出的程序字节一致。
func expandEmbedPattern(pattern, srcFile string) ([]embedFile, error) {
	dir := "."
	pat := pattern
	if i := strings.LastIndexByte(pattern, '/'); i >= 0 {
		dir = pattern[:i]
		pat = pattern[i+1:]
	}
	srcDir := filepath.Dir(srcFile)
	fullDir := srcDir
	if dir != "" && dir != "." {
		fullDir = filepath.Join(srcDir, dir)
	}

	entries, err := os.ReadDir(fullDir)
	if err != nil {
		return nil, constexpr.Errorf(core.SourcePos{},
			"embed 无法读取目录: %s（%v）", fullDir, err)
	}

	var out []embedFile
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !globMatch(pat, name) {
			continue
		}
		full := filepath.Join(fullDir, name)
		data, err := os.ReadFile(full)
		if err != nil {
			return nil, constexpr.Errorf(core.SourcePos{}, "embed 无法读取文件: %s（%v）", full, err)
		}
		out = append(out, embedFile{name: name, source: string(data)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].name < out[j].name })
	return out, nil
}

// embedStructOk 结构体是否恰好有 name + source 两个 string 字段。
func embedStructOk(t *core.Type) bool {
	if t == nil || t.Kind != core.TypeStruct || len(t.Fields) != 2 {
		return false
	}
	var hasName, hasSource bool
	for _, f := range t.Fields {
		if f.Type == nil || f.Type.Kind != core.TypeString {
			return false
		}
		switch f.Name {
		case "name":
			hasName = true
		case "source":
			hasSource = true
		}
	}
	return hasName && hasSource
}

// evalEmbedConst 求值 embed 声明的内容。
//
// 结果形态由目标类型决定（源码类型名，来自 stmt.Types[0].Value）：
//   - string   → KindString，单文件
//   - []u8     → KindArray（元素 KindInt/u8），单文件
//   - []T      → KindArray（元素 KindStruct，name/source 字段），多文件
func (a *Analyzer) evalEmbedConst(stmt *parser.ValStmt, typeName string, srcFile string) (*constexpr.Value, error) {
	// 初始化器必须是空值占位（规范 §2）：
	//   string  → ""
	//   []u8 / []T → []
	// 写非空值说明作者以为字面量会生效，而实际会被文件内容替换——
	// 静默覆盖比报错更糟。
	for _, v := range stmt.Values {
		switch lit := v.(type) {
		case *parser.StringLit:
			if lit.Value != "" {
				return nil, constexpr.Errorf(lit.GetPos(),
					"embed 声明的初始化器必须是空字符串（内容由文件提供）")
			}
		case *parser.ArrayLit:
			if len(lit.Elems) != 0 {
				return nil, constexpr.Errorf(lit.GetPos(),
					"embed 声明的初始化器必须是空数组（内容由文件提供）")
			}
		default:
			return nil, constexpr.Errorf(v.GetPos(),
				"embed 声明的初始化器必须是空值占位（\"\" 或 []）")
		}
	}

	if srcFile == "" {
		srcFile = a.filePath
	}
	files, err := expandEmbedPattern(stmt.EmbedPattern, srcFile)
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, constexpr.Errorf(stmt.GetPos(),
			"embed 模式未匹配到任何文件: %s", stmt.EmbedPattern)
	}

	// string
	if typeName == "string" {
		if len(files) != 1 {
			return nil, constexpr.Errorf(stmt.GetPos(),
				"embed 匹配到 %d 个文件，不能赋给 string（请用结构体数组）", len(files))
		}
		return &constexpr.Value{
			Kind: constexpr.KindString,
			Type: core.StringType,
			Str:  files[0].source,
		}, nil
	}

	// []u8 → 字节数组常量
	if typeName == "[]u8" {
		if len(files) != 1 {
			return nil, constexpr.Errorf(stmt.GetPos(),
				"embed 匹配到 %d 个文件，不能赋给 []u8", len(files))
		}
		data := []byte(files[0].source)
		elems := make([]constexpr.Value, len(data))
		for i, b := range data {
			elems[i] = constexpr.Value{Kind: constexpr.KindInt, Type: core.U8Type, Int: int64(b)}
		}
		return &constexpr.Value{
			Kind:  constexpr.KindArray,
			Type:  core.NewArrayType(core.U8Type),
			Elems: elems,
		}, nil
	}

	// []T：多文件 → 结构体数组
	if !strings.HasPrefix(typeName, "[]") {
		return nil, constexpr.Errorf(stmt.GetPos(),
			"embed 的目标类型必须是 string、[]u8 或含 name/source 字段的结构体数组")
	}
	elemName := typeName[2:]
	var elemType *core.Type
	if sym := a.st.Resolve(elemName); sym != nil {
		elemType = sym.Type
	}
	if elemType == nil || elemType.Kind != core.TypeStruct {
		return nil, constexpr.Errorf(stmt.GetPos(),
			"embed 的目标元素类型必须是结构体: %s", elemName)
	}
	if !embedStructOk(elemType) {
		return nil, constexpr.Errorf(stmt.GetPos(),
			"embed 的目标结构体必须恰好包含 name 与 source 两个 string 字段")
	}
	elems := make([]constexpr.Value, len(files))
	for i, f := range files {
		elems[i] = constexpr.Value{
			Kind: constexpr.KindStruct,
			Type: elemType,
			Name: elemType.Name,
			Fields: []constexpr.FieldValue{
				{Name: "name", Value: constexpr.Value{
					Kind: constexpr.KindString, Type: core.StringType, Str: f.name}},
				{Name: "source", Value: constexpr.Value{
					Kind: constexpr.KindString, Type: core.StringType, Str: f.source}},
			},
		}
	}
	return &constexpr.Value{
		Kind:  constexpr.KindArray,
		Type:  core.NewArrayType(elemType),
		Elems: elems,
	}, nil
}
