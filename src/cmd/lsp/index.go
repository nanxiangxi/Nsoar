package lsp

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	"Nsoar/lexer"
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
