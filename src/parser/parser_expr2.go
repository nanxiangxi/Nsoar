package parser

import (
	"Nsoar/lexer"
)

func (p *Parser) parseIfExpr() Expr {
	stmt := p.parseIfStmt()
	return stmt // IfStmt 同时实现了 Expr 接口（通过 exprNode 方法）
}

// parseSwitchAsExpr switch 作为表达式（val x := switch ... / r> switch ...）
func (p *Parser) parseSwitchAsExpr() Expr {
	return p.parseSwitchStmt() // SwitchStmt 同时实现了 Expr 接口
}

// parseMatchAsExpr match 作为表达式（val x := match ... / r> match ...）
func (p *Parser) parseMatchAsExpr() Expr {
	return p.parseMatchStmt() // MatchStmt 同时实现了 Expr 接口
}

func (p *Parser) parseYieldExpr() Expr {
	node := &YieldExpr{nodeBase: p.nb()}
	p.nextToken() // 跳过 y>
	node.Value = p.parseExpr(LOWEST)
	return node
}

// --- 中缀解析函数 ---

func (p *Parser) parseInfixExpr(left Expr) Expr {
	node := &InfixExpr{
		nodeBase: p.nb(),
		Left:     left,
		Operator: p.curToken.Literal,
	}
	prec := precedence(p.curToken.Type)
	p.nextToken()
	node.Right = p.parseExpr(prec)
	return node
}

func (p *Parser) parseCallExpr(fn Expr) Expr {
	node := &CallExpr{nodeBase: p.nb(), Func: fn}
	openLine := p.curToken.Pos.Line
	openPos := p.curToken.Pos
	p.nextToken() // 跳过 (

	// 实参分隔规则（block_syntax.md 5.7）：
	//   单行：逗号分隔；多行：换行分隔且不写逗号；两者不能混用。
	//   `(` 后换行 = 多行形式，`)` 必须独占一行。
	const (
		callModeUnknown = 0
		callModeSingle  = 1
		callModeMulti   = 2
	)
	mode := callModeUnknown
	prevStartLine := 0
	firstArg := true
	sawComma := false
	for !p.curIs(lexer.RPAREN) && !p.curIs(lexer.EOF) {
		for p.curIs(lexer.COMMA) {
			sawComma = true
			p.nextToken()
		}
		if p.curIs(lexer.RPAREN) || p.curIs(lexer.EOF) {
			if sawComma && mode == callModeMulti {
				p.diags.Error(p.curToken.Pos, "多行调用实参之间不能用逗号分隔")
			} else if sawComma && mode == callModeSingle {
				// D297：单行尾随逗号与数组/结构体字面量、val 块、函数参数列表
				// 统一为**拒绝**（此前调用实参是唯一接受尾随逗号的位置）。
				p.diags.Error(p.curToken.Pos, "单行调用实参不能使用尾随逗号")
			} else if sawComma {
				// f(,) 这类：没有任何实参却只剩逗号
				p.diags.Error(p.curToken.Pos, "调用实参不能只包含逗号")
			}
			break
		}
		startLine := p.curToken.Pos.Line
		before := p.curToken.Pos
		node.Args = append(node.Args, p.parseExpr(LOWEST))

		if firstArg {
			if startLine == openLine {
				mode = callModeSingle
			} else {
				mode = callModeMulti
			}
			firstArg = false
		} else {
			sameLine := startLine == prevStartLine
			if sameLine && !sawComma {
				p.diags.Error(p.curToken.Pos, "单行调用实参之间必须用逗号分隔")
			}
			if !sameLine && sawComma {
				p.diags.Error(p.curToken.Pos, "多行调用实参之间不能用逗号分隔")
			}
			if (sameLine && mode != callModeSingle) || (!sameLine && mode != callModeMulti) {
				p.diags.Error(p.curToken.Pos,
					"调用实参不能混用单行（逗号）与多行（换行）分隔")
			}
		}
		prevStartLine = startLine
		sawComma = false

		// 防御：表达式未前进时强制推进，避免死循环
		if p.curToken.Pos == before && !p.curIs(lexer.COMMA) {
			p.nextToken()
		}
	}

	if p.curIs(lexer.EOF) {
		p.missingClose(openPos, "调用实参", ")")
	}

	if p.curIs(lexer.RPAREN) {
		if mode == callModeMulti && p.prevToken.Pos.Line >= p.curToken.Pos.Line {
			p.diags.Error(p.curToken.Pos, "多行调用的 ')' 必须独占一行")
		}
		p.nextToken()
	}
	return node
}

func (p *Parser) parseIndexOrSliceExpr(left Expr) Expr {
	openPos := p.curToken.Pos
	p.nextToken() // 跳过 [

	// 切片: arr[:] 或 arr[lo:hi]
	if p.curIs(lexer.COLON) {
		node := &SliceExpr{nodeBase: p.nb(), Left: left}
		p.nextToken()
		if !p.curIs(lexer.RBRACKET) && !p.curIs(lexer.EOF) {
			node.High = p.parseExpr(LOWEST)
		}
		p.closeIndex(openPos)
		return node
	}

	index := p.parseExpr(LOWEST)

	// 检查是否是切片 arr[lo:hi]
	if p.curIs(lexer.COLON) {
		node := &SliceExpr{nodeBase: p.nb(), Left: left, Low: index}
		p.nextToken()
		if !p.curIs(lexer.RBRACKET) && !p.curIs(lexer.EOF) {
			node.High = p.parseExpr(LOWEST)
		}
		p.closeIndex(openPos)
		return node
	}

	// 普通索引
	node := &IndexExpr{nodeBase: p.nb(), Left: left, Index: index}
	p.closeIndex(openPos)
	return node
}

func (p *Parser) parseStructLit(left Expr) Expr {
	// left 应该是结构体名（Identifier），或包/别名限定的类型名链（lib.Point / lib.Box<int>）
	var name *Identifier
	switch v := left.(type) {
	case *Identifier:
		name = v
	default:
		if full, ok := qualifiedStructLitName(left); ok {
			name = &Identifier{nodeBase: nodeBase{ID: p.idGen.Next(), Pos: left.GetPos()}, Value: full}
		} else {
			p.diags.Error(p.curToken.Pos, "结构体字面量需要标识符作为名称")
			return left
		}
	}

	node := &StructLit{nodeBase: p.nb(), Name: name, Fields: make(map[string]Expr)}
	openLine := p.curToken.Pos.Line
	openPos := p.curToken.Pos
	p.nextToken() // 跳过 {

	// 字段分隔规则（block_syntax.md 5.1）：
	//   单行：逗号分隔；多行：换行分隔且不写逗号；两者不能混用。
	//   `{` 后换行 = 多行形式，`}` 必须独占一行。
	const (
		litModeUnknown = 0
		litModeSingle  = 1
		litModeMulti   = 2
	)
	mode := litModeUnknown
	prevStartLine := 0
	firstField := true
	sawComma := false
	for !p.curIs(lexer.RBRACE) && !p.curIs(lexer.EOF) {
		for p.curIs(lexer.COMMA) {
			sawComma = true
			p.nextToken()
		}
		if p.curIs(lexer.RBRACE) || p.curIs(lexer.EOF) {
			if sawComma && mode == litModeMulti {
				p.diags.Error(p.curToken.Pos, "多行结构体字面量的字段之间不能用逗号分隔")
			} else if sawComma && mode == litModeSingle {
				p.diags.Error(p.curToken.Pos, "单行结构体字面量不能使用尾随逗号")
			}
			break
		}
		if firstField && sawComma {
			p.diags.Error(p.curToken.Pos, "结构体字面量不能在第一个字段之前使用逗号")
		}
		startLine := p.curToken.Pos.Line
		fieldPos := p.curToken.Pos
		fieldName := p.curToken.Literal
		before := p.curToken.Pos
		p.nextToken()
		if p.curIs(lexer.COLON) {
			p.nextToken()
		}
		if _, exists := node.Fields[fieldName]; exists {
			p.diags.Error(fieldPos, "结构体字面量字段 '%s' 重复", fieldName)
		}
		node.Fields[fieldName] = p.parseExpr(LOWEST)

		if firstField {
			if startLine == openLine {
				mode = litModeSingle
			} else {
				mode = litModeMulti
			}
			firstField = false
		} else {
			sameLine := startLine == prevStartLine
			if sameLine && !sawComma {
				p.diags.Error(fieldPos, "单行结构体字面量的字段之间必须用逗号分隔")
			}
			if !sameLine && sawComma {
				p.diags.Error(fieldPos, "多行结构体字面量的字段之间不能用逗号分隔")
			}
			if (sameLine && mode != litModeSingle) || (!sameLine && mode != litModeMulti) {
				p.diags.Error(fieldPos,
					"结构体字面量不能混用单行（逗号）与多行（换行）分隔")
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
		p.missingClose(openPos, "结构体字面量", "}")
	}

	if p.curIs(lexer.RBRACE) {
		closeLine := p.curToken.Pos.Line
		if mode == litModeMulti && p.prevToken.Pos.Line >= closeLine {
			p.diags.Error(p.curToken.Pos, "多行结构体字面量的 '}' 必须独占一行")
		} else if mode == litModeSingle && closeLine != openLine {
			p.diags.Error(p.curToken.Pos, "单行结构体字面量必须写在一行内（'}' 不能换行）")
		}
		p.nextToken()
	}
	return node
}

func (p *Parser) parseAssignExpr(left Expr) Expr {
	node := &AssignExpr{
		nodeBase: p.nb(),
		Left:     left,
		Operator: p.curToken.Literal,
	}
	p.nextToken()
	node.Right = p.parseExpr(LOWEST)
	return node
}

// --- 辅助函数 ---
