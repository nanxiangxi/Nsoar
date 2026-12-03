package lsp

import (
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"unicode"

	"Nsoar/lexer"
	"Nsoar/module"
	"Nsoar/parser"
)

// Symbol 一个可跳转的声明（名称 + 文件内位置）。
type Symbol struct {
	Name string
	Kind int // LSP CompletionItemKind
	File string
	Line int // 1-based
	Col  int // 1-based
}

type projectIndex struct {
	Root    string
	Symbols []Symbol
}

// buildProjectIndex 扫描项目内 .nsr，按 token 邻接关系收集声明：
// fn/struct/enum/interface/type/val 后的标识符。局部变量也计入。
func buildProjectIndex(root string) *projectIndex {
	idx := &projectIndex{Root: root}
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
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
		idx.addFile(path, string(data))
		return nil
	})
	return idx
}

func (idx *projectIndex) addFile(path, text string) {
	tokens := lexer.Tokenize(text, path)
	for i, tok := range tokens {
		if tok.Type != lexer.IDENT || i == 0 {
			continue
		}
		kind := 0
		switch tokens[i-1].Type {
		case lexer.FN:
			kind = 3 // Function
		case lexer.STRUCT:
			kind = 22 // Struct
		case lexer.ENUM:
			kind = 13 // Enum
		case lexer.INTERFACE:
			kind = 8 // Interface
		case lexer.TYPE:
			kind = 7 // Class/type alias
		case lexer.VAL:
			kind = 6 // Variable
		}
		if kind != 0 {
			idx.Symbols = append(idx.Symbols, Symbol{
				Name: tok.Literal, Kind: kind, File: path,
				Line: tok.Pos.Line, Col: tok.Pos.Column,
			})
		}
	}
}

// findDefinition 选择最合适的声明：优先同文件、光标之前最近者，
// 其次项目中第一个同名声明。
func (idx *projectIndex) findDefinition(name, file string, line int) *Symbol {
	var same []*Symbol
	var other *Symbol
	for i := range idx.Symbols {
		s := &idx.Symbols[i]
		if s.Name != name {
			continue
		}
		if samePath(s.File, file) {
			same = append(same, s)
		} else if other == nil {
			other = s
		}
	}
	if len(same) > 0 {
		best := same[0]
		for _, s := range same {
			if s.Line <= line && (best.Line > line || s.Line > best.Line) {
				best = s
			}
		}
		return best
	}
	return other
}

// completions 返回前缀过滤后的补全项：当前文档全部标识符 + 项目索引 +
// 关键字。重复名称去重，函数/变量优先索引里的 kind。
func (idx *projectIndex) completions(text, prefix string) []map[string]any {
	seen := map[string]int{}
	// 当前文档所有标识符（含局部变量、参数使用处）。
	tokens := lexer.Tokenize(text, "")
	for _, tok := range tokens {
		if tok.Type == lexer.IDENT {
			if _, ok := seen[tok.Literal]; !ok {
				seen[tok.Literal] = 6
			}
		}
	}
	for _, s := range idx.Symbols {
		if k, ok := seen[s.Name]; !ok || k == 6 {
			seen[s.Name] = s.Kind
		}
	}
	keywords := []string{
		"package", "impt", "type", "struct", "enum", "interface", "impl",
		"fn", "intrinsic", "extern", "embed", "linkname", "val", "mut",
		"thread_local", "if", "else", "switch", "select", "case", "default",
		"for", "break", "continue", "in", "match", "return", "spawn", "scope",
		"try_scope", "true", "false", "null", "nil",
	}
	for _, k := range keywords {
		if _, ok := seen[k]; !ok {
			seen[k] = 14 // Keyword
		}
	}
	var names []string
	for name := range seen {
		if prefix == "" || strings.HasPrefix(name, prefix) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	out := make([]map[string]any, 0, len(names))
	for _, n := range names {
		out = append(out, map[string]any{"label": n, "kind": seen[n]})
	}
	return out
}

// findProjectRoot 从文件目录向上查找 nsoar.mod；找不到时用文件所在目录。
func findProjectRoot(path string) string {
	dir := filepath.Dir(path)
	for {
		if _, err := os.Stat(filepath.Join(dir, "nsoar.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return filepath.Dir(path)
		}
		dir = parent
	}
}

// wordAt 返回 (行,列) 处的标识符与起始列（0-based 字节列）。
func wordAt(text string, line, char int) (string, int) {
	lines := strings.Split(text, "\n")
	if line < 0 || line >= len(lines) {
		return "", 0
	}
	s := lines[line]
	if char > len(s) {
		char = len(s)
	}
	start := char
	for start > 0 && isIdentByte(s[start-1]) {
		start--
	}
	end := char
	for end < len(s) && isIdentByte(s[end]) {
		end++
	}
	return s[start:end], start
}

// completionPrefix 返回光标前的标识符前缀。
func completionPrefix(text string, line, char int) string {
	lines := strings.Split(text, "\n")
	if line < 0 || line >= len(lines) {
		return ""
	}
	s := lines[line]
	if char > len(s) {
		char = len(s)
	}
	start := char
	for start > 0 && isIdentByte(s[start-1]) {
		start--
	}
	return s[start:char]
}

func isIdentByte(b byte) bool {
	return b == '_' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9'
}

// pathToURI 把本地路径转成 file:// URI（Windows 盘符保留）。
func pathToURI(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	p := filepath.ToSlash(abs)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return "file://" + p
}

// ---- 导入包成员索引（fmt.Println 等） ----

// importsOf 解析源文件的导入表：限定名 → 导入路径。
// 默认限定名是路径最后一段；显式别名优先。
func importsOf(text, path string) map[string]string {
	out := map[string]string{}
	tokens := lexer.Tokenize(text, path)
	prog, _ := parser.Parse(tokens, path)
	if prog == nil {
		return out
	}
	for _, imp := range prog.Imports {
		name := imp.Path
		if i := strings.LastIndexByte(name, '/'); i >= 0 {
			name = name[i+1:]
		}
		if imp.Alias != nil && imp.Alias.Value != "" {
			name = imp.Alias.Value
		}
		out[name] = imp.Path
	}
	return out
}

// memberContext 若光标处于 `qual.Prefix`（或刚输入 `qual.`）中，返回限定名与前缀。
func memberContext(text string, line, char int) (string, string, bool) {
	prefix := completionPrefix(text, line, char)
	lines := strings.Split(text, "\n")
	if line < 0 || line >= len(lines) {
		return "", "", false
	}
	s := lines[line]
	if char > len(s) {
		char = len(s)
	}
	start := char - len(prefix)
	if start <= 0 || s[start-1] != '.' {
		return "", "", false
	}
	end := start - 1 // '.' 的位置
	qend := end
	for qend > 0 && isIdentByte(s[qend-1]) {
		qend--
	}
	if qend == end {
		return "", "", false
	}
	return s[qend:end], prefix, true
}

// qualifiedNameAt 判断 word 是否由 `qual.` 前缀（用于跳转）。
func qualifiedNameAt(text string, line, char int) (string, bool) {
	_, start := wordAt(text, line, char)
	lines := strings.Split(text, "\n")
	if line < 0 || line >= len(lines) {
		return "", false
	}
	s := lines[line]
	if start <= 0 || start-1 >= len(s) || s[start-1] != '.' {
		return "", false
	}
	end := start - 1
	qstart := end
	for qstart > 0 && isIdentByte(s[qstart-1]) {
		qstart--
	}
	if qstart == end {
		return "", false
	}
	return s[qstart:end], true
}

// moduleName 读取 nsoar.mod 的 name（失败返回空）。
func moduleName(root string) string {
	mod, err := module.ParseModFile(filepath.Join(root, "nsoar.mod"))
	if err != nil || mod == nil {
		return ""
	}
	return mod.Name
}

// stdlibRoot 定位 pkg/std（与编译器相同的常见布局）。
func stdlibRoot() string {
	var candidates []string
	if exe, err := os.Executable(); err == nil {
		d := filepath.Dir(exe)
		candidates = append(candidates,
			filepath.Join(d, "..", "pkg", "std"),
			filepath.Join(d, "pkg", "std"),
			filepath.Join(d, "..", "..", "Nsoar", "pkg", "std"),
			filepath.Join(d, "Nsoar", "pkg", "std"),
		)
	}
	if env := os.Getenv("NSOAR_PATH"); env != "" {
		candidates = append(candidates, filepath.Join(env, "pkg", "std"))
	}
	if cwd, err := os.Getwd(); err == nil {
		for d := cwd; ; d = filepath.Dir(d) {
			candidates = append(candidates, filepath.Join(d, "Nsoar", "pkg", "std"), filepath.Join(d, "pkg", "std"))
			if filepath.Dir(d) == d {
				break
			}
		}
	}
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && st.IsDir() {
			return c
		}
	}
	return ""
}

// versionedDir 在包根下选择版本目录（取排序最后者）。
func versionedDir(base string) string {
	if st, err := os.Stat(base); err == nil && st.IsDir() {
		entries, err := os.ReadDir(base)
		if err != nil {
			return ""
		}
		var dirs []string
		for _, e := range entries {
			if e.IsDir() {
				dirs = append(dirs, e.Name())
			}
		}
		if len(dirs) == 0 {
			return base
		}
		sort.Strings(dirs)
		return filepath.Join(base, dirs[len(dirs)-1])
	}
	return ""
}

// packageDir 把导入路径解析为源码目录（标准库/项目内部/外部依赖）。
func packageDir(root, importPath string) string {
	if !strings.Contains(importPath, "/") {
		if std := stdlibRoot(); std != "" {
			return versionedDir(filepath.Join(std, importPath))
		}
		return ""
	}
	mod := moduleName(root)
	if mod != "" && (importPath == mod || strings.HasPrefix(importPath, mod+"/")) {
		rel := strings.TrimPrefix(importPath, mod)
		rel = strings.TrimPrefix(rel, "/")
		return filepath.Join(root, filepath.FromSlash(rel))
	}
	return versionedDir(filepath.Join(root, "pkg", "deps", filepath.FromSlash(importPath)))
}

// memberCompletions 返回包内声明（不含关键字/当前文档标识符）。
func (idx *projectIndex) memberCompletions(prefix string) []map[string]any {
	seen := map[string]int{}
	for _, s := range idx.Symbols {
		if prefix == "" || strings.HasPrefix(s.Name, prefix) {
			if _, ok := seen[s.Name]; !ok {
				seen[s.Name] = s.Kind
			}
		}
	}
	var names []string
	for n := range seen {
		names = append(names, n)
	}
	sort.Strings(names)
	out := make([]map[string]any, 0, len(names))
	for _, n := range names {
		out = append(out, map[string]any{"label": n, "kind": seen[n]})
	}
	return out
}

// findReferences 在项目内扫描同名标识符，返回所有出现位置。
func findReferences(root, name string) []map[string]any {
	var out []map[string]any
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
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
		for _, tok := range lexer.Tokenize(string(data), path) {
			if tok.Type == lexer.IDENT && tok.Literal == name {
				out = append(out, map[string]any{
					"uri": pathToURI(path),
					"range": map[string]any{
						"start": map[string]any{"line": tok.Pos.Line - 1, "character": tok.Pos.Column - 1},
						"end":   map[string]any{"line": tok.Pos.Line - 1, "character": tok.Pos.Column - 1 + len(name)},
					},
				})
			}
		}
		return nil
	})
	return out
}

// ---- 作用域感知的重命名 ----

type localDecl struct {
	name    string
	declIdx int
	endIdx  int
	depth   int
	typ     string
}

// tokenDepths 返回每个 token 之前的块深度；`}` 取外层深度。
func tokenDepths(tokens []lexer.Token) []int {
	out := make([]int, len(tokens))
	d := 0
	for i, t := range tokens {
		if t.Type == lexer.RBRACE {
			d--
			if d < 0 {
				d = 0
			}
		}
		out[i] = d
		if t.Type == lexer.LBRACE {
			d++
		}
	}
	return out
}

// collectLocalDecls 收集 `val`/`mut` 声明及其块作用域。
// inferValType 从声明后的 token 推断简单类型：
//
//	val p Point            → Point
//	val p := Point{...}    → Point
//	val e := E.A(...)      → E
func inferValType(tokens []lexer.Token, nameIdx int) string {
	if nameIdx+1 >= len(tokens) {
		return ""
	}
	if tokens[nameIdx+1].Type == lexer.IDENT {
		return tokens[nameIdx+1].Literal
	}
	if tokens[nameIdx+1].Type != lexer.COLON_EQ || nameIdx+2 >= len(tokens) {
		return ""
	}
	k := nameIdx + 2
	if tokens[k].Type != lexer.IDENT || k+1 >= len(tokens) {
		return ""
	}
	next := tokens[k+1].Type
	if next == lexer.DOT || next == lexer.LBRACE {
		return tokens[k].Literal
	}
	return ""
}

func collectLocalDecls(tokens []lexer.Token, depths []int, prog *parser.Program) []localDecl {
	var out []localDecl
	for i, t := range tokens {
		if t.Type != lexer.VAL {
			continue
		}
		j := i + 1
		if j < len(tokens) && tokens[j].Type == lexer.MUT {
			j++
		}
		for j < len(tokens) {
			if tokens[j].Type != lexer.IDENT {
				break
			}
			decl := localDecl{name: tokens[j].Literal, declIdx: j, depth: depths[j], endIdx: len(tokens)}
			decl.typ = inferValType(tokens, j)
			for k := j + 1; k < len(tokens); k++ {
				if depths[k] < decl.depth {
					decl.endIdx = k
					break
				}
			}
			out = append(out, decl)
			j++
			if j < len(tokens) && tokens[j].Type == lexer.COMMA {
				j++
				continue
			}
			break
		}
	}
	return appendAstDecls(out, tokens, depths, prog)
}

type astScope struct {
	shorthand bool
	names     []*parser.Identifier
	types     []string
	body      *parser.BlockStmt
}

// collectAstScopes 用反射遍历 AST，收集参数、for 变量、match 绑定的作用域。
func collectAstScopes(prog *parser.Program) []astScope {
	var out []astScope
	if prog == nil {
		return out
	}
	walkAST(reflect.ValueOf(prog), &out)
	return out
}

func walkAST(v reflect.Value, out *[]astScope) {
	if !v.IsValid() {
		return
	}
	switch v.Kind() {
	case reflect.Interface, reflect.Pointer:
		if v.IsNil() {
			return
		}
		walkAST(v.Elem(), out)
		return
	case reflect.Struct:
		if v.CanInterface() {
			switch n := v.Interface().(type) {
			case parser.MatchCase:
				addMatchScope(n.Bindings, n.Body, n.Shorthand, out)
			case *parser.MatchCase:
				if n != nil {
					addMatchScope(n.Bindings, n.Body, n.Shorthand, out)
				}
			case *parser.FnStmt:
				if n != nil && n.Body != nil {
					addParamScope(n.Params, n.Body, out)
				}
			case *parser.ClosureExpr:
				if n != nil && n.Body != nil {
					addParamScope(n.Params, n.Body, out)
				}
			case *parser.ForStmt:
				if n != nil && n.Body != nil {
					var names []*parser.Identifier
					var types []string
					if n.IndexVar != nil {
						names = append(names, n.IndexVar)
						types = append(types, "")
					}
					if n.IterVar != nil {
						names = append(names, n.IterVar)
						types = append(types, "")
					}
					*out = append(*out, astScope{names: names, types: types, body: n.Body})
				}
			}
		}
		for i := 0; i < v.NumField(); i++ {
			f := v.Field(i)
			if f.CanInterface() {
				walkAST(f, out)
			}
		}
	case reflect.Slice, reflect.Array:
		for i := 0; i < v.Len(); i++ {
			f := v.Index(i)
			if f.CanInterface() {
				walkAST(f, out)
			}
		}
	}
}

func addParamScope(params []parser.Param, body *parser.BlockStmt, out *[]astScope) {
	var names []*parser.Identifier
	var types []string
	for _, p := range params {
		names = append(names, p.Name)
		typ := ""
		if p.Type != nil {
			typ = p.Type.Value
		}
		types = append(types, typ)
	}
	*out = append(*out, astScope{names: names, types: types, body: body})
}

func addMatchScope(names []*parser.Identifier, body *parser.BlockStmt, shorthand bool, out *[]astScope) {
	if body == nil || len(names) == 0 {
		return
	}
	types := make([]string, len(names))
	*out = append(*out, astScope{names: names, types: types, body: body, shorthand: shorthand})
}

// tokenAtPos 找指定行列的 IDENT token。
func tokenAtPos(tokens []lexer.Token, line, col int) int {
	for i, t := range tokens {
		if t.Type == lexer.IDENT && t.Pos.Line == line && t.Pos.Column == col {
			return i
		}
	}
	return -1
}

// blockRange 从 from 之后找第一个 `{`，返回匹配的 `}` 下标。
func blockRange(tokens []lexer.Token, depths []int, from int) (int, int) {
	open := -1
	for i := from; i < len(tokens); i++ {
		if tokens[i].Type == lexer.LBRACE {
			open = i
			break
		}
	}
	if open < 0 {
		return -1, -1
	}
	od := depths[open]
	for j := open + 1; j < len(tokens); j++ {
		if tokens[j].Type == lexer.RBRACE && depths[j] == od {
			return open, j
		}
	}
	return open, len(tokens) - 1
}

// shorthandEnd 简写 match 分支 `Pat(x) => expr` 的绑定作用域到本行结尾，
// 避免泄漏到后续 case；跨行表达式回退到外层块末尾。
func shorthandEnd(tokens []lexer.Token, declIdx, fallback int) int {
	arrow := -1
	for k := declIdx + 1; k+1 < len(tokens); k++ {
		if tokens[k].Type == lexer.ASSIGN && tokens[k+1].Type == lexer.GT {
			arrow = k
			break
		}
	}
	if arrow < 0 {
		return fallback
	}
	for k := arrow + 2; k < len(tokens); k++ {
		if tokens[k].NewlineAfter {
			return k + 1
		}
	}
	return fallback
}

// appendAstDecls 把 AST 作用域转换为 token 区间声明。
func appendAstDecls(out []localDecl, tokens []lexer.Token, depths []int, prog *parser.Program) []localDecl {
	for _, sc := range collectAstScopes(prog) {
		for i, id := range sc.names {
			if id == nil || id.Value == "_" || id.Value == "" {
				continue
			}
			di := tokenAtPos(tokens, id.Pos.Line, id.Pos.Column)
			if di < 0 {
				continue
			}
			var end int
			if sc.shorthand {
				end = shorthandEnd(tokens, di, len(tokens)-1)
			} else {
				_, end = blockRange(tokens, depths, di)
			}
			if end < 0 {
				continue
			}
			typ := ""
			if i < len(sc.types) {
				typ = sc.types[i]
			}
			out = append(out, localDecl{
				name: id.Value, declIdx: di, endIdx: end, depth: depths[di], typ: typ,
			})
		}
	}
	return out
}

// resolveLocal 返回 token idx 解析到的局部声明下标（在 decls 中），没有返回 -1。
func resolveLocal(tokens []lexer.Token, depths []int, decls []localDecl, idx int) int {
	name := tokens[idx].Literal
	best := -1
	bestPos := -1
	for di := range decls {
		d := &decls[di]
		if d.name != name || d.depth == 0 {
			continue
		}
		if idx == d.declIdx {
			return di
		}
		if d.declIdx < idx && idx < d.endIdx && d.depth <= depths[idx] && d.declIdx > bestPos {
			best = di
			bestPos = d.declIdx
		}
	}
	return best
}

// tokenIndexAt 找光标处的标识符 token。
func tokenIndexAt(tokens []lexer.Token, line, char int) int {
	col := char + 1
	for i, t := range tokens {
		if t.Type != lexer.IDENT || t.Pos.Line != line+1 {
			continue
		}
		if col >= t.Pos.Column && col < t.Pos.Column+len(t.Literal) {
			return i
		}
	}
	return -1
}

// renameEdits 计算重命名编辑；返回 nil 表示没有可重命名符号。
//
// 局部 `val` 声明按块作用域解析（同名遮蔽不会误改）；顶层/函数/类型名
// 按项目全局名处理，并排除被局部声明遮蔽的出现。
func renameEdits(root, file, text string, line, char int, newName string) map[string]any {
	tokens := lexer.Tokenize(text, file)
	idx := tokenIndexAt(tokens, line, char)
	if idx < 0 {
		return nil
	}
	name := tokens[idx].Literal
	depths := tokenDepths(tokens)
	prog, _ := parser.Parse(tokens, file)
	decls := collectLocalDecls(tokens, depths, prog)
	local := resolveLocal(tokens, depths, decls, idx)
	// 光标正好在 val 声明名上：resolveLocal 已返回它；否则检查前一个 token。
	if local < 0 && idx > 0 && (tokens[idx-1].Type == lexer.VAL || tokens[idx-1].Type == lexer.MUT) {
		for di := range decls {
			if decls[di].declIdx == idx {
				local = di
				break
			}
		}
	}

	changes := map[string][]map[string]any{}
	addEdit := func(path string, t lexer.Token) {
		uri := pathToURI(path)
		changes[uri] = append(changes[uri], map[string]any{
			"range": map[string]any{
				"start": map[string]any{"line": t.Pos.Line - 1, "character": t.Pos.Column - 1},
				"end":   map[string]any{"line": t.Pos.Line - 1, "character": t.Pos.Column - 1 + len(t.Literal)},
			},
			"newText": newName,
		})
	}

	if local >= 0 {
		target := decls[local]
		for i, t := range tokens {
			if t.Type != lexer.IDENT || t.Literal != name {
				continue
			}
			if i == target.declIdx || resolveLocal(tokens, depths, decls, i) == local {
				addEdit(file, t)
			}
		}
		return map[string]any{"changes": changes}
	}

	// 全局：项目内所有未被局部遮蔽的同名出现。
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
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
		ts := lexer.Tokenize(string(data), path)
		ds := tokenDepths(ts)
		prog, _ := parser.Parse(ts, path)
		ls := collectLocalDecls(ts, ds, prog)
		for i, t := range ts {
			if t.Type != lexer.IDENT || t.Literal != name {
				continue
			}
			if resolveLocal(ts, ds, ls, i) < 0 {
				// 顶层 val 自身应包含；resolveLocal 对 depth==0 直接返回 -1。
				addEdit(path, t)
			}
		}
		return nil
	})
	if len(changes) == 0 {
		return nil
	}
	return map[string]any{"changes": changes}
}

// validIdentifier 新名称必须是合法标识符（字母/下划线开头，字母数字下划线）。
func validIdentifier(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		if i == 0 {
			if r != '_' && !unicode.IsLetter(r) {
				return false
			}
		} else if r != '_' && !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

// referencesScoped 作用域感知的引用查找：局部 val 只返回同一绑定，
// 全局名返回项目内未被局部遮蔽的出现。
func referencesScoped(root, file, text string, line, char int) []map[string]any {
	tokens := lexer.Tokenize(text, file)
	idx := tokenIndexAt(tokens, line, char)
	if idx < 0 {
		return []map[string]any{}
	}
	name := tokens[idx].Literal
	depths := tokenDepths(tokens)
	prog, _ := parser.Parse(tokens, file)
	decls := collectLocalDecls(tokens, depths, prog)
	local := resolveLocal(tokens, depths, decls, idx)
	if local < 0 && idx > 0 && (tokens[idx-1].Type == lexer.VAL || tokens[idx-1].Type == lexer.MUT) {
		for di := range decls {
			if decls[di].declIdx == idx {
				local = di
				break
			}
		}
	}
	loc := func(path string, t lexer.Token) map[string]any {
		return map[string]any{
			"uri": pathToURI(path),
			"range": map[string]any{
				"start": map[string]any{"line": t.Pos.Line - 1, "character": t.Pos.Column - 1},
				"end":   map[string]any{"line": t.Pos.Line - 1, "character": t.Pos.Column - 1 + len(t.Literal)},
			},
		}
	}
	var out []map[string]any
	if local >= 0 {
		for i, t := range tokens {
			if t.Type == lexer.IDENT && t.Literal == name {
				if i == decls[local].declIdx || resolveLocal(tokens, depths, decls, i) == local {
					out = append(out, loc(file, t))
				}
			}
		}
		return out
	}
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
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
		ts := lexer.Tokenize(string(data), path)
		ds := tokenDepths(ts)
		prog, _ := parser.Parse(ts, path)
		ls := collectLocalDecls(ts, ds, prog)
		for i, t := range ts {
			if t.Type == lexer.IDENT && t.Literal == name && resolveLocal(ts, ds, ls, i) < 0 {
				out = append(out, loc(path, t))
			}
		}
		return nil
	})
	return out
}

// findDefinitionSamePkg 只在同文件或同目录（同一包）的声明中选择，
// 避免裸标识符被解析到其它包的同名符号。
func (idx *projectIndex) findDefinitionSamePkg(name, file string, line int) *Symbol {
	dir := filepath.Dir(file)
	var sameFile, sameDir *Symbol
	for i := range idx.Symbols {
		s := &idx.Symbols[i]
		if s.Name != name {
			continue
		}
		if samePath(s.File, file) {
			if sameFile == nil || (s.Line <= line && s.Line > sameFile.Line) {
				sameFile = s
			}
		} else if filepath.Dir(s.File) == dir {
			if sameDir == nil {
				sameDir = s
			}
		}
	}
	if sameFile != nil {
		return sameFile
	}
	return sameDir
}
