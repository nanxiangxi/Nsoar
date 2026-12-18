package parser

import (
	"math/big"
	"Nsoar/lexer"
	"strconv"
)

// parseBangArrowExpr 解析 !> 操作符（错误处理）
// 左操作数: 可能失败的表达式
// 右操作数: 块 { ... }（可选，省略则为传播形态）
func (p *Parser) parseBangArrowExpr(left Expr) Expr {
	expr := &ErrorHandlerExpr{
		nodeBase: nodeBase{ID: p.idGen.Next(), Pos: p.curToken.Pos},
		Expr:     left,
	}
	p.nextToken() // 跳过 !>

	if p.curIs(lexer.LBRACE) {
		// 处理形态: !> { handle error }
		block := p.parseBlockStmt()
		expr.Handler = &BlockExpr{
			nodeBase: nodeBase{ID: p.idGen.Next(), Pos: block.GetPos()},
			Block:    block,
		}
	}
	// 否则为传播形态: !> （无 handler）
	return expr
}

// 优先级
const (
	LOWEST      = 1
	ASSIGN_PREC = 2
	OR_PREC     = 3
	AND_PREC    = 4
	EQUALS      = 5
	LESSGREATER = 6
	BITWISE     = 7
	SUM         = 8
	PRODUCT     = 9
	PREFIX      = 10
	CALL        = 11
	INDEX       = 12
	DOT_PREC    = 13
	BANG_PREC   = 14 // !> 错误处理操作符
)

func precedence(t lexer.TokenType) int {
	switch t {
	case lexer.COLON_EQ, lexer.ASSIGN:
		return ASSIGN_PREC
	case lexer.OR:
		return OR_PREC
	case lexer.AND:
		return AND_PREC
	case lexer.EQ, lexer.NOT_EQ:
		return EQUALS
	case lexer.LT, lexer.GT, lexer.LTE, lexer.GTE:
		return LESSGREATER
	case lexer.BIT_AND, lexer.BIT_OR, lexer.BIT_XOR, lexer.BIT_CLEAR, lexer.LEFT_SHIFT, lexer.RIGHT_SHIFT:
		return BITWISE
	case lexer.PLUS, lexer.MINUS:
		return SUM
	case lexer.STAR, lexer.SLASH, lexer.MOD:
		return PRODUCT
	case lexer.LPAREN:
		return CALL
	case lexer.LBRACKET:
		return INDEX
	case lexer.DOT:
		return DOT_PREC
	case lexer.BANG_ARROW:
		return BANG_PREC
	default:
		return LOWEST
	}
}

func (p *Parser) parseExpr(prec int) Expr {
	prefix := p.prefixFns[p.curToken.Type]
	if prefix == nil {
		p.diags.Error(p.curToken.Pos, "无法解析表达式: 此处期望值或子表达式，得到 %s（%s）",
			tokenTypeName(p.curToken.Type), p.curToken.Literal)
		// 语句起始关键字不消费：保留给外层语句循环解析为下一条语句，
		// 避免上一条语句的残缺表达式吞掉整条后续语句（如 "val b := 2 +" 吞掉 "val c := 3"）
		switch p.curToken.Type {
		case lexer.VAL, lexer.FN, lexer.INTRINSIC, lexer.EXTERN, lexer.IF, lexer.FOR, lexer.SWITCH,
			lexer.RETURN, lexer.BREAK, lexer.CONTINUE, lexer.STRUCT,
			lexer.TYPE, lexer.INTERFACE, lexer.IMPL, lexer.IMPORT:
			return nil
		}
		p.nextToken()
		return nil
	}

	left := prefix()
	// prefix() 内部调用了 nextToken()，现在 curToken 是潜在的 infix 操作符
	// Pratt 解析器循环：检查当前 infix 操作符的优先级是否足够高
	for {
		if p.curIs(lexer.SEMICOLON) || p.curIs(lexer.EOF) {
			break
		}
		// for-in 遍历表达式：结尾的 '{' 是循环体，不是结构体字面量
		if p.noStructLit && p.curIs(lexer.LBRACE) {
			break
		}
		// 包/别名限定结构体字面量：`lib.Point { ... }`、`lib.Box<int> { ... }`。
		// 仅当左侧是点号限定的类型名链、且链最左标识符处于值上下文时才按字面量解析，
		// 避免把 `if lib.flag { ... }`、`for x in lib.items { ... }` 误判为字面量。
		if p.curIs(lexer.LBRACE) && !p.matchShorthand {
			if _, ok := qualifiedStructLitName(left); ok && !blockContextToken(p.chainStartPrev.Type) {
				left = p.parseStructLit(left)
				continue
			}
		}
		// 后缀挂起标记 expr!（NOT 在词法层已与 != / !> 区分）
		if p.curIs(lexer.NOT) && prec < 90 {
			node := &SuspendExpr{nodeBase: p.nb(), Value: left}
			p.nextToken() // 跳过 !
			left = node
			continue
		}
		// 下标必须与左值同处一行：'[' 出现在新行时是多行数组字面量的
		// 下一个元素（元素本身可以以 '[' 开头），不是对前一个元素取下标。
		if p.curIs(lexer.LBRACKET) && p.curToken.Pos.Line != p.prevToken.Pos.Line {
			break
		}
		if prec >= precedence(p.curToken.Type) {
			break
		}
		infix := p.infixFns[p.curToken.Type]
		if infix == nil {
			break
		}
		left = infix(left)
	}
	return left
}

// --- 前缀解析函数 ---

// parseCastExpr 解析类型转换: float(x) / int(f) / int64(f) ...
// 目标类型为数值关键字，形如 目标类型 ( 表达式 )
func (p *Parser) parseCastExpr() Expr {
	node := &CastExpr{}
	node.ID = p.idGen.Next()
	node.Pos = p.curToken.Pos
	node.Target = &Identifier{nodeBase: nodeBase{ID: p.idGen.Next(), Pos: p.curToken.Pos}, Value: p.curToken.Literal}
	p.nextToken() // 跳过类型名 → cur = (
	if !p.curIs(lexer.LPAREN) {
		p.diags.Error(p.curToken.Pos, "类型转换期望 '('，得到 %s", tokenTypeName(p.curToken.Type))
		return node
	}
	p.nextToken() // 跳过 (
	if p.curIs(lexer.RPAREN) {
		p.diags.Error(p.curToken.Pos, "类型转换期望表达式")
	} else {
		node.Value = p.parseExpr(LOWEST)
	}
	if p.curIs(lexer.RPAREN) {
		p.nextToken()
	} else {
		p.diags.Error(p.curToken.Pos, "类型转换期望 ')', 得到 %s", tokenTypeName(p.curToken.Type))
	}
	return node
}

func (p *Parser) parseIdentifier() Expr {
	node := &Identifier{nodeBase: nodeBase{ID: p.idGen.Next(), Pos: p.curToken.Pos}, Value: p.curToken.Literal}
	// 保存解析标识符之前的 token（用于判断是否在表达式上下文中）
	prevBeforeIdent := p.prevToken
	// 记录限定名链最左标识符之前的 token（`lib.Point` 的 `lib` 之前的 token）
	if prevBeforeIdent.Type != lexer.DOT {
		p.chainStartPrev = prevBeforeIdent
	}
	p.nextToken()

	// view! { ... } —— JSX 风格视图语法（解析期展开为 soar.View<M>/Node<M> 表达式）
	if node.Value == "view" && p.curIs(lexer.NOT) && p.peekIs(lexer.LBRACE) {
		p.nextToken() // 跳过 !
		return p.parseViewExpr(node.GetPos())
	}

	// 检查泛型类型参数: Result<int>
	// 只在 < 后面紧跟类型名时才解析为泛型
	parsedGenericArgs := false
	if p.curIs(lexer.LT) && p.isGenericTypeParam() {
		parsedGenericArgs = true
		p.nextToken() // 跳过 <
		args := []string{p.parseTypeName().Value}
		for p.curIs(lexer.COMMA) {
			p.nextToken()
			args = append(args, p.parseTypeName().Value)
		}
		if !p.closeGenericArgs() {
			// 扫描与实际解析发散（不应发生；防御）：不乱改标识符名
			p.diags.Error(p.curToken.Pos, "泛型参数期望 '>', 得到 %s", tokenTypeName(p.curToken.Type))
			return node
		}
		// 构建泛型名称: Result<int>
		fullName := node.Value + "<" + args[0]
		for _, a := range args[1:] {
			fullName += "," + a
		}
		fullName += ">"
		node.Value = fullName
	}

	// 检查是否是错误标签: Name::Tag
	if p.curIs(lexer.DOUBLE_COLON) {
		p.nextToken() // 跳过 ::
		tag := &Identifier{nodeBase: nodeBase{ID: p.idGen.Next(), Pos: p.curToken.Pos}, Value: p.curToken.Literal}
		p.nextToken()
		return &ErrorTagExpr{
			nodeBase:  nodeBase{ID: p.idGen.Next(), Pos: node.GetPos()},
			GroupName: node,
			TagName:   tag,
		}
	}

	// 检查是否是结构体字面量: Ident { field: val, ... }
	// 只在表达式上下文中检查，不在语句上下文中
	// 排除代码块上下文：x == y { ... } / if c { ... } 中的标识符 + { 不是结构体字面量
	// 泛型类型名后的 `{` 是结构体字面量（`Box<int> { ... }`）；
	// 此时 prevToken 是 `>`，会被 isBlockContext 误判为比较运算上下文。
	if p.curIs(lexer.LBRACE) && (!p.isBlockContext() || parsedGenericArgs || p.matchShorthand) {
		// 检查标识符之前是否处于代码块上下文（match 无块简写放行）
		if p.matchShorthand {
			return p.parseStructLit(node)
		}
		switch prevBeforeIdent.Type {
		case lexer.EQ, lexer.NOT_EQ, lexer.LT, lexer.GT, lexer.LTE, lexer.GTE,
			lexer.IF, lexer.ELSE, lexer.FOR, lexer.SWITCH, lexer.MATCH,
			lexer.CASE, lexer.DEFAULT, lexer.IN,
			// 二元运算符/取反后的标识符 + { 是条件块结尾，不是结构体字面量
			// （`if !found {`、`if a && b {`、`if i % 2 {` 均需排除；
			//  `r> Point { ... }` / `val p := Point { ... }` 等结构体字面量上下文不受影响）
			lexer.NOT, lexer.AND, lexer.OR,
			// 字段访问后的标识符 + { 是条件块结尾（`if msg.ok {`），
			// 不是结构体字面量（点号后不是类型名）
			lexer.DOT,
			lexer.PLUS, lexer.MINUS, lexer.STAR, lexer.SLASH, lexer.MOD,
			lexer.BIT_AND, lexer.BIT_OR, lexer.BIT_XOR, lexer.BIT_CLEAR,
			lexer.LEFT_SHIFT, lexer.RIGHT_SHIFT:
			// 比较/算术/逻辑运算符或控制流关键字后的标识符 + { 是代码块，不是结构体字面量
			return node
		}
		return p.parseStructLit(node)
	}

	return node
}

// parseClosureExpr 解析闭包/lambda 表达式
// 形式: fn(x int) : int { r> x * 2 }
// 形式: fn(x) { r> x * 2 }（省略类型）
// parseSpawnExpr 解析 spawn call_expr
func (p *Parser) parseSpawnExpr() Expr {
	node := &SpawnExpr{nodeBase: p.nb()}
	p.nextToken() // 跳过 spawn
	node.Call = p.parseExpr(LOWEST)
	return node
}

// parseScopeExpr 解析 scope / try_scope 块
func (p *Parser) parseScopeExpr(isTry bool) Expr {
	node := &ScopeExpr{nodeBase: p.nb(), IsTry: isTry}
	p.nextToken() // 跳过关键字
	if !p.curIs(lexer.LBRACE) {
		p.diags.Error(p.curToken.Pos, "%s 期望 '{'，得到 %s", map[bool]string{true: "try_scope", false: "scope"}[isTry], tokenTypeName(p.curToken.Type))
		return node
	}
	// scope / try_scope 主体属于仅多行代码块（并发规范 §2.1）：
	// '{' 后必须换行、'}' 必须独占一行。
	kind := "scope"
	if isTry {
		kind = "try_scope"
	}
	openLine := p.curToken.Pos.Line
	node.Body = p.parseBlockStmtOpt(true, kind)
	// 空块 `{ }` 在函数体里允许，但 scope 属于仅多行块：即使是空块，
	// 也必须写成 '{' 换行、'}' 独占一行。
	if node.Body != nil && len(node.Body.Stmts) == 0 &&
		p.prevToken.Type == lexer.RBRACE && p.prevToken.Pos.Line == openLine {
		p.diags.Error(p.prevToken.Pos, "%s 块的 '{' 后必须换行", kind)
	}
	return node
}

func (p *Parser) parseClosureExpr() Expr {
	expr := &ClosureExpr{}
	expr.ID = p.idGen.Next()
	expr.Pos = p.curToken.Pos
	p.nextToken() // 跳过 fn

	// 解析参数列表
	if p.curIs(lexer.LPAREN) {
		openLine := p.curToken.Pos.Line
		p.nextToken() // 跳过 (
		if !p.curIs(lexer.RPAREN) {
			expr.Params = p.parseParamList(openLine)
		}
		if p.curIs(lexer.RPAREN) {
			p.nextToken() // 跳过 )
		}
	}

	// 解析返回类型（可选；`:(T1, T2)` 为多返回值，规则同函数）
	if p.curIs(lexer.COLON) {
		p.nextToken() // 跳过 :
		if p.curIs(lexer.LPAREN) {
			expr.ReturnTypes = append(expr.ReturnTypes, p.parseReturnTypeGroup()...)
		} else {
			expr.ReturnTypes = append(expr.ReturnTypes, p.parseTypeName())
		}
	}

	// 解析函数体
	if p.curIs(lexer.LBRACE) {
		expr.Body = p.parseBlockStmt()
	}

	return expr
}

// isGenericTypeParam 检查 < 后面是否是类型参数（而不是比较运算符）
// 例如: Result<int> → true, i < 10 → false, i < arr.len() → false
func (p *Parser) isGenericTypeParam() bool {
	// peekToken 是 < 后面的 token
	next := p.peekToken
	// 如果 < 后面是类型名或类型关键字，则可能是泛型参数。
	// `Box<[]int>` 以 `[` 开头，同样交给 parseTypeName 解析（D305）。
	if next.Type != lexer.IDENT && next.Type != lexer.LBRACKET && !next.Type.IsTypeKeyword() {
		return false
	}
	// 向前扫描，确认后面有 > 关闭泛型参数
	// 例如: Result<int> → true, i < arr.len() → false, k < maxIter { ... a > b ... } → false
	// 注意：p.pos 指向 peekToken 的下一个位置，peek 本身就是 "< 后的 token"，
	// 必须从 p.pos-1 开始扫；此前多跳一个会越过 {，把函数体深处的 > 误判为泛型闭合
	pos := p.pos - 1
	if pos < 0 || pos >= len(p.tokens) {
		return false
	}
	for pos < len(p.tokens) {
		tok := p.tokens[pos]
		if tok.Type == lexer.GT || tok.Type == lexer.RIGHT_SHIFT {
			// `Box<Box<int>>` 的 `>>` 被词法合并：也视为泛型闭合（D304）。
			return true
		}
		if tok.Type == lexer.EOF || tok.Type == lexer.LBRACE || tok.Type == lexer.RBRACE {
			return false // 文件尾/代码块边界，不是泛型参数
		}
		if tok.Type == lexer.COMMA {
			// 多类型实参（`Pair<int, string>`）：逗号后必须是类型名；
			// 否则是普通表达式里的函数参数分隔（`f(a < b, c)`），不是泛型参数。
			if pos+1 >= len(p.tokens) {
				return false
			}
			nt := p.tokens[pos+1].Type
			if nt != lexer.IDENT && !nt.IsTypeKeyword() {
				return false
			}
			pos += 2
			continue
		}
		if tok.Type == lexer.DOT || tok.Type == lexer.LPAREN || tok.Type == lexer.RPAREN {
			return false // 方法调用或函数参数，不是泛型参数
		}
		if tok.Type == lexer.SEMICOLON || tok.Type == lexer.BANG_ARROW ||
			tok.Type == lexer.VAL || tok.Type == lexer.FN || tok.Type == lexer.RETURN ||
			tok.Type == lexer.IF || tok.Type == lexer.FOR {
			return false // 语句边界：泛型参数不可能跨语句
		}
		pos++
	}
	return false
}

// isBlockContext 检查当前是否在代码块上下文中
// 例如：if cond { ... }、for cond { ... }、switch { ... }
// blockContextToken 报告 token 类型是否表示「此前的表达式是控制流条件/运算符」，
// 其后的 `{` 是代码块而非结构体字面量。与 parseIdentifier 内的判断保持一致。
func blockContextToken(t lexer.TokenType) bool {
	switch t {
	case lexer.EQ, lexer.NOT_EQ, lexer.LT, lexer.GT, lexer.LTE, lexer.GTE,
		lexer.IF, lexer.ELSE, lexer.FOR, lexer.SWITCH, lexer.MATCH,
		lexer.CASE, lexer.DEFAULT, lexer.IN,
		lexer.NOT, lexer.AND, lexer.OR, lexer.DOT,
		lexer.PLUS, lexer.MINUS, lexer.STAR, lexer.SLASH, lexer.MOD,
		lexer.BIT_AND, lexer.BIT_OR, lexer.BIT_XOR, lexer.BIT_CLEAR,
		lexer.LEFT_SHIFT, lexer.RIGHT_SHIFT:
		return true
	}
	return false
}

// qualifiedStructLitName 判断 left 是否是点号限定的类型名链（a.b / a.b.c / a.Box<int>），
// 是则返回完整限定名。普通标识符返回 false（其字面量判定在 parseIdentifier 中完成）。
func qualifiedStructLitName(left Expr) (string, bool) {
	e, ok := left.(*InfixExpr)
	if !ok || e.Operator != "." {
		return "", false
	}
	base, ok := qualifiedChainBase(e.Left)
	if !ok {
		return "", false
	}
	right, ok := e.Right.(*Identifier)
	if !ok {
		return "", false
	}
	return base + "." + right.Value, true
}

func qualifiedChainBase(e Expr) (string, bool) {
	switch v := e.(type) {
	case *Identifier:
		return v.Value, true
	case *InfixExpr:
		if v.Operator == "." {
			if b, ok := qualifiedChainBase(v.Left); ok {
				if r, ok := v.Right.(*Identifier); ok {
					return b + "." + r.Value, true
				}
			}
		}
	}
	return "", false
}

func (p *Parser) isBlockContext() bool {
	// 如果前一个 token 是 if/else/for/switch/match 等关键字，则是代码块上下文
	switch p.prevToken.Type {
	case lexer.IF, lexer.ELSE, lexer.FOR, lexer.SWITCH, lexer.MATCH, lexer.CASE, lexer.DEFAULT, lexer.IN:
		return true
	}
	// 如果前一个 token 是比较运算符，则后面的 { 不是结构体字面量
	// 例如：if x == y { ... } 中的 y { 不是结构体字面量
	switch p.prevToken.Type {
	case lexer.EQ, lexer.NOT_EQ, lexer.LT, lexer.GT, lexer.LTE, lexer.GTE:
		return true
	}
	return false
}

// parseIntegerLiteral 解析整数字面量，识别 0x / 0b / 0o 前缀。
func parseIntegerLiteral(lit string) (int64, error) {
	base := 10
	digits := lit
	if len(lit) > 2 && lit[0] == '0' {
		switch lit[1] {
		case 'x', 'X':
			base, digits = 16, lit[2:]
		case 'b', 'B':
			base, digits = 2, lit[2:]
		case 'o', 'O':
			base, digits = 8, lit[2:]
		}
	}
	return strconv.ParseInt(digits, base, 64)
}

func (p *Parser) parseIntLiteral() Expr {
	val, err := parseIntegerLiteral(p.curToken.Literal)
	node := &IntLit{nodeBase: p.nb(), Value: val}
	if err != nil {
		// 超出 int64 范围：可能是合法的 128 位字面量（D377）。
		// 保留原始文本，由翻译器按目标类型解析——字面量的类型由上下文
		// 决定（`val x i128 = <大数>`），此处无法判断。
		// 校验「确实是十进制数字」以拦截真正的语法错误。
		if _, ok := new(big.Int).SetString(p.curToken.Literal, 10); ok {
			node.BigValue = p.curToken.Literal
			node.Value = 0
		} else {
			p.diags.Error(p.curToken.Pos, "无效的整数字面量: %s", p.curToken.Literal)
		}
	}
	p.nextToken()
	return node
}

func (p *Parser) parseFloatLiteral() Expr {
	val, err := strconv.ParseFloat(p.curToken.Literal, 64)
	if err != nil {
		p.diags.Error(p.curToken.Pos, "无效的浮点数字面量: %s", p.curToken.Literal)
		val = 0
	}
	node := &FloatLit{nodeBase: p.nb(), Value: val}
	p.nextToken()
	return node
}

func (p *Parser) parseStringLiteral() Expr {
	node := &StringLit{nodeBase: p.nb(), Value: p.curToken.Literal}
	p.nextToken()
	return node
}

func (p *Parser) parseBoolLiteral() Expr {
	node := &BoolLit{nodeBase: p.nb(), Value: p.curToken.Type == lexer.KW_TRUE}
	p.nextToken()
	return node
}

func (p *Parser) parseNilLiteral() Expr {
	node := &NilLit{nodeBase: p.nb()}
	p.nextToken()
	return node
}

func (p *Parser) parsePrefixExpr() Expr {
	node := &PrefixExpr{nodeBase: p.nb(), Operator: p.curToken.Literal}
	p.nextToken()
	node.Right = p.parseExpr(PREFIX)
	return node
}

func (p *Parser) parseGroupedExpr() Expr {
	p.nextToken() // 跳过 (
	expr := p.parseExpr(LOWEST)
	if !p.curIs(lexer.RPAREN) {
		p.diags.Error(p.curToken.Pos, "期望 ')'")
	}
	p.nextToken() // 跳过 )
	return expr
}

func (p *Parser) parseArrayLiteral() Expr {
	node := &ArrayLit{nodeBase: p.nb()}
	openLine := p.curToken.Pos.Line
	openPos := p.curToken.Pos
	p.nextToken() // 跳过 [

	// 元素分隔规则（与块声明一致）：
	//   单行：逗号分隔；多行：换行分隔且不写逗号；两者不能混用。
	//   `[` 后换行 = 多行形式，`]` 必须独占一行。
	const (
		arrModeUnknown = 0
		arrModeSingle  = 1
		arrModeMulti   = 2
	)
	mode := arrModeUnknown
	prevStartLine := 0
	firstElem := true
	sawComma := false
	for !p.curIs(lexer.RBRACKET) && !p.curIs(lexer.EOF) {
		for p.curIs(lexer.COMMA) {
			sawComma = true
			p.nextToken()
		}
		if p.curIs(lexer.RBRACKET) || p.curIs(lexer.EOF) {
			if sawComma && mode == arrModeMulti {
				p.diags.Error(p.curToken.Pos, "多行数组字面量的元素之间不能用逗号分隔")
			} else if sawComma && mode == arrModeSingle {
				p.diags.Error(p.curToken.Pos, "单行数组字面量不能使用尾随逗号")
			}
			break
		}
		if firstElem && sawComma {
			p.diags.Error(p.curToken.Pos, "数组字面量不能在第一个元素之前使用逗号")
		}
		startLine := p.curToken.Pos.Line
		before := p.curToken.Pos
		elem := p.parseExpr(LOWEST)
		node.Elems = append(node.Elems, elem)
		// 表达式解析器对 val/return/for/... 等语句起始关键字返回 nil 且
		// **不消费** token；没有本守卫时循环会在同一 token 上无限追加 nil
		// 元素直到 OOM（`val a := [val]` 实测挂死）。
		if elem == nil && p.curToken.Pos == before {
			p.diags.Error(p.curToken.Pos, "数组字面量的元素位置不是有效表达式")
			p.nextToken()
		}

		if firstElem {
			if startLine == openLine {
				mode = arrModeSingle
			} else {
				mode = arrModeMulti
			}
			firstElem = false
		} else {
			sameLine := startLine == prevStartLine
			if sameLine && !sawComma {
				p.diags.Error(p.curToken.Pos, "单行数组字面量的元素之间必须用逗号分隔")
			}
			if !sameLine && sawComma {
				p.diags.Error(p.curToken.Pos, "多行数组字面量的元素之间不能用逗号分隔")
			}
			if (sameLine && mode != arrModeSingle) || (!sameLine && mode != arrModeMulti) {
				p.diags.Error(p.curToken.Pos,
					"数组字面量不能混用单行（逗号）与多行（换行）分隔")
			}
		}
		prevStartLine = startLine
		sawComma = false

		// 防御：表达式未前进时强制推进，避免死循环
		if p.curIs(lexer.COMMA) {
			continue
		}
		if !p.curIs(lexer.RBRACKET) && !p.curIs(lexer.EOF) &&
			p.curToken.Pos.Line == startLine {
			// 同一行还跟着内容却没有逗号：交给下一轮报「必须用逗号」
		}
	}

	if p.curIs(lexer.EOF) {
		p.missingClose(openPos, "数组字面量", "]")
	}

	if p.curIs(lexer.RBRACKET) {
		closeLine := p.curToken.Pos.Line
		lastEndLine := p.prevToken.Pos.Line
		if mode == arrModeMulti && lastEndLine >= closeLine {
			p.diags.Error(p.curToken.Pos, "多行数组字面量的 ']' 必须独占一行")
		} else if mode == arrModeSingle && closeLine != openLine {
			p.diags.Error(p.curToken.Pos, "单行数组字面量必须写在一行内（']' 不能换行）")
		}
		p.nextToken()
	}

	// 类型提示的数组字面量: []int{} / []string{} / []Box<i64>{} / []soar.Node<Msg>{}
	// 检测：] 之后紧跟「类型名」且类型名之后是 {。
	// 类型名可以是泛型（`Box<i64>`）或包限定的泛型（`soar.Node<Msg>`）——只比
	// `p.peekIs(LBRACE)` 会漏掉它们（`<` 不是 `{`）→ `[]Box<i64>{}` 被当成
	// 普通空数组字面量 → 「空数组字面量必须提供元素类型」。
	if p.viewArrayTypeHintAhead() {
		typePos := p.curToken.Pos
		typeName := p.parseTypeName()
		node.TypeHint = &Identifier{nodeBase: nodeBase{ID: p.idGen.Next(), Pos: typePos}, Value: typeName.Value}

		if p.curIs(lexer.LBRACE) {
			openPos := p.curToken.Pos
			p.nextToken() // 跳过 {
			if !p.curIs(lexer.RBRACE) {
				node.Elems = append(node.Elems, p.parseExpr(LOWEST))
				for p.curIs(lexer.COMMA) {
					p.nextToken()
					if p.curIs(lexer.RBRACE) {
						break
					}
					node.Elems = append(node.Elems, p.parseExpr(LOWEST))
				}
			}
			if p.curIs(lexer.EOF) {
				p.missingClose(openPos, "数组字面量", "}")
			}
			if p.curIs(lexer.RBRACE) {
				p.nextToken()
			}
		}
	}
	return node
}

// viewArrayTypeHintAhead 判断当前位置是否是「类型名后跟 '{'」的数组字面量类型提示。
//
// 支持形态：`T` / `pkg.T` / `T<...>` / `pkg.T<...>`（泛型参数可嵌套、可多个）。
// 从 curToken 向后**只读扫描**（不改解析器状态）：类型名语法是固定的，
// 扫到一个平衡的 `<...>` 结束后看下一个 token 是否是 `{`。
func (p *Parser) viewArrayTypeHintAhead() bool {
	tokAt := func(i int) lexer.Token {
		// 映射：i=0 → curToken，i=1 → peekToken，i=2 → tokens[pos]（即 peek2Is）。
		// nextToken 的摆法是 curToken=tokens[pos-2]、peekToken=tokens[pos-1]。
		switch i {
		case 0:
			return p.curToken
		case 1:
			return p.peekToken
		default:
			idx := p.pos + i - 2
			if idx < 0 || idx >= len(p.tokens) {
				return lexer.Token{Type: lexer.EOF}
			}
			return p.tokens[idx]
		}
	}
	t0 := tokAt(0)
	if !(t0.Type == lexer.IDENT || t0.Type.IsTypeKeyword() || t0.Type == lexer.LBRACKET || t0.Type == lexer.FN) {
		return false
	}
	i := 1
	// 包限定：`.` IDENT（可多次）
	for tokAt(i).Type == lexer.DOT && tokAt(i+1).Type == lexer.IDENT {
		i += 2
	}
	// 泛型参数：< ... >（平衡计数；`>>` 按 2 层算）
	if tokAt(i).Type == lexer.LT {
		depth := 1
		i++
		for depth > 0 && tokAt(i).Type != lexer.EOF {
			switch tokAt(i).Type {
			case lexer.LT:
				depth++
			case lexer.GT:
				depth--
			case lexer.RIGHT_SHIFT:
				depth -= 2
			case lexer.LBRACE, lexer.RBRACE, lexer.SEMICOLON:
				return false
			}
			i++
		}
		if depth > 0 {
			return false
		}
	}
	return tokAt(i).Type == lexer.LBRACE
}

func (p *Parser) parseMapLiteral() Expr {
	node := &MapLit{nodeBase: p.nb()}
	openLine := p.curToken.Pos.Line
	openPos := p.curToken.Pos
	p.nextToken() // 跳过 {

	// 条目分隔规则（block_syntax.md 5.2）：
	//   单行：逗号分隔；多行：换行分隔且不写逗号；两者不能混用。
	//   `{` 后换行 = 多行形式，`}` 必须独占一行。
	const (
		mapModeUnknown = 0
		mapModeSingle  = 1
		mapModeMulti   = 2
	)
	mode := mapModeUnknown
	prevStartLine := 0
	firstEntry := true
	sawComma := false
	for !p.curIs(lexer.RBRACE) && !p.curIs(lexer.EOF) {
		for p.curIs(lexer.COMMA) {
			sawComma = true
			p.nextToken()
		}
		if p.curIs(lexer.RBRACE) || p.curIs(lexer.EOF) {
			if sawComma && mode == mapModeMulti {
				p.diags.Error(p.curToken.Pos, "多行 Map 字面量的条目之间不能用逗号分隔")
			} else if sawComma && mode == mapModeSingle {
				p.diags.Error(p.curToken.Pos, "单行 Map 字面量不能使用尾随逗号")
			}
			break
		}
		if firstEntry && sawComma {
			p.diags.Error(p.curToken.Pos, "Map 字面量不能在第一个条目之前使用逗号")
		}
		startLine := p.curToken.Pos.Line
		entryPos := p.curToken.Pos
		before := p.curToken.Pos
		key := p.parseExpr(LOWEST)
		if p.curIs(lexer.COLON) {
			p.nextToken()
			val := p.parseExpr(LOWEST)
			node.Keys = append(node.Keys, key)
			node.Vals = append(node.Vals, val)
		}

		if firstEntry {
			if startLine == openLine {
				mode = mapModeSingle
			} else {
				mode = mapModeMulti
			}
			firstEntry = false
		} else {
			sameLine := startLine == prevStartLine
			if sameLine && !sawComma {
				p.diags.Error(entryPos, "单行 Map 字面量的条目之间必须用逗号分隔")
			}
			if !sameLine && sawComma {
				p.diags.Error(entryPos, "多行 Map 字面量的条目之间不能用逗号分隔")
			}
			if (sameLine && mode != mapModeSingle) || (!sameLine && mode != mapModeMulti) {
				p.diags.Error(entryPos,
					"Map 字面量不能混用单行（逗号）与多行（换行）分隔")
			}
		}
		prevStartLine = startLine
		sawComma = false

		// 防御：未前进时强制推进，避免死循环
		if p.curToken.Pos == before && !p.curIs(lexer.COMMA) {
			p.nextToken()
		}
	}

	if p.curIs(lexer.EOF) {
		p.missingClose(openPos, "Map 字面量", "}")
	}

	if p.curIs(lexer.RBRACE) {
		closeLine := p.curToken.Pos.Line
		if mode == mapModeMulti && p.prevToken.Pos.Line >= closeLine {
			p.diags.Error(p.curToken.Pos, "多行 Map 字面量的 '}' 必须独占一行")
		} else if mode == mapModeSingle && closeLine != openLine {
			p.diags.Error(p.curToken.Pos, "单行 Map 字面量必须写在一行内（'}' 不能换行）")
		}
		p.nextToken()
	}
	return node
}
