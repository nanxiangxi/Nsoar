package lsp

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"Nsoar/core"
	"Nsoar/lexer"
	"Nsoar/parser"
	"Nsoar/semantic"
)

type memberInfo struct {
	Params []paramInfo
	Name   string
	Kind   int
	Sym    Symbol
	Type   string
}

type typeInfo struct {
	Name    string
	Fields  []memberInfo
	Methods []memberInfo
}

type paramInfo struct {
	Name string
	Type string
}

type funcInfo struct {
	ReturnType string
	Name       string
	Params     []paramInfo
	Sym        Symbol
}

type projectTypes struct {
	Types       map[string]*typeInfo
	Funcs       map[string]*funcInfo
	Constraints map[string]string // 类型参数名 → 约束接口名
}

func newProjectTypes() *projectTypes {
	return &projectTypes{
		Types:       map[string]*typeInfo{},
		Funcs:       map[string]*funcInfo{},
		Constraints: map[string]string{},
	}
}

func (pt *projectTypes) typeOf(name string) *typeInfo {
	if t, ok := pt.Types[name]; ok {
		return t
	}
	return nil
}

func (pt *projectTypes) members(name string) []memberInfo {
	t := pt.typeOf(name)
	if t == nil {
		return nil
	}
	out := append([]memberInfo{}, t.Fields...)
	out = append(out, t.Methods...)
	return out
}

// allMembers 先查具体类型，再按类型参数约束查接口方法。
func (pt *projectTypes) allMembers(name string) []memberInfo {
	ms := pt.members(name)
	if len(ms) > 0 {
		return ms
	}
	return pt.constraintMembers(name)
}

// constraintMembers 按类型参数约束返回接口方法（T: Display → Display 方法）。
func (pt *projectTypes) constraintMembers(name string) []memberInfo {
	iface := pt.Constraints[name]
	if iface == "" {
		if i := strings.LastIndexByte(name, '.'); i > 0 {
			iface = pt.Constraints[name[i+1:]]
		}
	}
	if iface == "" {
		return nil
	}
	return pt.members(normalizeTypeName(iface))
}

// buildTypeIndex 从目录内 AST 收集结构体字段、impl 方法、函数签名。
func buildTypeIndex(dir string) *projectTypes {
	pt := newProjectTypes()
	_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "pkg", "llvm", "node_modules", "build-log-main":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".nsr") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		prog, _ := parser.Parse(lexer.Tokenize(string(data), path), path)
		if prog == nil {
			return nil
		}
		for _, st := range prog.Stmts {
			switch n := st.(type) {
			case *parser.StructStmt:
				if n.Name == nil {
					continue
				}
				t := pt.ensureType(n.Name.Value)
				for _, f := range n.Fields {
					if f.Name == nil {
						continue
					}
					typ := ""
					if f.Type != nil {
						typ = f.Type.Value
					}
					t.Fields = append(t.Fields, memberInfo{
						Name: f.Name.Value, Kind: 5, // Field
						Type: typ,
						Sym: Symbol{Name: f.Name.Value, Kind: 5, File: path,
							Line: f.Name.Pos.Line, Col: f.Name.Pos.Column},
					})
				}
			case *parser.ImplStmt:
				if n.StructName == nil {
					continue
				}
				t := pt.ensureType(n.StructName.Value)
				for _, m := range n.Methods {
					if m.Name == nil {
						continue
					}
					t.Methods = append(t.Methods, memberInfo{
						Name: m.Name.Value, Kind: 2, Params: paramsOf(m.Params), // Method
						Sym: Symbol{Name: m.Name.Value, Kind: 2, File: path,
							Line: m.Name.Pos.Line, Col: m.Name.Pos.Column},
					})
				}
			case *parser.FnStmt:
				if n.Name == nil || n.Receiver != nil {
					continue
				}
				fi := &funcInfo{Name: n.Name.Value, ReturnType: returnTypeOf(n)}
				fi.Sym = Symbol{Name: n.Name.Value, Kind: 3, File: path,
					Line: n.Name.Pos.Line, Col: n.Name.Pos.Column}
				fi.Params = paramsOf(n.Params)
				pt.Funcs[fi.Name] = fi
			}
		}
		return nil
	})
	return pt
}

func (pt *projectTypes) ensureType(name string) *typeInfo {
	if t, ok := pt.Types[name]; ok {
		return t
	}
	t := &typeInfo{Name: name}
	pt.Types[name] = t
	return t
}

// qualifierPos 返回光标前 `qual.` 的 qual 与起始列（0-based）。
func qualifierPos(text string, line, char int) (string, int, bool) {
	prefix := completionPrefix(text, line, char)
	lines := strings.Split(text, "\n")
	if line < 0 || line >= len(lines) {
		return "", 0, false
	}
	s := lines[line]
	if char > len(s) {
		char = len(s)
	}
	dot := char - len(prefix) - 1
	if dot < 0 || s[dot] != '.' {
		return "", 0, false
	}
	start := dot
	for start > 0 && isIdentByte(s[start-1]) {
		start--
	}
	if start == dot {
		return "", 0, false
	}
	return s[start:dot], start, true
}

// localQualifierType 解析 `qual.` 中 qual 的局部声明类型。
func localQualifierType(text, file string, line, char int, pt *projectTypes, lookup func(string, int, int) string) (string, string, bool) {
	qual, qcol, ok := qualifierPos(text, line, char)
	if !ok {
		return "", "", false
	}
	if lookup != nil {
		if t := lookup(file, line+1, qcol+1); t != "" {
			return qual, normalizeTypeName(t), true
		}
	}
	tokens := lexer.Tokenize(text, file)
	idx := tokenIndexAt(tokens, line, qcol)
	if idx < 0 || tokens[idx].Literal != qual {
		return "", "", false
	}
	depths := tokenDepths(tokens)
	prog, _ := parser.Parse(tokens, file)
	decls := collectLocalDecls(tokens, depths, prog)
	li := resolveLocal(tokens, depths, decls, idx)
	if li < 0 {
		return "", "", false
	}
	typ := decls[li].typ
	if typ == "" {
		typ = inferCallReturn(tokens, decls[li].declIdx, pt, file, lookup)
	}
	return qual, typ, typ != ""
}

// inferCallReturn 从 `val x := f(...)` 的 f 返回类型推断 x 的类型；
// 也支持 `val x := Type.New(...)` 这类静态构造。优先使用语义分析导出的
// 初始化表达式类型（覆盖跨包返回、泛型实例），再回退到本地函数签名表。
func inferCallReturn(tokens []lexer.Token, nameIdx int, pt *projectTypes, file string, lookup func(string, int, int) string) string {
	if nameIdx+2 >= len(tokens) || tokens[nameIdx+1].Type != lexer.COLON_EQ {
		return ""
	}
	k := nameIdx + 2
	init := tokens[k]
	if lookup != nil {
		if t := factNear(lookup, file, init.Pos.Line, init.Pos.Column, 96); t != "" {
			return normalizeTypeName(t)
		}
	}
	if pt == nil || tokens[k].Type != lexer.IDENT {
		return ""
	}
	if k+1 < len(tokens) && tokens[k+1].Type == lexer.DOT {
		if k+2 < len(tokens) && tokens[k+2].Type == lexer.IDENT {
			return tokens[k].Literal
		}
		return ""
	}
	if k+1 < len(tokens) && tokens[k+1].Type == lexer.LPAREN {
		if fi := findFunc(pt, tokens[k].Literal); fi != nil {
			return fi.ReturnType
		}
	}
	return ""
}

func memberItems(ms []memberInfo, prefix string) []map[string]any {
	var out []map[string]any
	for _, m := range ms {
		if prefix != "" && !strings.HasPrefix(m.Name, prefix) {
			continue
		}
		out = append(out, map[string]any{"label": m.Name, "kind": m.Kind})
	}
	return out
}

func findMember(pt *projectTypes, typeName, member string) *memberInfo {
	if pt == nil {
		return nil
	}
	all := pt.allMembers(typeName)
	for i := range all {
		if all[i].Name == member {
			return &all[i]
		}
	}
	return nil
}

// byteOffset 把 LSP 行/列转为字节偏移（ASCII 近似；标识符场景足够）。
func byteOffset(text string, line, char int) int {
	lines := strings.Split(text, "\n")
	if line < 0 || line >= len(lines) {
		return len(text)
	}
	off := 0
	for i := 0; i < line; i++ {
		off += len(lines[i]) + 1
	}
	if char > len(lines[line]) {
		char = len(lines[line])
	}
	return off + char
}

// signatureContext 找光标所在的调用：返回限定名（可空）、函数名、活动参数下标。
func signatureContext(text string, line, char int) (string, string, int, bool) {
	off := byteOffset(text, line, char)
	depth := 0
	open := -1
	for i := off - 1; i >= 0; i-- {
		switch text[i] {
		case ')':
			depth++
		case '(':
			if depth == 0 {
				open = i
			} else {
				depth--
			}
		}
		if open >= 0 {
			break
		}
	}
	if open < 0 {
		return "", "", 0, false
	}
	// 活动参数：括号内顶层逗号数。
	active := 0
	d := 0
	for i := open + 1; i < off; i++ {
		switch text[i] {
		case '(', '[', '{':
			d++
		case ')', ']', '}':
			if d > 0 {
				d--
			}
		case ',':
			if d == 0 {
				active++
			}
		}
	}
	// 函数名（支持 qual.name）。
	j := open - 1
	for j >= 0 && (text[j] == ' ' || text[j] == '\t') {
		j--
	}
	end := j + 1
	for j >= 0 && isIdentByte(text[j]) {
		j--
	}
	name := text[j+1 : end]
	if name == "" {
		return "", "", 0, false
	}
	qual := ""
	if j >= 0 && text[j] == '.' {
		qend := j
		j--
		for j >= 0 && isIdentByte(text[j]) {
			j--
		}
		qual = text[j+1 : qend]
	}
	return qual, name, active, true
}

func findFunc(pt *projectTypes, name string) *funcInfo {
	if pt == nil {
		return nil
	}
	return pt.Funcs[name]
}

func paramsOf(params []parser.Param) []paramInfo {
	var out []paramInfo
	for _, p := range params {
		if p.Name == nil {
			continue
		}
		typ := ""
		if p.Type != nil {
			typ = p.Type.Value
		}
		out = append(out, paramInfo{Name: p.Name.Value, Type: typ})
	}
	return out
}

func returnTypeOf(fn *parser.FnStmt) string {
	if fn == nil || len(fn.ReturnTypes) == 0 || fn.ReturnTypes[0] == nil {
		return ""
	}
	return fn.ReturnTypes[0].Value
}

func factKey(file string, line, col int) string {
	return filepath.Clean(file) + "|" + strconv.Itoa(line) + "|" + strconv.Itoa(col)
}

func normalizeTypeName(s string) string {
	s = strings.TrimPrefix(s, "struct ")
	s = strings.TrimPrefix(s, "enum ")
	// 泛型实例 "pkg.Box<i64>" 的限定前缀在 '<' 之前，需单独剥离；
	// 当前面的条件（不含 <>{}[]）只覆盖普通限定名。
	if i := strings.IndexByte(s, '<'); i >= 0 {
		if dot := strings.LastIndexByte(s[:i], '.'); dot >= 0 {
			return s[dot+1:]
		}
		return s
	}
	if i := strings.LastIndexByte(s, '.'); i >= 0 && !strings.ContainsAny(s, "[]{}<>") {
		s = s[i+1:]
	}
	return s
}

// factNear 在同一行的起始列附近查找语义类型事实；不同 AST 节点对
// 表达式起始位置的定义略有差异（CallExpr 在函数名，StructLit 在 '{'），
// 因此取最近的一个非空事实。
func factNear(lookup func(string, int, int) string, file string, line, col, span int) string {
	if lookup == nil {
		return ""
	}
	if t := lookup(file, line, col); t != "" {
		return t
	}
	for d := 1; d <= span; d++ {
		if t := lookup(file, line, col+d); t != "" {
			return t
		}
		if t := lookup(file, line, col-d); t != "" && col-d > 0 {
			return t
		}
	}
	return ""
}

// applyDeclFacts 把编译器语义声明事实覆盖到 AST 类型索引：
// 字段类型、方法/函数签名使用解析后的类型串，位置取语义事实。
func applyDeclFacts(pt *projectTypes, facts *semantic.DeclFacts, dir string) {
	if pt == nil || facts == nil {
		return
	}
	for name, tf := range facts.Types {
		if !factInDir(tf.Pos.File, dir) {
			continue
		}
		t := pt.ensureType(normalizeTypeName(name))
		if len(tf.Fields) > 0 {
			t.Fields = nil
			for _, f := range tf.Fields {
				t.Fields = append(t.Fields, memberInfo{
					Name: f.Name,
					Kind: 5, // Field
					Type: normalizeTypeName(f.Type),
					Sym:  symbolFromPos(f.Name, f.Pos, 5),
				})
			}
		}
		if len(tf.Methods) > 0 {
			t.Methods = nil
			for _, m := range tf.Methods {
				t.Methods = append(t.Methods, memberInfo{
					Name:   m.Name,
					Kind:   2, // Method
					Params: semanticParams(m.Params),
					Type:   normalizeTypeName(m.Return),
					Sym:    symbolFromPos(m.Name, m.Pos, 2),
				})
			}
		}
	}
	for name, it := range facts.Interfaces {
		if !factInDir(it.Pos.File, dir) {
			continue
		}
		t := pt.ensureType(normalizeTypeName(name))
		t.Methods = nil
		for _, m := range it.Methods {
			t.Methods = append(t.Methods, memberInfo{
				Name:   m.Name,
				Kind:   2, // Method
				Params: semanticParams(m.Params),
				Type:   normalizeTypeName(m.Return),
				Sym:    symbolFromPos(m.Name, m.Pos, 2),
			})
		}
	}
	for key, iface := range facts.Constraints {
		pt.Constraints[shortDeclName(key)] = normalizeTypeName(iface)
	}
	for name, ff := range facts.Funcs {
		if !factInDir(ff.Pos.File, dir) {
			continue
		}
		fi := &funcInfo{
			Name:       shortDeclName(name),
			ReturnType: normalizeTypeName(ff.Return),
			Params:     semanticParams(ff.Params),
			Sym:        symbolFromPos(shortDeclName(name), ff.Pos, 3),
		}
		pt.Funcs[fi.Name] = fi
	}
}

func semanticParams(params []semantic.DeclFactParam) []paramInfo {
	out := make([]paramInfo, 0, len(params))
	for _, p := range params {
		out = append(out, paramInfo{Name: p.Name, Type: normalizeTypeName(p.Type)})
	}
	return out
}

func symbolFromPos(name string, pos core.SourcePos, kind int) Symbol {
	return Symbol{
		Name: name, Kind: kind, File: pos.File,
		Line: pos.Line, Col: pos.Column,
	}
}

func shortDeclName(name string) string {
	if i := strings.LastIndexByte(name, '.'); i > 0 {
		return name[i+1:]
	}
	return name
}

// factInDir 判断事实声明是否属于目录（标准库/依赖目录可能带版本层）。
func factInDir(file, dir string) bool {
	if file == "" || dir == "" {
		return false
	}
	if samePath(filepath.Dir(file), dir) {
		return true
	}
	// 版本目录：事实文件在 dir 的直接子目录里。
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if e.IsDir() && samePath(filepath.Dir(file), filepath.Join(dir, e.Name())) {
			return true
		}
	}
	return false
}
