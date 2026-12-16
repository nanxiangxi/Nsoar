package parser

import (
	"Nsoar/lexer"
)

// parseReturnStmt 解析 return 语句
func (p *Parser) parseReturnStmt() *ReturnStmt {
	stmt := &ReturnStmt{}
	stmt.ID = p.idGen.Next()
	stmt.Pos = p.curToken.Pos
	p.nextToken() // 跳过 return/r>

	if !p.curIs(lexer.EOF) && !p.curIs(lexer.RBRACE) && !p.curIs(lexer.SEMICOLON) {
		stmt.Values = append(stmt.Values, p.parseExpr(LOWEST))
		for p.curIs(lexer.COMMA) {
			p.nextToken()
			stmt.Values = append(stmt.Values, p.parseExpr(LOWEST))
		}
	}

	return stmt
}

// parseIfStmt 解析 if 语句
func (p *Parser) parseIfStmt() *IfStmt {
	stmt := &IfStmt{}
	stmt.ID = p.idGen.Next()
	stmt.Pos = p.curToken.Pos
	p.nextToken() // 跳过 if

	stmt.Condition = p.parseExpr(LOWEST)
	stmt.Consequence = p.parseStyledBlock("if")

	if p.curIs(lexer.ELSE) {
		p.nextToken()
		if p.curIs(lexer.IF) {
			stmt.Alternative = p.parseIfStmt()
		} else {
			stmt.Alternative = p.parseStyledBlock("else")
		}
	}

	return stmt
}

// parseForStmt 解析 for 循环
func (p *Parser) parseForStmt() *ForStmt {
	stmt := &ForStmt{}
	stmt.ID = p.idGen.Next()
	stmt.Pos = p.curToken.Pos
	p.nextToken() // 跳过 for

	// for-in 的绑定变量允许 `_` 忽略占位（`for _, v in xs`）。
	// `_` 是独立 token（UNDERSCORE），此前只认 IDENT → 落到三段式分支，
	// `parseExpr` 返回 nil 后被解引用 → **编译器 panic**（D335）。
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

	// 检查是否是 for-in 形式: for x in expr
	if isBindingName() && p.peekIs(lexer.IN) {
		stmt.IterVar = parseBindingName()
		p.nextToken() // 跳过 in
		stmt.IterExpr = p.parseForIterExpr()
		stmt.Body = p.parseStyledBlock("for")
		return stmt
	}

	// 检查是否是 for-in 形式（带索引）: for i, x in expr
	if isBindingName() && p.peekIs(lexer.COMMA) {
		stmt.IndexVar = parseBindingName() // 第一个是索引
		p.nextToken()                      // 跳过 ,
		stmt.IterVar = parseBindingName()  // 第二个是元素/键
		if p.curIs(lexer.IN) {
			p.nextToken() // 跳过 in
			stmt.IterExpr = p.parseForIterExpr()
			stmt.Body = p.parseStyledBlock("for")
			return stmt
		}
	}

	// 标准三段式 for（逗号分隔）：init, condition, update 三段必须齐全，
	// init 必须是 val 声明。
	threePart := false
	if p.curIs(lexer.VAL) {
		stmt.Init = p.parseForValStmt()
		threePart = true
		if p.curIs(lexer.COMMA) {
			p.nextToken()
		} else {
			p.diags.Error(p.curToken.Pos, "三段式 for 的初始化后必须有逗号")
		}
	} else if !p.curIs(lexer.COMMA) && !p.curIs(lexer.LBRACE) {
		// 可能是 for condition { body }（while 形式）
		// 或 for init, condition, update { body }（三段式）
		firstExprPos := p.curToken.Pos
		firstExpr := p.parseExpr(LOWEST)
		if p.curIs(lexer.COMMA) {
			// parseExpr 失败时返回 nil：不能直接取 GetPos（会 panic）。
			stmt.Init = &ExprStmt{nodeBase: nodeBase{ID: p.idGen.Next(), Pos: firstExprPos}, Expr: firstExpr}
			threePart = true
			p.diags.Error(firstExprPos, "三段式 for 的初始化必须使用 val 声明")
			p.nextToken() // 跳过逗号
		} else {
			stmt.Condition = firstExpr
		}
	}

	if threePart {
		// condition
		if !p.curIs(lexer.COMMA) && !p.curIs(lexer.LBRACE) {
			stmt.Condition = p.parseExpr(LOWEST)
		}
		// update 前的逗号
		hadComma := false
		if p.curIs(lexer.COMMA) {
			p.nextToken()
			hadComma = true
		}
		if p.curIs(lexer.LBRACE) || p.curIs(lexer.EOF) {
			p.diags.Error(p.curToken.Pos, "三段式 for 需要 init, condition, update 三段（逗号分隔）")
		} else {
			if !hadComma {
				p.diags.Error(p.curToken.Pos, "三段式 for 需要 init, condition, update 三段（逗号分隔）")
			}
			stmt.Update = p.parseExprStmt()
		}
	}
	// Body
	stmt.Body = p.parseStyledBlock("for")

	return stmt
}

// parseForIterExpr 解析 for-in 的遍历表达式：允许调用/索引/字面量等，
// 但结尾的 `{` 留给循环体（不解析结构体字面量）。
func (p *Parser) parseForIterExpr() Expr {
	saved := p.noStructLit
	p.noStructLit = true
	expr := p.parseExpr(LOWEST)
	p.noStructLit = saved
	return expr
}

// parseSwitchExpr 解析 switch 的 subject 表达式。
//
// 用通用表达式解析（不再手写字面量表）：手写版只认 IDENT/INT_LIT/
// STRING_LIT/true/false，导致 `switch f()`、`switch a + 1`、`switch ';'`、
// `switch obj.field` 全部报「无法解析 switch 表达式」——而规范说 subject
// 是表达式，这些都应可用（D335）。
//
// 唯一约束：结尾的 `{` 属于 switch 主体而不是结构体字面量，靠 noStructLit
// 关掉 `Ident { ... }` 的字面量判定（与 for-in 的遍历表达式同一机制）。
func (p *Parser) parseSwitchExpr() Expr {
	saved := p.noStructLit
	p.noStructLit = true
	expr := p.parseExpr(LOWEST)
	p.noStructLit = saved
	return expr
}

// parseSwitchStmt 解析 switch 语句
func (p *Parser) parseSwitchStmt() *SwitchStmt {
	stmt := &SwitchStmt{}
	stmt.ID = p.idGen.Next()
	stmt.Pos = p.curToken.Pos
	p.nextToken() // 跳过 switch

	// 解析 switch 表达式（可选，支持 switch true {} 形式）
	// 注意：不能使用 parseExpr，因为它会将 { 解析为结构体字面量
	if !p.curIs(lexer.LBRACE) {
		stmt.Subject = p.parseSwitchExpr()
	}

	// 解析 case 块
	if !p.curIs(lexer.LBRACE) {
		p.diags.Error(p.curToken.Pos, "期望 '{'")
		return stmt
	}
	openLine := p.curToken.Pos.Line
	openPos := p.curToken.Pos
	p.nextToken() // 跳过 {
	firstItemLine := 0

	for !p.curIs(lexer.RBRACE) && !p.curIs(lexer.EOF) {
		if p.curIs(lexer.CASE) {
			if firstItemLine == 0 {
				firstItemLine = p.curToken.Pos.Line
			}
			caseClause := p.parseCaseClause()
			if caseClause != nil {
				stmt.Cases = append(stmt.Cases, caseClause)
			}
		} else if p.curIs(lexer.DEFAULT) {
			if firstItemLine == 0 {
				firstItemLine = p.curToken.Pos.Line
			}
			if stmt.Default != nil {
				p.diags.Error(p.curToken.Pos, "switch 最多只能有一个 default 分支")
			}
			p.nextToken() // 跳过 default
			if p.curIs(lexer.COLON) {
				p.nextToken() // 跳过 :
			}
			body := p.parseStyledBlock("case")
			if stmt.Default == nil {
				stmt.Default = body
			}
		} else {
			p.nextToken() // 跳过未知 token
		}
	}
	if p.curIs(lexer.EOF) {
		p.missingClose(openPos, "switch 块", "}")
	}

	// switch 外层块布局：多行写法要求 '{' 右侧无内容、'}' 独占一行；
	// 整块单行（含所有 case）允许。
	if p.curIs(lexer.RBRACE) {
		closeLine := p.curToken.Pos.Line
		if closeLine != openLine {
			if firstItemLine != 0 && firstItemLine == openLine {
				p.diags.Error(p.curToken.Pos, "switch 块的 '{' 后必须换行")
			}
			if p.prevToken.Pos.Line == closeLine {
				p.diags.Error(p.curToken.Pos, "switch 块的 '}' 必须独占一行")
			}
		}
		p.nextToken()
	}

	return stmt
}

// parseSelectStmt 解析 select 多路通道等待：
//
//	select {
//	    case msg := ch1.recv():
//	        ...
//	    case ch2:
//	        ...
//	    default:
//	        ...
//	}
func (p *Parser) parseSelectStmt() *SelectStmt {
	stmt := &SelectStmt{}
	stmt.ID = p.idGen.Next()
	stmt.Pos = p.curToken.Pos
	p.nextToken() // 跳过 select

	if !p.curIs(lexer.LBRACE) {
		p.diags.Error(p.curToken.Pos, "select 后期望 '{'")
		return stmt
	}
	openPos := p.curToken.Pos
	p.nextToken() // 跳过 {

	for !p.curIs(lexer.RBRACE) && !p.curIs(lexer.EOF) {
		switch {
		case p.curIs(lexer.CASE):
			arm := &SelectArm{}
			arm.ID = p.idGen.Next()
			arm.Pos = p.curToken.Pos
			p.nextToken() // 跳过 case

			// 两种分支语法：
			//   case msg := ch.recv(): { ... }   /   case msg := ch: { ... }
			//   case ch.send(v): { ... }          （send 分支，值懒求值）
			if p.curIs(lexer.IDENT) && p.peekIs(lexer.COLON_EQ) {
				name := &Identifier{nodeBase: nodeBase{ID: p.idGen.Next(), Pos: p.curToken.Pos}, Value: p.curToken.Literal}
				p.nextToken()

				p.nextToken() // 跳过 :=

				chanExpr := p.parseExpr(LOWEST)
				// 允许两种写法：case msg := ch.recv(): / case msg := ch:
				// 前者取接收者作为通道表达式（recv 由运行时 select 完成）。
				if call, ok := chanExpr.(*CallExpr); ok {
					if infix, ok2 := call.Func.(*InfixExpr); ok2 && infix.Operator == "." &&
						len(call.Args) == 0 {
						if right, ok3 := infix.Right.(*Identifier); ok3 && right.Value == "recv" {
							chanExpr = infix.Left
						}
					}
				}
				arm.Var = name
				arm.Chan = chanExpr
			} else {
				expr := p.parseExpr(LOWEST)
				call, ok := expr.(*CallExpr)
				var infix *InfixExpr
				if ok {
					infix, ok = call.Func.(*InfixExpr)
				}
				if !ok || infix.Operator != "." || len(call.Args) != 1 {
					p.diags.Error(p.curToken.Pos, "select case 需要 'case m := ch.recv():' 或 'case ch.send(v):'")
					p.skipToSelectArm()
					continue
				}
				if right, ok2 := infix.Right.(*Identifier); !ok2 || right.Value != "send" {
					p.diags.Error(infix.GetPos(), "select case 只支持 recv 绑定或 send 调用")
					p.skipToSelectArm()
					continue
				}
				arm.Chan = infix.Left
				arm.SendValue = call.Args[0]
			}
			if p.curIs(lexer.COLON) {
				p.nextToken()
			}
			arm.Body = p.parseBlockStmt()
			stmt.Arms = append(stmt.Arms, arm)
		case p.curIs(lexer.DEFAULT):
			p.nextToken() // 跳过 default
			if p.curIs(lexer.COLON) {
				p.nextToken()
			}
			stmt.Default = p.parseBlockStmt()
		default:
			p.diags.Error(p.curToken.Pos, "select 中期望 'case' 或 'default'，得到 %s", tokenTypeName(p.curToken.Type))
			p.nextToken()
		}
	}
	if p.curIs(lexer.EOF) {
		p.missingClose(openPos, "select 块", "}")
	}

	if p.curIs(lexer.RBRACE) {
		p.nextToken()
	}
	return stmt
}

// skipToSelectArm 出错恢复：跳到下一个 case/default 或 select 右括号。
func (p *Parser) skipToSelectArm() {
	for !p.curIs(lexer.EOF) && !p.curIs(lexer.CASE) && !p.curIs(lexer.DEFAULT) && !p.curIs(lexer.RBRACE) {
		p.nextToken()
	}
}

// parseMatchStmt 解析 match 语句
func (p *Parser) parseMatchStmt() *MatchStmt {
	stmt := &MatchStmt{}
	stmt.ID = p.idGen.Next()
	stmt.Pos = p.curToken.Pos
	p.nextToken() // 跳过 match

	// 解析匹配表达式。只有「标识符紧跟 {」时需要手动解析，
	// 避免把块的左括号误判为结构体字面量；其余形态（m.dir、f(x)、arr[i]）
	// 走完整表达式解析。
	if !p.curIs(lexer.LBRACE) {
		if p.curIs(lexer.IDENT) && p.peekIs(lexer.LBRACE) {
			// 手动解析标识符，不调用 parseIdentifier（避免结构体字面量检测）
			stmt.Subject = &Identifier{nodeBase: nodeBase{ID: p.idGen.Next(), Pos: p.curToken.Pos}, Value: p.curToken.Literal}
			p.nextToken()
		} else {
			stmt.Subject = p.parseExpr(LOWEST)
		}
	}

	// 解析匹配块
	if !p.curIs(lexer.LBRACE) {
		p.diags.Error(p.curToken.Pos, "期望 '{'")
		return stmt
	}
	// match 主体属于仅多行代码块（枚举规范 §4）：'{' 后必须换行、'}' 独占一行。
	openLine := p.curToken.Pos.Line
	openPos := p.curToken.Pos
	p.nextToken() // 跳过 {

	if !p.curIs(lexer.RBRACE) && p.curToken.Pos.Line == openLine {
		p.diags.Error(p.curToken.Pos, "match 块的 '{' 后必须换行")
	}

	seenWildcard := false
	for !p.curIs(lexer.RBRACE) && !p.curIs(lexer.EOF) {
		if p.curIs(lexer.UNDERSCORE) {
			// 通配分支 _ => { Body }
			if seenWildcard {
				p.diags.Error(p.curToken.Pos, "通配分支 _ 只能出现一次")
			}
			seenWildcard = true
			p.nextToken() // 跳过 _
			if p.curIs(lexer.ASSIGN) && p.peekIs(lexer.GT) {
				arrowLine := p.curToken.Pos.Line
				p.nextToken() // 跳过 =
				p.nextToken() // 跳过 >
				stmt.Wildcard, stmt.WildcardShorthand = p.parseMatchArmBody(arrowLine)
			}
		} else if p.curIs(lexer.IDENT) {
			// 匹配分支：EnumType.Variant => { Body }
			if seenWildcard {
				p.diags.Error(p.curToken.Pos, "通配分支 _ 必须放在最后")
			}
			pattern := p.parseIdentifier()
			// 支持包限定变体 pkg.Enum.Variant（连续点号链），
			// 也兼容单点 Enum.Variant。
			for p.curIs(lexer.DOT) {
				p.nextToken() // 跳过 .
				right := p.parseIdentifier()
				pattern = &InfixExpr{
					nodeBase: nodeBase{ID: p.idGen.Next(), Pos: pattern.GetPos()},
					Left:     pattern,
					Operator: ".",
					Right:    right,
				}
			}
			// 载荷绑定：`Shape.Circle(r, n) => { ... }`（D331）
			// 实参列表在 `=>` 之前，先于分支体解析。
			var bindings []*Identifier
			hasBindingArgs := false
			if p.curIs(lexer.LPAREN) {
				bindings, hasBindingArgs = p.parseMatchBindings()
			}
			if p.curIs(lexer.ASSIGN) && p.peekIs(lexer.GT) {
				arrowLine := p.curToken.Pos.Line
				p.nextToken() // 跳过 =
				p.nextToken() // 跳过 >
				body, shorthand := p.parseMatchArmBody(arrowLine)
				stmt.Cases = append(stmt.Cases, MatchCase{
					Pattern:        pattern,
					Body:           body,
					Shorthand:      shorthand,
					Bindings:       bindings,
					HasBindingArgs: hasBindingArgs,
				})
			}
		} else {
			p.nextToken() // 跳过未知 token
		}
	}

	if p.curIs(lexer.EOF) {
		p.missingClose(openPos, "match 块", "}")
	}

	if p.curIs(lexer.RBRACE) {
		if (len(stmt.Cases) > 0 || stmt.Wildcard != nil) && p.prevToken.Pos.Line == p.curToken.Pos.Line {
			p.diags.Error(p.curToken.Pos, "match 块的 '}' 必须独占一行")
		}
		p.nextToken()
	}

	return stmt
}

// parseMatchArmBody 解析 match 分支体（`=>` 已消费）：
//
//	模式 => { 代码块 }   代码块形式（值位置用 y> 产出）
//	模式 => 表达式       无块简写（仅值位置；等价于 { y> 表达式 }）
//
// 无块简写必须与 `=>` 写在同一行；表达式可以跨行（如嵌套 match）。
// parseMatchBindings 解析 match 模式的载荷绑定实参列表：
//
//	Shape.Circle(r, n) => { ... }
//	Shape.Pair(_, b) => { ... }      // 用 _ 跳过该位置
//	Shape.Empty() => { ... }         // 显式空载荷
//
// 当前 cur 在 '('，返回后 cur 在 ')' 之后。返回的标识符序列与载荷
// 字段按位置对应；`_` 以 Value == "_" 表示（语义层把它当占位符）。
func (p *Parser) parseMatchBindings() ([]*Identifier, bool) {
	var out []*Identifier
	p.nextToken() // 跳过 (
	if p.curIs(lexer.RPAREN) {
		p.nextToken()
		return out, true
	}
	for !p.curIs(lexer.RPAREN) && !p.curIs(lexer.EOF) {
		if p.curIs(lexer.COMMA) {
			p.diags.Error(p.curToken.Pos, "match 绑定实参不能有前导逗号或重复逗号")
			p.nextToken()
			continue
		}
		pos := p.curToken.Pos
		if p.curIs(lexer.UNDERSCORE) {
			out = append(out, &Identifier{
				nodeBase: nodeBase{ID: p.idGen.Next(), Pos: pos},
				Value:    "_",
			})
			p.nextToken()
		} else if p.curIs(lexer.IDENT) {
			out = append(out, p.parseIdentifierName())
		} else {
			p.diags.Error(pos, "match 绑定必须是变量名或 '_'，得到 %s", tokenTypeName(p.curToken.Type))
			p.nextToken()
			continue
		}
		if p.curIs(lexer.COMMA) {
			p.nextToken()
			if p.curIs(lexer.RPAREN) {
				p.diags.Error(p.curToken.Pos, "match 绑定实参不能使用尾随逗号")
			}
			continue
		}
		if !p.curIs(lexer.RPAREN) {
			p.diags.Error(p.curToken.Pos, "match 绑定实参之间必须用 ',' 分隔")
			p.nextToken()
		}
	}
	if p.curIs(lexer.RPAREN) {
		p.nextToken()
	}
	return out, true
}

// parseMatchArmBody 分支体（块形式或 => 表达式简写）
func (p *Parser) parseMatchArmBody(arrowLine int) (*BlockStmt, bool) {
	if p.curIs(lexer.LBRACE) {
		return p.parseStyledBlock("match"), false
	}
	startPos := p.curToken.Pos
	if startPos.Line != arrowLine {
		p.diags.Error(startPos,
			"match 分支的无块简写必须与 '=>' 写在同一行")
	}
	saved := p.matchShorthand
	p.matchShorthand = true
	expr := p.parseExpr(LOWEST)
	p.matchShorthand = saved
	if p.curIs(lexer.COMMA) {
		p.diags.Error(p.curToken.Pos, "match 分支之间不能用逗号分隔")
	}
	block := &BlockStmt{nodeBase: nodeBase{ID: p.idGen.Next(), Pos: startPos}}
	block.Stmts = []Stmt{&ExprStmt{
		nodeBase: nodeBase{ID: p.idGen.Next(), Pos: startPos},
		Expr: &YieldExpr{
			nodeBase: nodeBase{ID: p.idGen.Next(), Pos: startPos},
			Value:    expr,
		},
	}}
	return block, true
}

// parseCaseClause 解析 case 子句
func (p *Parser) parseCaseClause() *CaseClause {
	clause := &CaseClause{}
	clause.ID = p.idGen.Next()
	clause.Pos = p.curToken.Pos
	p.nextToken() // 跳过 case

	// 解析 case 值列表（支持 case 1, 2:）
	clause.Values = append(clause.Values, p.parseExpr(LOWEST))
	for p.curIs(lexer.COMMA) {
		p.nextToken()
		if p.curIs(lexer.COLON) {
			break
		}
		clause.Values = append(clause.Values, p.parseExpr(LOWEST))
	}

	// 跳过冒号
	if p.curIs(lexer.COLON) {
		p.nextToken()
	}

	// 解析 case 分支体（单行整块或多行两端约束，与 if 块一致）
	clause.Body = p.parseStyledBlock("case")

	return clause
}

// parseUnsafeStmt 处理已从用户语法移除的 `unsafe` 关键字。
//
// MAL（19_unsafe.md §1）：Nsoar 的用户语法中**不存在** unsafe。底层能力
// 已下沉为编译器 IR 原语（__raw_deref / __bump_alloc / __region_pin …），
// 由类型系统与 region 依赖树的静态证明驱动**自动生成**——用户既不需要、
// 也无法显式放弃内存安全。
//
// 这里仍消费掉这个关键字（避免级联噪音），但直接给出明确诊断：
// 用户代码写 unsafe 就是编译错误，且没有任何语法开关可以绕过。
func (p *Parser) parseUnsafeStmt() *UnsafeStmt {
	kwPos := p.curToken.Pos
	stmt := &UnsafeStmt{nodeBase: p.nb()}
	p.nextToken() // 跳过 unsafe，继续解析块体以吞掉后续语句
	if !p.curIs(lexer.LBRACE) {
		p.diags.Error(kwPos,
			"unsafe 已从 Nsoar 用户语法移除（底层能力由编译器自动生成，见 19_unsafe.md §1）")
		return stmt
	}
	p.diags.Error(kwPos,
		"unsafe 已从 Nsoar 用户语法移除（底层能力由编译器自动生成，见 19_unsafe.md §1）")
	stmt.Body = p.parseBlockStmtOpt(true, "unsafe")
	return stmt
}

// parseBlockStmt 解析代码块
func (p *Parser) parseBlockStmt() *BlockStmt {
	return p.parseBlockStmtOpt(false, "")
}

// parseStyledBlock 解析 if/for 控制流块，并按 block_syntax.md 校验
// 「单行整块」或「多行：'{' 后换行、'}' 独占一行」两种写法。
func (p *Parser) parseStyledBlock(kind string) *BlockStmt {
	return p.parseBlockStmtOpt(false, kind)
}

// parseBlockStmtOpt 解析 `{ ... }` 块。
// requireMultiline=true 时（scope / try_scope）强制：
//   - 非空块的首条语句必须位于 '{' 的下一行；
//   - '}' 必须独占一行（最后一条语句的最后一个 token 不能在 '}' 所在行）。
//
// styleKind 非空时（函数体 "fn"、if/for/else/case 等）校验整块单行或整块多行：
//   - 整块单行：所有语句与 '{' 在同一行；
//   - 整块多行：'{' 后换行、'}' 独占一行。
//
// 空块 `{}` 允许单行写法（无内容，不产生歧义）。
func (p *Parser) parseBlockStmtOpt(requireMultiline bool, styleKind string) *BlockStmt {
	block := &BlockStmt{}
	block.ID = p.idGen.Next()
	block.Pos = p.curToken.Pos

	if !p.curIs(lexer.LBRACE) {
		p.diags.Error(p.curToken.Pos, "期望 '{'")
		return block
	}
	openLine := p.curToken.Pos.Line
	p.nextToken() // 跳过 {

	blockLabel := "函数体"
	if requireMultiline && styleKind != "" {
		blockLabel = styleKind + " 块"
	}
	if requireMultiline && !p.curIs(lexer.RBRACE) && p.curToken.Pos.Line == openLine {
		p.diags.Error(p.curToken.Pos, "%s的 '{' 后必须换行", blockLabel)
	}

	p.blockDepth++
	defer func() { p.blockDepth-- }()
	for !p.curIs(lexer.RBRACE) && !p.curIs(lexer.EOF) {
		if p.curIs(lexer.SEMICOLON) {
			p.rejectSemicolon()
			continue
		}
		stmts := p.parseStmtMulti()
		if len(stmts) > 0 {
			block.Stmts = append(block.Stmts, stmts...)
		} else {
			// 解析失败，跳到下一个语句边界
			p.synchronize()
		}
	}
	if p.curIs(lexer.EOF) {
		label := "块"
		if styleKind == "fn" {
			label = "函数体"
		} else if styleKind != "" {
			label = styleKind + " 块"
		}
		p.missingClose(block.Pos, label, "}")
	}

	if requireMultiline && len(block.Stmts) > 0 && p.curIs(lexer.RBRACE) &&
		p.prevToken.Pos.Line == p.curToken.Pos.Line {
		p.diags.Error(p.curToken.Pos, "%s的 '}' 必须独占一行", blockLabel)
	}

	// 函数体 / if / else / for：整块单行或整块多行；多行时 '{' 后换行、
	// '}' 独占一行。
	if !requireMultiline && styleKind != "" && len(block.Stmts) > 0 && p.curIs(lexer.RBRACE) {
		label := styleKind + " 块的"
		if styleKind == "fn" {
			label = "函数体的"
		}
		closeLine := p.curToken.Pos.Line
		if closeLine != openLine {
			if block.Stmts[0].GetPos().Line == openLine {
				p.diags.Error(p.curToken.Pos, "%s '{' 后必须换行", label)
			}
			if p.prevToken.Pos.Line == closeLine {
				p.diags.Error(p.curToken.Pos, "%s '}' 必须独占一行", label)
			}
		}
	}

	if p.curIs(lexer.RBRACE) {
		p.nextToken()
	}
	return block
}

// parseForValStmt 解析 for 循环中的 val 声明（单变量，不支持逗号分隔多个名称）
func (p *Parser) parseForValStmt() *ValStmt {
	stmt := &ValStmt{}
	stmt.ID = p.idGen.Next()
	stmt.Pos = p.curToken.Pos
	p.nextToken() // 跳过 val

	// 检查 mut
	if p.curIs(lexer.MUT) {
		stmt.IsMut = true
		p.nextToken()
	}

	// 单变量名
	stmt.Names = append(stmt.Names, p.parseIdentifierName())

	// 可选类型标注：与 parseValStmt 一致，只允许空格形式
	hasType := false
	if p.curIs(lexer.COLON) {
		p.diags.Error(p.curToken.Pos,
			"val 类型标注必须使用空格形式（如 'val i int = 0'），禁止冒号")
		p.nextToken()
		p.parseTypeName()
		hasType = true
	} else if isTypeStartToken(p.curToken.Type) {
		stmt.Types = append(stmt.Types, p.parseTypeName())
		hasType = true
		// 显式类型必须用 '='；不能与 ':=' 混用（for.md §2.3）
		if p.curIs(lexer.COLON_EQ) {
			p.diags.Error(p.curToken.Pos,
				"显式类型初始化必须使用 '='，不能与 ':=' 混用")
		}
	}

	// 初始化值
	if p.curIs(lexer.COLON_EQ) || p.curIs(lexer.ASSIGN) {
		if !hasType && p.curIs(lexer.ASSIGN) {
			p.diags.Error(p.curToken.Pos,
				"无类型标注的声明必须使用 ':=' 进行类型推断")
		}
		p.nextToken()
		stmt.Values = append(stmt.Values, p.parseExpr(LOWEST))
	}

	return stmt
}

// parseBreakStmt 解析 break 语句
func (p *Parser) parseBreakStmt() *BreakStmt {
	stmt := &BreakStmt{}
	stmt.ID = p.idGen.Next()
	stmt.Pos = p.curToken.Pos
	p.nextToken()
	return stmt
}

// parseContinueStmt 解析 continue 语句
func (p *Parser) parseContinueStmt() *ContinueStmt {
	stmt := &ContinueStmt{}
	stmt.ID = p.idGen.Next()
	stmt.Pos = p.curToken.Pos
	p.nextToken()
	return stmt
}

// parseDeferStmt 解析 defer 语句
// defer expr — 函数退出时自动执行 expr
func (p *Parser) parseDeferStmt() *DeferStmt {
	stmt := &DeferStmt{}
	stmt.ID = p.idGen.Next()
	stmt.Pos = p.curToken.Pos
	p.nextToken() // 跳过 defer
	stmt.Expr = p.parseExpr(LOWEST)
	return stmt
}

// parseExprStmt 解析表达式语句
func (p *Parser) parseExprStmt() *ExprStmt {
	stmt := &ExprStmt{}
	stmt.ID = p.idGen.Next()
	stmt.Pos = p.curToken.Pos
	stmt.Expr = p.parseExpr(LOWEST)
	return stmt
}

// --- 表达式解析（Pratt） ---
