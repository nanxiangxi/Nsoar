// Command lsp — 最小语言服务器（stdio + LSP 3.17 子集）。
//
// 能力：initialize / shutdown / exit、textDocument/didOpen / didChange /
// didSave / didClose。诊断分两层：didChange 只跑词法/语法（快）；
// didOpen/didSave 额外跑项目语义分析（build.DiagnoseProject，不进入后端）。
package lsp

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"Nsoar/cmd/build"
	"Nsoar/core"
	"Nsoar/lexer"
	"Nsoar/module"
	"Nsoar/parser"
	"Nsoar/semantic"
)

// Command implements registry.Command.
type Command struct{}

func (c *Command) Name() string  { return "lsp" }
func (c *Command) Usage() string { return "nsoar lsp" }
func (c *Command) Description() string {
	return "启动语言服务器（stdio；LSP 诊断）"
}

func (c *Command) Run(args []string) error {
	s := newServer(os.Stdin, os.Stdout)
	return s.serve()
}

type server struct {
	in        *bufio.Reader
	out       io.Writer
	docs      map[string]string
	indexes   map[string]*projectIndex
	facts     map[string]string
	declFacts *semantic.DeclFacts
	types     map[string]*projectTypes
	mu        sync.Mutex
	execMu    sync.Mutex
	diagSeq   map[string]int
}

func newServer(in io.Reader, out io.Writer) *server {
	return &server{
		in:      bufio.NewReader(in),
		out:     out,
		docs:    map[string]string{},
		indexes: map[string]*projectIndex{},
		facts:   map[string]string{},
		types:   map[string]*projectTypes{},
		diagSeq: map[string]int{},
	}
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type positionParams struct {
	TextDocument struct {
		URI string `json:"uri"`
	} `json:"textDocument"`
	Position struct {
		Line      int `json:"line"`
		Character int `json:"character"`
	} `json:"position"`
}

func (s *server) serve() error {
	for {
		msg, err := readMessage(s.in)
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		var req rpcRequest
		if err := json.Unmarshal(msg, &req); err != nil {
			continue
		}
		stop := s.handle(&req)
		if stop {
			return nil
		}
	}
}

// readMessage 读取 LSP 帧：Content-Length 头 + JSON 体。
func readMessage(r *bufio.Reader) ([]byte, error) {
	length := -1
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			break
		}
		if i := strings.IndexByte(line, ':'); i > 0 {
			key := strings.TrimSpace(line[:i])
			val := strings.TrimSpace(line[i+1:])
			if strings.EqualFold(key, "Content-Length") {
				n, err := strconv.Atoi(val)
				if err != nil || n < 0 {
					return nil, fmt.Errorf("非法 Content-Length: %q", val)
				}
				length = n
			}
		}
	}
	if length < 0 {
		return nil, fmt.Errorf("缺少 Content-Length")
	}
	body := make([]byte, length)
	if _, err := io.ReadFull(r, body); err != nil {
		return nil, err
	}
	return body, nil
}

func (s *server) write(v any) {
	body, err := json.Marshal(v)
	if err != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	fmt.Fprintf(s.out, "Content-Length: %d\r\n\r\n", len(body))
	_, _ = s.out.Write(body)
}

func (s *server) reply(id json.RawMessage, result any) {
	if len(id) == 0 {
		return
	}
	s.write(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"result":  result,
	})
}

func (s *server) notify(method string, params any) {
	s.write(map[string]any{
		"jsonrpc": "2.0",
		"method":  method,
		"params":  params,
	})
}

func (s *server) handle(req *rpcRequest) bool {
	switch req.Method {
	case "initialize":
		s.reply(req.ID, map[string]any{
			"capabilities": map[string]any{
				"textDocumentSync":   1, // 1 = Full
				"positionEncoding":   "utf-16",
				"definitionProvider": true,
				"hoverProvider":      true,
				"documentSymbolProvider": true,
				"referencesProvider": true,
				"renameProvider":     true,
				"completionProvider": map[string]any{
					"resolveProvider":   false,
					"triggerCharacters": []string{".", ":"},
				},
			},
			"serverInfo": map[string]any{"name": "nsoar-lsp", "version": module.CompilerVersion},
		})
	case "initialized":
		// notification，无需响应
	case "shutdown":
		s.reply(req.ID, nil)
	case "exit":
		return true
	case "textDocument/didOpen":
		var p struct {
			TextDocument struct {
				URI  string `json:"uri"`
				Text string `json:"text"`
			} `json:"textDocument"`
		}
		if json.Unmarshal(req.Params, &p) == nil {
			s.docs[p.TextDocument.URI] = p.TextDocument.Text
			s.invalidateIndex(uriPath(p.TextDocument.URI))
			s.scheduleDiagnostics(p.TextDocument.URI, p.TextDocument.Text, true)
		}
	case "textDocument/didChange":
		var p struct {
			TextDocument struct {
				URI string `json:"uri"`
			} `json:"textDocument"`
			ContentChanges []struct {
				Text string `json:"text"`
			} `json:"contentChanges"`
		}
		if json.Unmarshal(req.Params, &p) == nil {
			if len(p.ContentChanges) > 0 {
				text := p.ContentChanges[len(p.ContentChanges)-1].Text
				s.docs[p.TextDocument.URI] = text
				s.scheduleDiagnostics(p.TextDocument.URI, text, false)
			}
		}
	case "textDocument/didSave":
		var p struct {
			TextDocument struct {
				URI string `json:"uri"`
			} `json:"textDocument"`
		}
		if json.Unmarshal(req.Params, &p) == nil {
			if text, ok := s.docs[p.TextDocument.URI]; ok {
				s.invalidateIndex(uriPath(p.TextDocument.URI))
				s.scheduleDiagnostics(p.TextDocument.URI, text, true)
			}
		}
	case "textDocument/completion":
		var p positionParams
		if json.Unmarshal(req.Params, &p) == nil {
			path := uriPath(p.TextDocument.URI)
			text := s.documentText(p.TextDocument.URI, path)
			s.ensureFacts(path)
			root := findProjectRoot(path)
			if qual, prefix, ok := memberContext(text, p.Position.Line, p.Position.Character); ok {
				if _, typ, isVar := localQualifierType(text, path, p.Position.Line, p.Position.Character, s.typeIndexFor(root), s.typeFact); isVar {
					ms := s.typeIndexFor(root).allMembers(typ)
					if len(ms) > 0 {
						s.reply(req.ID, map[string]any{"isIncomplete": false, "items": memberItems(ms, prefix)})
						break
					}
				}
				if ip, found := importsOf(text, path)[qual]; found {
					if dir := packageDir(root, ip); dir != "" {
						items := s.dirIndex(dir).memberCompletions(prefix)
						s.reply(req.ID, map[string]any{"isIncomplete": false, "items": items})
						break
					}
				}
			}
			prefix := completionPrefix(text, p.Position.Line, p.Position.Character)
			items := s.indexFor(path).completions(text, prefix)
			s.reply(req.ID, map[string]any{"isIncomplete": false, "items": items})
		}
	case "textDocument/definition":
		var p positionParams
		if json.Unmarshal(req.Params, &p) == nil {
			path := uriPath(p.TextDocument.URI)
			text := s.documentText(p.TextDocument.URI, path)
			s.ensureFacts(path)
			word, _ := wordAt(text, p.Position.Line, p.Position.Character)
			if word == "" {
				s.reply(req.ID, nil)
				break
			}
			root := findProjectRoot(path)
			var sym *Symbol
			if qual, ok := qualifiedNameAt(text, p.Position.Line, p.Position.Character); ok {
				if _, typ, isVar := localQualifierType(text, path, p.Position.Line, p.Position.Character, s.typeIndexFor(root), s.typeFact); isVar {
					if m := findMember(s.typeIndexFor(root), typ, word); m != nil {
						s.reply(req.ID, map[string]any{
							"uri": pathToURI(m.Sym.File),
							"range": map[string]any{
								"start": map[string]any{"line": m.Sym.Line - 1, "character": m.Sym.Col - 1},
								"end":   map[string]any{"line": m.Sym.Line - 1, "character": m.Sym.Col - 1 + len(word)},
							},
						})
						break
					}
				}
				if ip, found := importsOf(text, path)[qual]; found {
					if dir := packageDir(root, ip); dir != "" {
						sym = s.dirIndex(dir).findDefinition(word, path, p.Position.Line+1)
					}
				}
			}
			if sym == nil {
				sym = s.indexFor(path).findDefinition(word, path, p.Position.Line+1)
			}
			if sym == nil {
				s.reply(req.ID, nil)
				break
			}
			s.reply(req.ID, map[string]any{
				"uri": pathToURI(sym.File),
				"range": map[string]any{
					"start": map[string]any{"line": sym.Line - 1, "character": sym.Col - 1},
					"end":   map[string]any{"line": sym.Line - 1, "character": sym.Col - 1 + len(word)},
				},
			})
		}
	case "textDocument/signatureHelp":
		var p positionParams
		if json.Unmarshal(req.Params, &p) == nil {
			path := uriPath(p.TextDocument.URI)
			text := s.documentText(p.TextDocument.URI, path)
			qual, name, active, ok := signatureContext(text, p.Position.Line, p.Position.Character)
			s.ensureFacts(path)
			if !ok {
				s.reply(req.ID, nil)
				break
			}
			root := findProjectRoot(path)
			var params []paramInfo
			if qual != "" {
				if _, typ, isVar := localQualifierType(text, path, p.Position.Line, p.Position.Character, s.typeIndexFor(root), s.typeFact); isVar {
					if m := findMember(s.typeIndexFor(root), typ, name); m != nil {
						params = m.Params
					}
				}
				if params == nil {
					if ip, found := importsOf(text, path)[qual]; found {
						if dir := packageDir(root, ip); dir != "" {
							if fi := findFunc(s.typeIndexFor(dir), name); fi != nil {
								params = fi.Params
							}
						}
					}
				}
			} else if fi := findFunc(s.typeIndexFor(root), name); fi != nil {
				params = fi.Params
			}
			if params == nil {
				s.reply(req.ID, nil)
				break
			}
			var labels []string
			for _, prm := range params {
				if prm.Type != "" {
					labels = append(labels, prm.Name+" "+prm.Type)
				} else {
					labels = append(labels, prm.Name)
				}
			}
			paramsOut := make([]map[string]any, 0, len(labels))
			for _, l := range labels {
				paramsOut = append(paramsOut, map[string]any{"label": l})
			}
			sigLabel := name + "(" + strings.Join(labels, ", ") + ")"
			s.reply(req.ID, map[string]any{
				"signatures": []map[string]any{{
					"label":      sigLabel,
					"parameters": paramsOut,
				}},
				"activeSignature": 0,
				"activeParameter": active,
			})
		}
	case "textDocument/references":
		var p positionParams
		if json.Unmarshal(req.Params, &p) == nil {
			path := uriPath(p.TextDocument.URI)
			text := s.documentText(p.TextDocument.URI, path)
			root := findProjectRoot(path)
			locs := referencesScoped(root, path, text, p.Position.Line, p.Position.Character)
			if locs == nil {
				locs = []map[string]any{}
			}
			s.reply(req.ID, locs)
		}
	case "textDocument/rename":
		var p renameParams
		if json.Unmarshal(req.Params, &p) == nil {
			if !validIdentifier(p.NewName) {
				s.reply(req.ID, nil)
				break
			}
			path := uriPath(p.TextDocument.URI)
			text := s.documentText(p.TextDocument.URI, path)
			edit := renameEdits(findProjectRoot(path), path, text, p.Position.Line, p.Position.Character, p.NewName)
			s.reply(req.ID, edit)
		}
	case "textDocument/hover":
		var p positionParams
		if json.Unmarshal(req.Params, &p) == nil {
			path := uriPath(p.TextDocument.URI)
			text := s.documentText(p.TextDocument.URI, path)
			word, _ := wordAt(text, p.Position.Line, p.Position.Character)
			if word == "" {
				s.reply(req.ID, nil)
				break
			}
			root := findProjectRoot(path)
			// 先用当前缓冲区（未保存的新文件也有符号），再退回磁盘索引。
			tmpIdx := &projectIndex{Root: filepath.Dir(path)}
			tmpIdx.addFile(path, text)
			sym := tmpIdx.findDefinitionSamePkg(word, path, p.Position.Line+1)
			if sym == nil {
				sym = s.indexFor(path).findDefinitionSamePkg(word, path, p.Position.Line+1)
			}
			if qual, ok := qualifiedNameAt(text, p.Position.Line, p.Position.Character); ok {
				if ip, found := importsOf(text, path)[qual]; found {
					if dir := packageDir(root, ip); dir != "" {
						if m := s.dirIndex(dir).findDefinition(word, path, p.Position.Line+1); m != nil {
							sym = m
						}
					}
				}
			}
			if sym == nil {
				s.reply(req.ID, nil)
				break
			}
			decl := ""
			if samePath(sym.File, path) {
				lines := strings.Split(text, "\n")
				if sym.Line-1 >= 0 && sym.Line-1 < len(lines) {
					decl = strings.TrimSpace(lines[sym.Line-1])
				}
			} else if data, err := os.ReadFile(sym.File); err == nil {
				lines := strings.Split(string(data), "\n")
				if sym.Line-1 >= 0 && sym.Line-1 < len(lines) {
					decl = strings.TrimSpace(lines[sym.Line-1])
				}
			}
			s.reply(req.ID, map[string]any{
				"contents": map[string]any{"kind": "markdown", "value": "```nsr\n" + decl + "\n```"},
				"range": map[string]any{
					"start": map[string]any{"line": p.Position.Line, "character": p.Position.Character},
					"end":   map[string]any{"line": p.Position.Line, "character": p.Position.Character + len(word)},
				},
			})
		}
	case "textDocument/documentSymbol":
		var p struct {
			TextDocument struct {
				URI string `json:"uri"`
			} `json:"textDocument"`
		}
		if json.Unmarshal(req.Params, &p) == nil {
			path := uriPath(p.TextDocument.URI)
			text := s.documentText(p.TextDocument.URI, path)
			// 用缓冲区内容建索引：未保存的新文件也要有符号列表。
			tmpIdx := &projectIndex{Root: filepath.Dir(path)}
			tmpIdx.addFile(path, text)
			idx := tmpIdx
			out := make([]map[string]any, 0, len(idx.Symbols))
			for i := range idx.Symbols {
				sym := idx.Symbols[i]
				if !samePath(sym.File, path) {
					continue
				}
				pos := map[string]any{"line": sym.Line - 1, "character": sym.Col - 1}
				end := map[string]any{"line": sym.Line - 1, "character": sym.Col - 1 + len(sym.Name)}
				r := map[string]any{"start": pos, "end": end}
				out = append(out, map[string]any{
					"name": sym.Name, "kind": sym.Kind, "range": r, "selectionRange": r,
				})
			}
			s.reply(req.ID, out)
		}
	case "textDocument/didClose":
		var p struct {
			TextDocument struct {
				URI string `json:"uri"`
			} `json:"textDocument"`
		}
		if json.Unmarshal(req.Params, &p) == nil {
			s.mu.Lock()
			s.diagSeq[p.TextDocument.URI]++
			s.mu.Unlock()
			delete(s.docs, p.TextDocument.URI)
			s.notify("textDocument/publishDiagnostics", map[string]any{
				"uri":         p.TextDocument.URI,
				"diagnostics": []any{},
			})
		}
	}
	return false
}

func (s *server) indexFor(path string) *projectIndex {
	root := findProjectRoot(path)
	if idx, ok := s.indexes[root]; ok {
		return idx
	}
	idx := buildProjectIndex(root)
	s.indexes[root] = idx
	return idx
}

// dirIndex 为任意包目录（标准库/依赖/内部包）建立并缓存索引。
func (s *server) dirIndex(dir string) *projectIndex {
	if idx, ok := s.indexes[dir]; ok {
		return idx
	}
	idx := buildProjectIndex(dir)
	s.indexes[dir] = idx
	return idx
}

// typeIndexFor 返回项目/包的类型索引（结构体字段、impl 方法、函数签名）。
func (s *server) typeIndexFor(dir string) *projectTypes {
	if pt, ok := s.types[dir]; ok {
		return pt
	}
	pt := buildTypeIndex(dir)
	// 语义声明事实优先：字段/方法/函数签名使用编译器解析后的类型；
	// AST 索引提供声明位置与事实未覆盖（如语法错误）时的回退。
	s.mu.Lock()
	facts := s.declFacts
	s.mu.Unlock()
	if facts != nil {
		applyDeclFacts(pt, facts, dir)
	}
	s.types[dir] = pt
	return pt
}

func (s *server) documentText(uri, path string) string {
	if t, ok := s.docs[uri]; ok {
		return t
	}
	if path != "" {
		if b, err := os.ReadFile(path); err == nil {
			return string(b)
		}
	}
	return ""
}

func (s *server) invalidateIndex(path string) {
	if path != "" {
		root := findProjectRoot(path)
		delete(s.indexes, root)
		delete(s.types, root)
	}
}

// scheduleDiagnostics 异步 + 防抖地计算诊断。每次调用递增序号；
// 计算完成后若已有更新的编辑（序号变化）则丢弃结果，避免旧诊断覆盖新状态。
func (s *server) scheduleDiagnostics(uri, text string, project bool) {
	s.mu.Lock()
	s.diagSeq[uri]++
	seq := s.diagSeq[uri]
	s.mu.Unlock()
	go func() {
		time.Sleep(150 * time.Millisecond)
		diags := diagnose(uri, text)
		if project {
			s.execMu.Lock()
			diags = append(diags, s.projectDiagnostics(uri)...)
			s.execMu.Unlock()
		}
		s.mu.Lock()
		current := s.diagSeq[uri]
		s.mu.Unlock()
		if current != seq {
			return
		}
		s.notify("textDocument/publishDiagnostics", map[string]any{
			"uri":         uri,
			"diagnostics": diags,
		})
	}()
}

func (s *server) publish(uri, text string, project bool) {
	diags := diagnose(uri, text)
	if project {
		diags = append(diags, s.projectDiagnostics(uri)...)
	}
	s.notify("textDocument/publishDiagnostics", map[string]any{
		"uri":         uri,
		"diagnostics": diags,
	})
}

// diagnose 只跑词法 + 语法层；位置转为 LSP 的 0-based line/character。
func diagnose(uri, text string) []map[string]any {
	var ds *core.Diagnostics
	func() {
		defer func() { _ = recover() }() // 语言服务器不能因单文件崩溃退出
		tokens := lexer.Tokenize(text, uri)
		_, ds = parser.Parse(tokens, uri)
	}()
	out := []map[string]any{}
	if ds == nil {
		return out
	}
	for _, d := range ds.All() {
		out = append(out, lspDiagnostic(d))
	}
	return out
}

// projectDiagnostics 对 URI 所属项目跑语义分析，只保留该文件的诊断。
// 失败（无项目/加载失败）时静默返回空——语法诊断已由 diagnose 给出。
func (s *server) projectDiagnostics(uri string) []map[string]any {
	path := uriPath(uri)
	if path == "" {
		return nil
	}
	start := filepath.Dir(path)
	var diags []core.Diagnostic
	var facts map[core.SourcePos]string
	var decls *semantic.DeclFacts
	func() {
		defer func() { _ = recover() }()
		diags, facts, decls, _ = build.DiagnoseProjectFacts(start, build.Options{})
	}()
	if len(facts) > 0 {
		s.mu.Lock()
		for pos, typ := range facts {
			s.facts[factKey(pos.File, pos.Line, pos.Column)] = typ
		}
		s.declFacts = decls
		s.mu.Unlock()
	}
	out := []map[string]any{}
	for _, d := range diags {
		if d.Pos.File == "" || !samePath(d.Pos.File, path) {
			continue
		}
		out = append(out, lspDiagnostic(d))
	}
	return out
}

func lspDiagnostic(d core.Diagnostic) map[string]any {
	line := d.Pos.Line
	col := d.Pos.Column
	if line < 1 {
		line = 1
	}
	if col < 1 {
		col = 1
	}
	sev := 1
	if d.Severity == core.SevWarning || d.Severity == core.SevInfo || d.Severity == core.SevHint {
		sev = 2
	}
	return map[string]any{
		"range": map[string]any{
			"start": map[string]any{"line": line - 1, "character": col - 1},
			"end":   map[string]any{"line": line - 1, "character": col},
		},
		"severity": sev,
		"source":   "nsoar",
		"message":  d.Message,
	}
}

// uriPath 把 file:// URI 转成本地路径（Windows 去掉前导 /）。
func uriPath(uri string) string {
	u, err := url.Parse(uri)
	if err != nil || u.Scheme != "file" {
		return ""
	}
	p := u.Path
	if len(p) >= 3 && p[0] == '/' && p[2] == ':' {
		p = p[1:]
	}
	return filepath.FromSlash(p)
}

func samePath(a, b string) bool {
	aa, err1 := filepath.Abs(a)
	bb, err2 := filepath.Abs(b)
	if err1 != nil || err2 != nil {
		return a == b
	}
	return strings.EqualFold(filepath.Clean(aa), filepath.Clean(bb))
}

type renameParams struct {
	TextDocument struct {
		URI string `json:"uri"`
	} `json:"textDocument"`
	Position struct {
		Line      int `json:"line"`
		Character int `json:"character"`
	} `json:"position"`
	NewName string `json:"newName"`
}

// typeFact 读取语义分析导出的表达式类型（文件, 1-based 行列）。
// 首次查询时若尚无事实（诊断异步未回来），同步补算一次，避免补全抢跑。
func (s *server) typeFact(file string, line, col int) string {
	if t := s.lookupFact(file, line, col); t != "" {
		return t
	}
	s.ensureFacts(file)
	return s.lookupFact(file, line, col)
}

func (s *server) lookupFact(file string, line, col int) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.facts[factKey(file, line, col)]
}

func (s *server) ensureFacts(path string) {
	if path == "" {
		return
	}
	s.mu.Lock()
	// 同项目已有任意事实时认为已计算；新文件保存后会经 invalidateIndex 清空。
	prefix := filepath.Clean(findProjectRoot(path)) + "|"
	has := false
	for k := range s.facts {
		if strings.HasPrefix(k, prefix) {
			has = true
			break
		}
	}
	s.mu.Unlock()
	if has {
		return
	}
	s.execMu.Lock()
	defer s.execMu.Unlock()
	var facts map[core.SourcePos]string
	var decls *semantic.DeclFacts
	func() {
		defer func() { _ = recover() }()
		_, facts, decls, _ = build.DiagnoseProjectFacts(findProjectRoot(path), build.Options{})
	}()
	s.mu.Lock()
	for pos, typ := range facts {
		s.facts[factKey(pos.File, pos.Line, pos.Column)] = typ
	}
	s.declFacts = decls
	s.mu.Unlock()
}
