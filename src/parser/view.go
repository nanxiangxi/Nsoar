package parser

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"Nsoar/core"
	"Nsoar/lexer"
)

// ============================================================================
// view! { ... } —— JSX 风格视图语法的解析与展开（soar GUI v3 设计）
//
// 语法（见 docs/开发流程/GUI/02-GUI语法与样式设计.md）：
//
//	view! {
//	    <window title="Counter" width={480} height={320}>
//	        <div class="root">
//	            <label>Count: {fmt.ToString(state.count)}</label>
//	            <button class="primary" on_click={Msg.Inc}>+1</button>
//	        </div>
//	    </window>
//	}
//
// 展开策略：解析期直接生成普通 AST 表达式（不新增 AST 节点、不改语义/NIR）：
//
//	soar.View<M> { nodes: [ soar.Node<M> { tag: "window", ... children: [...] } ] }
//
// 函数返回类型决定 M（`→ soar.View<Msg>` / `soar.Node<Msg>` 的尖括号内容），
// 因此 view! 只能出现在这类函数的函数体里。
// ============================================================================

// viewAttr view! 元素属性
type viewAttr struct {
	name      string
	value     Expr   // 表达式值（name={expr}）
	strVal    string // 字符串字面量原文（name="str"）
	isStr     bool
	shorthand bool // 布尔属性简写（disabled）
	pos       core.SourcePos
}

// viewChild view! 子节点：元素 / 文本 / 插值表达式
type viewChild struct {
	pos  core.SourcePos
	elem *viewElem
	expr Expr   // 插值 {expr}
	text string // 字面文本

	// 控制流：`{ if cond { …子节点… } else { … } }` 与 `{ for x in xs { … } }`。
	// 两者都在**解析期**展开为值位置 if 表达式（y> 节点数组），见
	// buildViewIf / buildViewFor —— 不新增 AST 节点、不改语义/NIR。
	//   ctlKind: ""|"if"|"for"
	ctlKind   string
	ctlCond   Expr        // if 条件
	ctlVar    *Identifier // for 的（索引）变量 1
	ctlVar2   *Identifier // for 的（元素）变量 2（`for i, x in …`）
	ctlIter   Expr        // for 的遍历源
	thenKids  []viewChild // then 分支 / for 体的子节点
	elseKids  []viewChild // else 分支（if 才有）
	ctlPos    core.SourcePos
}

// viewElem view! 元素
type viewElem struct {
	pos      core.SourcePos
	name     string
	attrs    []viewAttr
	children []viewChild
}

// viewReturnTypeParam 从函数返回类型里取 view! 展开所需的 (消息类型 M, 根种类)。
//
//	soar.View<Msg> → ("Msg", "View")
//	soar.Node<Msg> → ("Msg", "Node")
func viewReturnTypeParam(returns []*Identifier) (msg, kind string) {
	if len(returns) != 1 || returns[0] == nil {
		return "", ""
	}
	v := strings.TrimSpace(returns[0].Value)
	lt := strings.Index(v, "<")
	if lt < 0 || !strings.HasSuffix(v, ">") {
		return "", ""
	}
	base := strings.TrimSpace(v[:lt])
	if i := strings.LastIndex(base, "."); i >= 0 {
		base = base[i+1:]
	}
	inner := strings.TrimSpace(v[lt+1 : len(v)-1])
	if base != "View" && base != "Node" {
		return "", ""
	}
	if inner == "" || strings.Contains(inner, ",") {
		return "", ""
	}
	return inner, base
}

// parseViewExpr 解析 `view! { ... }`（调用时 curToken 为 '{'）。
func (p *Parser) parseViewExpr(pos core.SourcePos) Expr {
	msg := p.viewMsgType
	kind := p.viewKind
	if msg == "" {
		p.diags.Error(pos, "view! 只能用在返回 soar.View<T> 或 soar.Node<T> 的函数体里")
		msg = "i64"
		kind = "View"
	}
	openPos := p.curToken.Pos
	if !p.curIs(lexer.LBRACE) {
		p.diags.Error(p.curToken.Pos, "view! 后期望 '{'，得到 %s", tokenTypeName(p.curToken.Type))
		return p.viewStrLit(pos, "")
	}
	p.nextToken()
	nodes := p.parseViewNodes()
	if p.curIs(lexer.RBRACE) {
		p.nextToken()
	} else {
		p.missingClose(openPos, "view!", "}")
	}

	if kind == "Node" {
		if len(nodes) == 1 && nodes[0].elem != nil {
			return p.buildViewElem(nodes[0].elem, msg)
		}
		// 多根/零根：包成 fragment
		children := p.buildViewChildren(nodes, msg)
		return p.viewStructLit(pos, "soar.Node<"+msg+">", map[string]Expr{
			"tag":      p.viewStrLit(pos, "#frag"),
			"children": children,
		})
	}
	// View<M>：根节点数组
	children := p.buildViewChildren(nodes, msg)
	return p.viewStructLit(pos, "soar.View<"+msg+">", map[string]Expr{
		"nodes": children,
	})
}

// parseViewNodes 解析 view! 内部的节点序列，直到 '}' 或 "</"。
func (p *Parser) parseViewNodes() []viewChild {
	var out []viewChild
	for !p.curIs(lexer.RBRACE) && !p.curIs(lexer.EOF) {
		if p.curIs(lexer.LT) {
			// 结束标签 </x> 留给调用方（parseViewElem 的子节点循环会停在这里）
			if p.peekIs(lexer.SLASH) {
				break
			}
			e := p.parseViewElem()
			if e != nil {
				out = append(out, viewChild{elem: e})
			}
			continue
		}
		if p.curIs(lexer.LBRACE) {
			p.nextToken()
			// 控制流：`{ if … }` / `{ for … }`（设计文档 02-GUI语法与样式设计 §1）
			if p.curIs(lexer.IF) {
				c := p.parseViewIf()
				if c != nil {
					out = append(out, *c)
				}
				continue
			}
			if p.curIs(lexer.FOR) {
				c := p.parseViewFor()
				if c != nil {
					out = append(out, *c)
				}
				continue
			}
			expr := p.parseExpr(LOWEST)
			if p.curIs(lexer.RBRACE) {
				p.nextToken()
			} else {
				p.diags.Error(p.curToken.Pos, "view! 插值缺少 '}'，得到 %s", tokenTypeName(p.curToken.Type))
				// 防御：不前进时强制推进
				if !p.curIs(lexer.EOF) {
					p.nextToken()
				}
			}
			if expr != nil {
				p.checkViewExpr(expr)
				out = append(out, viewChild{pos: expr.GetPos(), expr: expr})
			}
			continue
		}
		// 文本段
		txt := p.parseViewTextRun()
		if strings.TrimSpace(txt) != "" {
			out = append(out, viewChild{pos: p.prevToken.Pos, text: txt})
		}
	}
	return out
}

// parseViewIf 解析 view! 里的 `{ if cond { …子节点… } [else { … }] }`。
//
// 调用时 curToken 是 `if`（外层 `{` 已消费）。返回 viewChild{ctlKind:"if"}；
// 展开在 buildViewChildren → viewPushStmts 里做（解析期生成普通 AST 语句）。
// 支持 `else if` 链：else-if 的递归不消费外层 `}`（parseViewIfChain），只有
// 最外层这一次调用消费 `}`。
func (p *Parser) parseViewIf() *viewChild {
	c := p.parseViewIfChain()
	// 外层 `}` 收尾（只有最外层消费；else-if 递归走 parseViewIfChain 不消费）
	if p.curIs(lexer.RBRACE) {
		p.nextToken()
	} else {
		p.diags.Error(p.curToken.Pos, "view! 的 if 控制流缺少 '}'")
	}
	return c
}

// parseViewIfChain 解析 if 本体 + 可选 else（else-if 递归；**不**消费外层 `}`）。
func (p *Parser) parseViewIfChain() *viewChild {
	ifPos := p.curToken.Pos
	p.nextToken() // 跳过 if
	cond := p.parseExpr(LOWEST)
	var thenKids, elseKids []viewChild
	if p.curIs(lexer.LBRACE) {
		p.nextToken() // 跳过 {
		thenKids = p.parseViewNodes()
		if p.curIs(lexer.RBRACE) {
			p.nextToken()
		} else {
			p.diags.Error(p.curToken.Pos, "view! if 分支缺少 '}'")
		}
	} else {
		p.diags.Error(p.curToken.Pos, "view! 的 if 后期望 '{'，得到 %s", tokenTypeName(p.curToken.Type))
	}
	if p.curIs(lexer.ELSE) {
		p.nextToken() // 跳过 else
		if p.curIs(lexer.IF) {
			// else if → 递归成嵌套的 view if 控制流子节点
			c := p.parseViewIfChain()
			if c != nil {
				elseKids = []viewChild{*c}
			}
		} else if p.curIs(lexer.LBRACE) {
			p.nextToken()
			elseKids = p.parseViewNodes()
			if p.curIs(lexer.RBRACE) {
				p.nextToken()
			} else {
				p.diags.Error(p.curToken.Pos, "view! else 分支缺少 '}'")
			}
		} else {
			p.diags.Error(p.curToken.Pos, "view! 的 else 后期望 '{'，得到 %s", tokenTypeName(p.curToken.Type))
		}
	}
	return &viewChild{
		pos:      ifPos,
		ctlKind:  "if",
		ctlCond:  cond,
		thenKids: thenKids,
		elseKids: elseKids,
		ctlPos:   ifPos,
	}
}

// parseViewFor 解析 view! 里的 `{ for x in xs { …子节点… } }`
//（也支持 `for i, x in xs`）。调用时 curToken 是 `for`。
func (p *Parser) parseViewFor() *viewChild {
	forPos := p.curToken.Pos
	p.nextToken() // 跳过 for

	isBindingName := func() bool {
		return p.curIs(lexer.IDENT) || p.curIs(lexer.UNDERSCORE)
	}
	parseBindingName := func() *Identifier {
		if p.curIs(lexer.UNDERSCORE) {
			id := &Identifier{nodeBase: nodeBase{ID: p.idGen.Next(), Pos: p.curToken.Pos}, Value: "_"}
			p.nextToken()
			return id
		}
		return p.parseIdentifierName()
	}

	var v1, v2 *Identifier
	if !isBindingName() {
		p.diags.Error(p.curToken.Pos, "view! 的 for 期望绑定变量，得到 %s", tokenTypeName(p.curToken.Type))
		return nil
	}
	v1 = parseBindingName()
	if p.curIs(lexer.COMMA) {
		p.nextToken()
		v2 = parseBindingName()
	}
	if !p.curIs(lexer.IN) {
		p.diags.Error(p.curToken.Pos, "view! 的 for 只支持 for-in（`for x in xs`）")
		return nil
	}
	p.nextToken() // 跳过 in
	iter := p.parseForIterExpr()
	var body []viewChild
	if p.curIs(lexer.LBRACE) {
		p.nextToken()
		body = p.parseViewNodes()
		if p.curIs(lexer.RBRACE) {
			p.nextToken()
		} else {
			p.diags.Error(p.curToken.Pos, "view! for 体缺少 '}'")
		}
	} else {
		p.diags.Error(p.curToken.Pos, "view! 的 for 后期望 '{'，得到 %s", tokenTypeName(p.curToken.Type))
	}
	if p.curIs(lexer.RBRACE) {
		p.nextToken()
	} else {
		p.diags.Error(p.curToken.Pos, "view! 的 for 控制流缺少 '}'")
	}
	return &viewChild{
		pos:      forPos,
		ctlKind:  "for",
		ctlVar:   v1,
		ctlVar2:  v2,
		ctlIter:  iter,
		thenKids: body,
		ctlPos:   forPos,
	}
}

// parseViewTextRun 收集一段字面文本（直到 '<' / '{' / '}' / EOF）。
// 用 token 的行列号还原原始空格。
func (p *Parser) parseViewTextRun() string {
	var sb strings.Builder
	prevLine, prevEndCol := 0, 0
	for !p.curIs(lexer.LT) && !p.curIs(lexer.LBRACE) && !p.curIs(lexer.RBRACE) && !p.curIs(lexer.EOF) {
		tok := p.curToken
		if sb.Len() > 0 {
			if tok.Pos.Line == prevLine {
				if gap := tok.Pos.Column - prevEndCol; gap > 0 {
					sb.WriteString(strings.Repeat(" ", gap))
				}
			} else {
				sb.WriteString("\n")
			}
		}
		sb.WriteString(tok.Literal)
		prevLine = tok.Pos.Line
		prevEndCol = tok.Pos.Column + utf8.RuneCountInString(tok.Literal)
		p.nextToken()
	}
	if sb.Len() > 0 && prevLine != 0 && p.curToken.Pos.Line == prevLine {
		// 文本末尾到 '<' / '{' 之间的空白（如 "Count: " 的尾随空格）
		if gap := p.curToken.Pos.Column - prevEndCol; gap > 0 &&
			(p.curIs(lexer.LBRACE) || p.curIs(lexer.LT)) {
			sb.WriteString(strings.Repeat(" ", gap))
		}
	}
	return sb.String()
}

// parseViewElem 解析一个元素：<tag attr=...>children</tag> 或 <tag .../>
// viewNameToken view! 里的「名字」可以是标识符、类型关键字或**任何关键字**：
// 标签名与属性名在 view! 内自成一格（`<switch>` / `<match>` / `<select>`
// 这类 HTML 标签名与 Nsoar 关键字必然撞名 —— `switch` 是 switch 语句关键字）。
// 语法上无歧义：`<` 之后只能接标签名、标签之后只能接属性名，所以关键字在
// 这两个位置按「名字」读（Literal 就是原词）。**只在 view! 内部**放宽，
// 别的语法位置（表达式/类型/语句）关键字仍是关键字。
func (p *Parser) viewNameToken() bool {
	t := p.curToken.Type
	if t == lexer.IDENT || t.IsTypeKeyword() {
		return true
	}
	return t >= lexer.PACKAGE && t <= lexer.KW_FALSE
}

func (p *Parser) parseViewElem() *viewElem {
	openPos := p.curToken.Pos
	p.nextToken() // 跳过 '<'
	name := ""
	if p.viewNameToken() {
		name = p.curToken.Literal
		p.nextToken()
	} else {
		p.diags.Error(p.curToken.Pos, "view! 标签名期望标识符，得到 %s", tokenTypeName(p.curToken.Type))
		// 跳过直到 '>'
		for !p.curIs(lexer.GT) && !p.curIs(lexer.EOF) {
			p.nextToken()
		}
		if p.curIs(lexer.GT) {
			p.nextToken()
		}
		return nil
	}
	// 限定名（组件 <soar.Button>）
	for p.curIs(lexer.DOT) {
		p.nextToken()
		if p.viewNameToken() {
			name += "." + p.curToken.Literal
			p.nextToken()
		}
	}
	e := &viewElem{pos: openPos, name: name}

	// 属性
	for {
		if p.curIs(lexer.GT) || p.curIs(lexer.SLASH) || p.curIs(lexer.EOF) {
			break
		}
		if p.curIs(lexer.RBRACE) {
			break
		}
		if !p.viewNameToken() {
			p.diags.Error(p.curToken.Pos, "view! 属性名期望标识符，得到 %s", tokenTypeName(p.curToken.Type))
			p.nextToken()
			continue
		}
		a := viewAttr{name: p.curToken.Literal, pos: p.curToken.Pos}
		p.nextToken()
		if p.curIs(lexer.ASSIGN) {
			p.nextToken()
			switch {
			case p.curIs(lexer.STRING_LIT):
				a.strVal = p.curToken.Literal
				a.isStr = true
				p.nextToken()
			case p.curIs(lexer.LBRACE):
				p.nextToken()
				a.value = p.parseExpr(LOWEST)
				if a.value != nil {
					p.checkViewExpr(a.value)
				}
				if p.curIs(lexer.RBRACE) {
					p.nextToken()
				} else {
					p.diags.Error(p.curToken.Pos, "view! 属性值缺少 '}'，得到 %s", tokenTypeName(p.curToken.Type))
				}
			default:
				// 裸数值/标识符（如 width=480）
				a.value = p.parseExpr(LOWEST)
			}
		} else {
			a.shorthand = true
		}
		e.attrs = append(e.attrs, a)
	}

	selfClose := false
	if p.curIs(lexer.SLASH) {
		selfClose = true
		p.nextToken()
	}
	if p.curIs(lexer.GT) {
		p.nextToken()
	} else {
		p.diags.Error(p.curToken.Pos, "view! 标签 <%s> 缺少 '>'，得到 %s", name, tokenTypeName(p.curToken.Type))
		return e
	}
	if selfClose {
		return e
	}

	// 子节点
	e.children = p.parseViewNodes()
	// 结束标签 </name>
	if p.curIs(lexer.LT) && p.peekIs(lexer.SLASH) {
		p.nextToken() // '<'
		p.nextToken() // '/'
		closeName := ""
		if p.viewNameToken() {
			closeName = p.curToken.Literal
			p.nextToken()
			for p.curIs(lexer.DOT) {
				p.nextToken()
				if p.viewNameToken() {
					closeName += "." + p.curToken.Literal
					p.nextToken()
				}
			}
		}
		if closeName != "" && closeName != name {
			p.diags.Error(p.curToken.Pos, "view! 结束标签 </%s> 与 <%s> 不匹配", closeName, name)
		}
		if p.curIs(lexer.GT) {
			p.nextToken()
		} else {
			p.diags.Error(p.curToken.Pos, "view! 结束标签 </%s> 缺少 '>'", name)
		}
	} else {
		p.diags.Error(openPos, "view! 标签 <%s> 缺少结束标签 </%s>", name, name)
	}
	return e
}

// buildViewChildren 把子节点序列展开为 []Node<M> 数组字面量。
// 相邻的文本 / 字符串插值合并为一个文本节点（tag="#text", text=拼接表达式）。
//
// 遇到控制流子节点（`{ if … }` / `{ for … }`）时，整个列表改成一个「分段拼接」的
// 值位置 if 表达式（toNodeArray）：普通节点按原样进数组字面量、控制流片段
// 展开成 if/for 的 y> 数组，再用 Nsoar 的数组拼接把分段接起来。
// buildViewChildren 把子节点序列展开为 []Node<M> 数组字面量。
// 相邻的文本 / 字符串插值合并为一个文本节点（tag="#text", text=拼接表达式）。
//
// 含控制流子节点（`{ if … }` / `{ for … }`）时不用数组字面量，而是展开成
// 一段「收集器」表达式（语句级的 if/for + push，最后 y> 收集器）：
//
//	if true {
//	    val mut __vp []Node<M> = []
//	    __vp.push(<静态节点>)
//	    if cond { __vp.push(<…>) } else { __vp.push(<…>) }
//	    for it in xs { __vp.push(<…>) }
//	    y> __vp
//	} else {
//	    y> []Node<M>{}
//	}
//
// 为什么不用「各段数组 + 拼接」：`JoinNodes<M>([字面量], …)` 会被严格持久化
// 判成「字面量数组的归宿证不出（存进调用返回值）」→ 编译拒绝；而收集器
// 是一个局部 mut 数组，整段归属清楚，S8 通过（实测）。
// 外层 if true 只是拿到一个「块表达式」的载体（语言没有独立块表达式）。
func (p *Parser) buildViewChildren(children []viewChild, msg string) Expr {
	hasCtl := false
	for _, c := range children {
		if c.ctlKind != "" {
			hasCtl = true
			break
		}
	}
	if !hasCtl {
		return p.viewPlainNodeArray(children, msg)
	}
	pos := p.curToken.Pos
	for _, c := range children {
		if c.ctlKind != "" {
			pos = c.ctlPos
			break
		}
	}
	varName := "__vp" + strconv.Itoa(int(p.idGen.Next()))
	nodeType := "soar.Node<" + msg + ">"
	arrHint := &Identifier{nodeBase: nodeBase{ID: p.idGen.Next(), Pos: pos}, Value: "[]" + nodeType}
	// val mut __vp []Node<M> = []
	valStmt := &ValStmt{
		nodeBase: nodeBase{ID: p.idGen.Next(), Pos: pos},
		Names:    []*Identifier{{nodeBase: nodeBase{ID: p.idGen.Next(), Pos: pos}, Value: varName}},
		Types:    []*Identifier{arrHint},
		Values: []Expr{&ArrayLit{
			nodeBase: nodeBase{ID: p.idGen.Next(), Pos: pos},
			TypeHint: &Identifier{nodeBase: nodeBase{ID: p.idGen.Next(), Pos: pos}, Value: nodeType},
		}},
		IsMut: true,
	}
	stmts := append([]Stmt{valStmt}, p.viewPushStmts(children, msg, varName, pos)...)
	stmts = append(stmts, &ExprStmt{
		nodeBase: nodeBase{ID: p.idGen.Next(), Pos: pos},
		Expr: &YieldExpr{
			nodeBase: nodeBase{ID: p.idGen.Next(), Pos: pos},
			Value:    &Identifier{nodeBase: nodeBase{ID: p.idGen.Next(), Pos: pos}, Value: varName},
		},
	})
	return &IfStmt{
		nodeBase:    nodeBase{ID: p.idGen.Next(), Pos: pos},
		Condition:   &BoolLit{nodeBase: nodeBase{ID: p.idGen.Next(), Pos: pos}, Value: true},
		Consequence: &BlockStmt{nodeBase: nodeBase{ID: p.idGen.Next(), Pos: pos}, Stmts: stmts},
		Alternative: &BlockStmt{
			nodeBase: nodeBase{ID: p.idGen.Next(), Pos: pos},
			Stmts: []Stmt{
				&ExprStmt{nodeBase: nodeBase{ID: p.idGen.Next(), Pos: pos},
					Expr: &YieldExpr{nodeBase: nodeBase{ID: p.idGen.Next(), Pos: pos},
						Value: p.viewEmptyNodeArray(pos, msg)}},
			},
		},
	}
}

// viewPushStmts 把子节点序列翻译成「往 __vp 里 push 节点」的语句列表。
//
//   - 静态节点（元素 / 文本 / 插值）→ `__vp.push(<Node<M> 字面量>)`
//   - `{ if cond { A } else { B } }` → 语句级 if，两个分支递归 push 语句
//   - `{ for x in xs { A } }`          → 语句级 for-in，体内递归 push 语句
//
// 相邻文本/插值合并成单个 #text 节点的规则与 viewPlainNodeArray 一致。
func (p *Parser) viewPushStmts(children []viewChild, msg string, varName string, pos core.SourcePos) []Stmt {
	var out []Stmt
	pushExpr := func(e Expr) {
		if e == nil {
			return
		}
		out = append(out, &ExprStmt{
			nodeBase: nodeBase{ID: p.idGen.Next(), Pos: e.GetPos()},
			Expr: &CallExpr{
				nodeBase: nodeBase{ID: p.idGen.Next(), Pos: e.GetPos()},
				Func: &InfixExpr{
					nodeBase: nodeBase{ID: p.idGen.Next(), Pos: e.GetPos()},
					Left:     &Identifier{nodeBase: nodeBase{ID: p.idGen.Next(), Pos: e.GetPos()}, Value: varName},
					Operator: ".",
					Right:    &Identifier{nodeBase: nodeBase{ID: p.idGen.Next(), Pos: e.GetPos()}, Value: "push"},
				},
				Args: []Expr{e},
			},
		})
	}
	i := 0
	for i < len(children) {
		c := children[i]
		if c.ctlKind == "if" {
			cond := c.ctlCond
			thenBlock := &BlockStmt{
				nodeBase: nodeBase{ID: p.idGen.Next(), Pos: c.ctlPos},
				Stmts:    p.viewPushStmts(c.thenKids, msg, varName, c.ctlPos),
			}
			var alt Stmt
			if len(c.elseKids) > 0 {
				alt = &BlockStmt{
					nodeBase: nodeBase{ID: p.idGen.Next(), Pos: c.ctlPos},
					Stmts:    p.viewPushStmts(c.elseKids, msg, varName, c.ctlPos),
				}
			}
			out = append(out, &IfStmt{
				nodeBase:    nodeBase{ID: p.idGen.Next(), Pos: c.ctlPos},
				Condition:   cond,
				Consequence: thenBlock,
				Alternative: alt,
			})
			i++
			continue
		}
		if c.ctlKind == "for" {
			loop := &ForStmt{
				nodeBase: nodeBase{ID: p.idGen.Next(), Pos: c.ctlPos},
				IterExpr: c.ctlIter,
				Body: &BlockStmt{
					nodeBase: nodeBase{ID: p.idGen.Next(), Pos: c.ctlPos},
					Stmts:    p.viewPushStmts(c.thenKids, msg, varName, c.ctlPos),
				},
			}
			if c.ctlVar2 != nil {
				loop.IndexVar = c.ctlVar
				loop.IterVar = c.ctlVar2
			} else {
				loop.IterVar = c.ctlVar
			}
			out = append(out, loop)
			i++
			continue
		}
		if c.elem != nil {
			pushExpr(p.buildViewElem(c.elem, msg))
			i++
			continue
		}
		// 合并连续文本/插值为一个 #text 节点
		var parts []Expr
		for i < len(children) && children[i].ctlKind == "" && children[i].elem == nil {
			if children[i].expr != nil {
				parts = append(parts, children[i].expr)
			} else if children[i].text != "" {
				parts = append(parts, p.viewStrLit(children[i].pos, children[i].text))
			}
			i++
		}
		if len(parts) == 0 {
			continue
		}
		textExpr := parts[0]
		for _, r := range parts[1:] {
			textExpr = &InfixExpr{
				nodeBase: nodeBase{ID: p.idGen.Next(), Pos: textExpr.GetPos()},
				Left:     textExpr,
				Operator: "+",
				Right:    r,
			}
		}
		pushExpr(p.viewStructLit(textExpr.GetPos(), "soar.Node<"+msg+">", map[string]Expr{
			"tag":  p.viewStrLit(textExpr.GetPos(), "#text"),
			"text": textExpr,
		}))
	}
	return out
}

// viewPlainNodeArray 把（无控制流的）子节点序列展开成 []Node<M> 数组字面量。
func (p *Parser) viewPlainNodeArray(children []viewChild, msg string) Expr {
	var elems []Expr
	i := 0
	for i < len(children) {
		c := children[i]
		if c.elem != nil {
			elems = append(elems, p.buildViewElem(c.elem, msg))
			i++
			continue
		}
		// 合并连续文本/插值
		var parts []Expr
		for i < len(children) && children[i].elem == nil {
			if children[i].expr != nil {
				parts = append(parts, children[i].expr)
			} else if children[i].text != "" {
				parts = append(parts, p.viewStrLit(children[i].pos, children[i].text))
			}
			i++
		}
		if len(parts) == 0 {
			continue
		}
		textExpr := parts[0]
		for _, r := range parts[1:] {
			textExpr = &InfixExpr{
				nodeBase: nodeBase{ID: p.idGen.Next(), Pos: textExpr.GetPos()},
				Left:     textExpr,
				Operator: "+",
				Right:    r,
			}
		}
		elems = append(elems, p.viewStructLit(textExpr.GetPos(), "soar.Node<"+msg+">", map[string]Expr{
			"tag":  p.viewStrLit(textExpr.GetPos(), "#text"),
			"text": textExpr,
		}))
	}
	return &ArrayLit{nodeBase: nodeBase{ID: p.idGen.Next(), Pos: p.curToken.Pos}, Elems: elems}
}

// viewEmptyNodeArray 生成一个空的 []Node<M> 数组字面量（`[]Node<M>{}`）。
func (p *Parser) viewEmptyNodeArray(pos core.SourcePos, msg string) Expr {
	return &ArrayLit{
		nodeBase: nodeBase{ID: p.idGen.Next(), Pos: pos},
		TypeHint: &Identifier{nodeBase: nodeBase{ID: p.idGen.Next(), Pos: pos}, Value: "soar.Node<" + msg + ">"},
	}
}

func (p *Parser) buildViewElem(e *viewElem, msg string) Expr {
	if isComponentTag(e.name) {
		return p.buildViewComponentCall(e, msg)
	}
	fields := map[string]Expr{
		"tag": p.viewStrLit(e.pos, e.name),
	}
	for _, a := range e.attrs {
		switch a.name {
		case "id":
			fields["id"] = p.viewStrAttr(a)
		case "class":
			fields["cls"] = p.viewStrAttr(a)
		case "style":
			fields["style"] = p.viewStrAttr(a)
		case "title":
			fields["title"] = p.viewStrAttr(a)
		case "name":
			fields["name"] = p.viewStrAttr(a)
		case "value":
			// slider / progress 的 value 是数值（Node<M>.num i64）；其它标签
			// （input / button 的文本值）仍是字符串（Node<M>.value string）。
			if e.name == "slider" || e.name == "progress" {
				fields["num"] = p.viewIntAttr(a)
			} else {
				fields["value"] = p.viewStrAttr(a)
			}
		case "min":
			fields["min"] = p.viewIntAttr(a)
		case "max":
			fields["max"] = p.viewIntAttr(a)
		case "step":
			fields["step"] = p.viewIntAttr(a)
		case "placeholder":
			fields["placeholder"] = p.viewStrAttr(a)
		case "width":
			fields["width"] = p.viewIntAttr(a)
		case "height":
			fields["height"] = p.viewIntAttr(a)
		case "frameless":
			fields["frameless"] = p.viewBoolAttr(a)
		case "resizable":
			fields["resizable"] = p.viewBoolAttr(a)
			fields["has_resizable"] = p.viewBoolLit(a.pos, true)
		case "always_on_top":
			fields["always_on_top"] = p.viewBoolAttr(a)
		case "centered":
			fields["centered"] = p.viewBoolAttr(a)
		case "start_maximized":
			fields["start_maximized"] = p.viewBoolAttr(a)
		case "start_minimized":
			fields["start_minimized"] = p.viewBoolAttr(a)
		case "x":
			fields["x"] = p.viewIntAttr(a)
			fields["has_x"] = p.viewBoolLit(a.pos, true)
		case "y":
			fields["y"] = p.viewIntAttr(a)
			fields["has_y"] = p.viewBoolLit(a.pos, true)
		case "min_width":
			fields["min_width"] = p.viewIntAttr(a)
		case "min_height":
			fields["min_height"] = p.viewIntAttr(a)
		case "max_width":
			fields["max_width"] = p.viewIntAttr(a)
		case "max_height":
			fields["max_height"] = p.viewIntAttr(a)
		case "transparent":
			fields["transparent"] = p.viewBoolAttr(a)
		case "checked":
			fields["checked"] = p.viewBoolAttr(a)
		case "disabled":
			fields["disabled"] = p.viewBoolAttr(a)
		case "hidden":
			fields["hidden"] = p.viewBoolAttr(a)
		case "on_click":
			fields["has_click"] = p.viewBoolLit(a.pos, true)
			fields["on_click"] = p.viewExprAttr(a)
		case "on_input":
			fields["has_input"] = p.viewBoolLit(a.pos, true)
			fields["on_input"] = p.viewInputHandler(a, msg)
		case "on_change":
			// 值变化回调的载荷类型按控件种类定（设计文档 §1.3）：
			//   checkbox / switch → bool（新 checked）
			//   radio             → string（选中项的 value）
			//   slider            → i64（新数值）
			fields["has_change"] = p.viewBoolLit(a.pos, true)
			switch e.name {
			case "checkbox", "switch":
				fields["on_toggle"] = p.viewHandlerClosure(a, msg, "bool")
			case "radio":
				fields["on_radio"] = p.viewHandlerClosure(a, msg, "string")
			case "slider":
				fields["on_value"] = p.viewHandlerClosure(a, msg, "i64")
			default:
				fields["on_toggle"] = p.viewHandlerClosure(a, msg, "bool")
			}
		default:
			// 其它属性（key/role/aria-* 等）先忽略：v3 文档标为后续或可访问性
		}
	}
	if len(e.children) > 0 {
		fields["children"] = p.buildViewChildren(e.children, msg)
	}
	return p.viewStructLit(e.pos, "soar.Node<"+msg+">", fields)
}

// isComponentTag 首字母大写的标签 = 用户/官方组件函数。
func isComponentTag(name string) bool {
	if name == "" {
		return false
	}
	r, _ := utf8.DecodeRuneInString(name)
	return unicode.IsUpper(r)
}

// buildViewComponentCall `<Card title="x">...</Card>` →
//
//	Card<M>(CardProps{ title: "x" }, []Node<M>{ ...children... })
func (p *Parser) buildViewComponentCall(e *viewElem, msg string) Expr {
	props := map[string]Expr{}
	for _, a := range e.attrs {
		switch {
		case a.shorthand:
			props[a.name] = p.viewBoolLit(a.pos, true)
		case a.isStr:
			props[a.name] = p.viewStrLit(a.pos, a.strVal)
		default:
			props[a.name] = a.value
		}
	}
	propsLit := p.viewStructLit(e.pos, e.name+"Props", props)
	args := []Expr{propsLit}
	if len(e.children) > 0 {
		args = append(args, p.buildViewChildren(e.children, msg))
	}
	fn := &Identifier{nodeBase: nodeBase{ID: p.idGen.Next(), Pos: e.pos}, Value: e.name}
	return &CallExpr{nodeBase: nodeBase{ID: p.idGen.Next(), Pos: e.pos}, Func: fn, Args: args, TypeArgs: []string{msg}}
}

// viewInputHandler on_input 的值：`on_input={Msg.SetName}`（枚举构造器简写）
// 展开为闭包 `fn(__v string) : M { r> Msg.SetName(__v) }`；已经是函数值则直接用。
func (p *Parser) viewInputHandler(a viewAttr, msg string) Expr {
	return p.viewHandlerClosure(a, msg, "string")
}

// viewHandlerClosure 把「载荷构造器简写」展开成单参闭包。
// typeName 是载荷类型：`string`（on_input / on_change(radio)）、
// `bool`（on_change(checkbox/switch)）、`i64`（on_change(slider)）。
func (p *Parser) viewHandlerClosure(a viewAttr, msg string, typeName string) Expr {
	v := p.viewExprAttr(a)
	if isMsgCtorPath(v) {
		id := func(name string) *Identifier {
			return &Identifier{nodeBase: nodeBase{ID: p.idGen.Next(), Pos: a.pos}, Value: name}
		}
		call := &CallExpr{
			nodeBase: nodeBase{ID: p.idGen.Next(), Pos: a.pos},
			Func:     v,
			Args:     []Expr{id("__v")},
		}
		ret := &ReturnStmt{
			nodeBase: nodeBase{ID: p.idGen.Next(), Pos: a.pos},
			Values:   []Expr{call},
		}
		body := &BlockStmt{
			nodeBase: nodeBase{ID: p.idGen.Next(), Pos: a.pos},
			Stmts:    []Stmt{ret},
		}
		return &ClosureExpr{
			nodeBase: nodeBase{ID: p.idGen.Next(), Pos: a.pos},
			Params: []Param{{
				Name: id("__v"),
				Type: id(typeName),
			}},
			ReturnTypes: []*Identifier{{nodeBase: nodeBase{ID: p.idGen.Next(), Pos: a.pos}, Value: msg}},
			Body:        body,
		}
	}
	return v
}

// isMsgCtorPath 判断表达式是否是 `Msg.Variant` 形式的限定名（点号链，不是调用）。
func isMsgCtorPath(e Expr) bool {
	inf, ok := e.(*InfixExpr)
	if !ok || inf.Operator != "." {
		return false
	}
	_, isId := inf.Right.(*Identifier)
	return isId
}

// ---- 字面量 / 结构体字面量构造辅助 ----

func (p *Parser) viewStrLit(pos core.SourcePos, s string) Expr {
	return &StringLit{nodeBase: nodeBase{ID: p.idGen.Next(), Pos: pos}, Value: s}
}

func (p *Parser) viewBoolLit(pos core.SourcePos, b bool) Expr {
	return &BoolLit{nodeBase: nodeBase{ID: p.idGen.Next(), Pos: pos}, Value: b}
}

func (p *Parser) viewIntLit(pos core.SourcePos, v int64) Expr {
	return &IntLit{nodeBase: nodeBase{ID: p.idGen.Next(), Pos: pos}, Value: v}
}

func (p *Parser) viewExprAttr(a viewAttr) Expr {
	if a.value != nil {
		return a.value
	}
	return p.viewStrLit(a.pos, a.strVal)
}

func (p *Parser) viewStrAttr(a viewAttr) Expr {
	if a.value != nil {
		return a.value
	}
	return p.viewStrLit(a.pos, a.strVal)
}

func (p *Parser) viewIntAttr(a viewAttr) Expr {
	if a.value != nil {
		return a.value
	}
	if n, err := strconv.ParseInt(strings.TrimSpace(a.strVal), 10, 64); err == nil {
		return p.viewIntLit(a.pos, n)
	}
	return p.viewIntLit(a.pos, 0)
}

func (p *Parser) viewBoolAttr(a viewAttr) Expr {
	if a.shorthand {
		return p.viewBoolLit(a.pos, true)
	}
	if a.value != nil {
		return a.value
	}
	if strings.TrimSpace(a.strVal) == "true" {
		return p.viewBoolLit(a.pos, true)
	}
	return p.viewBoolLit(a.pos, false)
}

func (p *Parser) viewStructLit(pos core.SourcePos, typeName string, fields map[string]Expr) Expr {
	return &StructLit{
		nodeBase: nodeBase{ID: p.idGen.Next(), Pos: pos},
		Name:     &Identifier{nodeBase: nodeBase{ID: p.idGen.Next(), Pos: pos}, Value: typeName},
		Fields:   fields,
	}
}

// checkViewExpr view! 只允许**纯表达式**：不允许赋值/语句块——状态只能在 update(mut state, msg) 里改。
// 事件属性仍是 M 类型表达式（枚举构造），由语义层静态检查，不走字符串/runtime 解析。
func (p *Parser) checkViewExpr(e Expr) {
	switch x := e.(type) {
	case *AssignExpr:
		p.diags.Error(x.GetPos(), "view! 中不允许赋值：请在 update(mut state, msg) 里修改状态（视图是纯函数）")
	case *BlockExpr:
		p.diags.Error(x.GetPos(), "view! 中不允许语句块：请改为纯表达式，逻辑放进 update/辅助函数")
	}
}
