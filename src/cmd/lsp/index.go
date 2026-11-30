package lsp

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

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
		"package", "import", "type", "struct", "enum", "interface", "impl",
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
