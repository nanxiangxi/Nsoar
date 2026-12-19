package parser

import (
	"Nsoar/core"
	"Nsoar/lexer"
)

// parseImportStmt 解析导入语句
func (p *Parser) parseImportStmt() *ImportStmt {
	stmt := &ImportStmt{}
	stmt.ID = p.idGen.Next()
	stmt.Pos = p.curToken.Pos
	p.nextToken() // 跳过 impt

	if p.curIs(lexer.STRING_LIT) {
		// 直接形式: impt "fmt"
		stmt.Path = p.curToken.Literal
		p.nextToken()
	} else if p.curIs(lexer.LPAREN) {
		// 括号形式: impt ("fmt" "test2/geometry") / impt ("fmt", "strlib")
		openLine := p.curToken.Pos.Line
		p.nextToken() // 跳过 (

		// 分隔规则（block_syntax.md 5.5）：单行用逗号，多行用换行且不写逗号。
		const (
			impModeUnknown = 0
			impModeSingle  = 1
			impModeMulti   = 2
		)
		mode := impModeUnknown
		prevStartLine := 0
		firstEntry := true
		sawComma := false
		entryCount := 0

		for !p.curIs(lexer.RPAREN) && !p.curIs(lexer.EOF) {
			for p.curIs(lexer.COMMA) {
				sawComma = true
				p.nextToken()
			}
			if p.curIs(lexer.RPAREN) || p.curIs(lexer.EOF) {
				if sawComma && mode == impModeMulti {
					p.diags.Error(p.curToken.Pos, "多行导入列表的导入项之间不能用逗号分隔")
				}
				break
			}

			startLine := p.curToken.Pos.Line
			entryPos := p.curToken.Pos
			before := p.curToken.Pos
			var alias *Identifier
			var path string
			if p.curIs(lexer.IDENT) && p.peekIs(lexer.STRING_LIT) {
				alias = p.parseIdentifierName()
				if p.curIs(lexer.STRING_LIT) {
					path = p.curToken.Literal
					p.nextToken()
				}
			} else if p.curIs(lexer.STRING_LIT) {
				path = p.curToken.Literal
				p.nextToken()
			} else {
				p.diags.Error(p.curToken.Pos, "导入路径必须是字符串字面量，得到 %s",
					tokenTypeName(p.curToken.Type))
				p.nextToken()
				continue
			}

			if entryCount == 0 {
				stmt.Path = path
				stmt.Alias = alias
			} else {
				p.pendingImports = append(p.pendingImports, &ImportStmt{
					nodeBase: nodeBase{ID: p.idGen.Next(), Pos: entryPos},
					Path:     path,
					Alias:    alias,
				})
			}
			entryCount++

			if firstEntry {
				if startLine == openLine {
					mode = impModeSingle
				} else {
					mode = impModeMulti
				}
				firstEntry = false
			} else {
				sameLine := startLine == prevStartLine
				if sameLine && !sawComma {
					p.diags.Error(entryPos, "单行导入列表的导入项之间必须用逗号分隔")
				}
				if !sameLine && sawComma {
					p.diags.Error(entryPos, "多行导入列表的导入项之间不能用逗号分隔")
				}
				if (sameLine && mode != impModeSingle) || (!sameLine && mode != impModeMulti) {
					p.diags.Error(entryPos,
						"导入列表不能混用单行（逗号）与多行（换行）分隔")
				}
			}
			prevStartLine = startLine
			sawComma = false

			if p.curToken.Pos == before && !p.curIs(lexer.COMMA) {
				p.nextToken()
			}
		}

		if p.curIs(lexer.RPAREN) {
			if mode == impModeMulti && p.prevToken.Pos.Line >= p.curToken.Pos.Line {
				p.diags.Error(p.curToken.Pos, "多行导入列表的 ')' 必须独占一行")
			}
			p.nextToken() // 跳过 )
		}
	} else if p.curIs(lexer.IDENT) {
		// 别名形式: impt alias "path"
		alias := &Identifier{nodeBase: nodeBase{ID: p.idGen.Next(), Pos: p.curToken.Pos}, Value: p.curToken.Literal}
		stmt.Alias = alias
		p.nextToken()
		if p.curIs(lexer.STRING_LIT) {
			stmt.Path = p.curToken.Literal
			p.nextToken()
		}
	}
	return stmt
}

// parseValStmt 解析值声明
func (p *Parser) parseValStmt() *ValStmt {
	stmt := &ValStmt{}
	stmt.ID = p.idGen.Next()
	stmt.Pos = p.curToken.Pos
	p.nextToken() // 跳过 val

	// 检查 mut
	if p.curIs(lexer.MUT) {
		stmt.IsMut = true
		p.nextToken()
	}

	// 解析名称列表 (支持 val x, y := ...)
	stmt.Names = append(stmt.Names, p.parseIdentifierName())
	for p.curIs(lexer.COMMA) {
		p.nextToken()
		stmt.Names = append(stmt.Names, p.parseIdentifierName())
	}

	// 可选类型标注。唯一合法形式（val.md）：`val 名称 类型 = 值`
	// 例如 `val PI float64 = 3.14159`、`val ch Chan<int> = chan.new(4)`。
	// 冒号形式 `val 名称: 类型` **禁止**——解析器显式报错（不是别名）。
	hasType := false
	if p.curIs(lexer.COLON) {
		p.diags.Error(p.curToken.Pos,
			"val 类型标注必须使用空格形式（如 'val x int = 1'），禁止冒号")
		// 恢复：吃掉冒号与类型，尽量继续解析后续语句
		p.nextToken()
		p.parseTypeName()
		hasType = true
	} else if isTypeStartToken(p.curToken.Type) {
		// 空格形式：一个类型标注作用于所有名称（多名称各自持独立节点）
		typ := p.parseTypeName()
		for range stmt.Names {
			cp := *typ
			stmt.Types = append(stmt.Types, &cp)
		}
		hasType = true
		// 显式类型必须用 '='；不能与 ':=' 混用（val.md §2）
		if p.curIs(lexer.COLON_EQ) {
			p.diags.Error(p.curToken.Pos,
				"显式类型初始化必须使用 '='，不能与 ':=' 混用")
		}
	}

	// 初始化值
	if p.curIs(lexer.COLON_EQ) || p.curIs(lexer.ASSIGN) {
		// 无类型标注只能用 ':=' 做类型推断（val.md §1/§3）
		if !hasType && p.curIs(lexer.ASSIGN) {
			p.diags.Error(p.curToken.Pos,
				"无类型标注的声明必须使用 ':=' 进行类型推断")
		}
		p.nextToken()
		stmt.Values = append(stmt.Values, p.parseExpr(LOWEST))
		for p.curIs(lexer.COMMA) {
			p.nextToken()
			stmt.Values = append(stmt.Values, p.parseExpr(LOWEST))
		}
	}

	// 零值声明（类型系统 §7）必须写类型；既无类型又无初始值无法确定类型。
	if len(stmt.Values) == 0 && !hasType {
		p.diags.Error(stmt.Pos, "val 声明需要初始值或类型标注")
	}

	return stmt
}

// parseThreadLocalStmt 解析线程局部变量声明（文档 19_unsafe.md §5.5）：
//
//	thread_local mut 名称 类型 [= 常量]
//
// 语法上是 val 声明的前缀修饰：复用 parseValStmt 的主体，只多吃一个
// `thread_local` 关键字并置 IsThreadLocal。
func (p *Parser) parseThreadLocalStmt() *ValStmt {
	pos := p.curToken.Pos
	// 不前进：parseValStmt 开头会 nextToken 跳过当前记号（此处是
	// thread_local），之后照常识别 mut/名称/类型。
	if !p.peekIs(lexer.MUT) {
		p.diags.Error(pos, "thread_local 变量必须声明为 mut（线程局部状态天然可变）")
	}
	stmt := p.parseValStmt()
	if stmt != nil {
		stmt.IsThreadLocal = true
		stmt.Pos = pos
	}
	return stmt
}

// parseThreadLocalAsStmt 解析 thread_local_as("符号名") mut 名字 类型（§5.5.1）。
//
// 与 thread_local 的唯一区别是显式给出链接符号名，供 C 侧以稳定的
// extern 名读写该 TLS 变量（迁移期两侧共享状态）。只允许标准库使用。
func (p *Parser) parseThreadLocalAsStmt() *ValStmt {
	pos := p.curToken.Pos
	p.nextToken() // 跳过 thread_local_as 关键字，进入 ( 符号名 ) 部分
	if !p.curIs(lexer.LPAREN) {
		p.diags.Error(p.curToken.Pos, "thread_local_as 后必须跟括号里的链接符号名字符串")
		return nil
	}
	p.nextToken() // 跳过 (
	abi := ""
	if p.curToken.Type == lexer.STRING_LIT {
		abi = p.curToken.Literal
		p.nextToken()
	} else {
		p.diags.Error(p.curToken.Pos, "thread_local_as 的符号名必须是字符串字面量")
	}
	if !p.curIs(lexer.RPAREN) {
		p.diags.Error(p.curToken.Pos, "thread_local_as 的符号名后必须是 ')'")
	} else {
		p.nextToken()
	}
	if !p.curIs(lexer.MUT) {
		p.diags.Error(p.curToken.Pos, "thread_local_as 变量必须声明为 mut（线程局部状态天然可变）")
	}
	// parseValStmt 期望从 `val`（或与 val 等价的修饰位）开始并自行 nextToken，
	// 此处当前 token 是 mut：直接消费 mut 的语义（IsMut=true）再走主体。
	stmt := p.parseValStmt()
	if stmt != nil {
		stmt.IsMut = true // thread_local_as 必然是 mut
		stmt.IsThreadLocal = true
		stmt.ThreadLocalABIName = abi
		stmt.Pos = pos
	}
	return stmt
}

// parseFnStmt 解析函数声明
func (p *Parser) parseFnStmt() *FnStmt {
	stmt := &FnStmt{}
	stmt.ID = p.idGen.Next()
	stmt.Pos = p.curToken.Pos
	p.nextToken() // 跳过 fn

	// 检查接收者 (impl 块中)
	// 唯一合法形式：fn self method() / fn self mut method()（空格形式）
	// 括号形式与点号形式会报错（保留解析以继续后续检查）。
	if p.curIs(lexer.LPAREN) {
		p.diags.Error(p.curToken.Pos,
			"方法接收者必须使用空格形式（如 'fn self Method()'），禁止括号/点号写法")
		p.nextToken()
		recvName := p.parseIdentifierName()
		recvType := p.parseTypeName()
		isMut := false
		if p.curIs(lexer.RPAREN) {
			p.nextToken()
		}
		if p.curIs(lexer.DOT) {
			p.nextToken()
		}
		stmt.Name = p.parseIdentifierName()
		stmt.Receiver = &Receiver{Name: recvName, TypeName: recvType, IsMut: isMut}
	} else if p.curIs(lexer.IDENT) && p.peekIs(lexer.DOT) {
		// fn self.method() 形式（禁止）
		p.diags.Error(p.curToken.Pos,
			"方法接收者必须使用空格形式（如 'fn self Method()'），禁止点号写法")
		recvName := p.parseIdentifierName()
		p.nextToken() // 跳过 .
		stmt.Name = p.parseIdentifierName()
		stmt.Receiver = &Receiver{Name: recvName, TypeName: &Identifier{Value: "self"}, IsMut: false}
	} else if p.curIs(lexer.IDENT) && (p.peekIs(lexer.IDENT) || p.peekIs(lexer.MUT)) {
		// fn self method() 或 fn self mut method() 形式
		recvName := p.parseIdentifierName()
		isMut := false
		if p.curIs(lexer.MUT) {
			isMut = true
			p.nextToken()
		}
		stmt.Name = p.parseIdentifierName()
		stmt.Receiver = &Receiver{Name: recvName, TypeName: &Identifier{Value: "self"}, IsMut: isMut}
	} else {
		stmt.Name = p.parseIdentifierName()
	}

	// 泛型类型参数 <T, U>
	if p.curIs(lexer.LT) {
		stmt.TypeParams = p.parseTypeParams()
	}

	// 参数列表
	if p.curIs(lexer.LPAREN) {
		openLine := p.curToken.Pos.Line
		p.nextToken()
		if !p.curIs(lexer.RPAREN) {
			stmt.Params = p.parseParamList(openLine)
		}
		if p.curIs(lexer.RPAREN) {
			p.nextToken() // 跳过 )
		} else {
			// 参数表出错：恢复到函数体 {，保住函数体的解析
			// （此前无条件消费下一 token，会把函数体的 { 吃掉，导致整个函数体级联误报）
			// 停在 { 视为参数表已结束（内层已报过错），不再重复报 "期望 ')'"
			if !p.curIs(lexer.LBRACE) {
				p.diags.Error(p.curToken.Pos, "期望 ')', 得到 %s", tokenTypeName(p.curToken.Type))
			}
			for !p.curIs(lexer.LBRACE) && !p.curIs(lexer.EOF) &&
				!p.curIs(lexer.FN) && !p.curIs(lexer.STRUCT) && !p.curIs(lexer.IMPL) {
				p.nextToken()
			}
		}
	} else {
		// 参数列表不可省略：无参也必须写 ()
		p.diags.Error(p.curToken.Pos, "函数 '%s' 缺少参数列表 '()'", stmt.Name.Value)
	}

	// 返回类型（支持多返回值：(int, int) 或单返回值：int）
	if p.curIs(lexer.COLON) {
		p.nextToken()
		if p.curIs(lexer.LPAREN) {
			// 多返回值: (int, int)；分隔规则同 block_syntax.md 5.8
			stmt.ReturnTypes = append(stmt.ReturnTypes, p.parseReturnTypeGroup()...)
		} else {
			// 单返回值: int
			stmt.ReturnTypes = append(stmt.ReturnTypes, p.parseTypeName())
		}
	}

	// 错误类型（!XXX 或 !A !B 多个错误类型）
	if p.curIs(lexer.NOT) {
		p.nextToken() // 跳过 !
		firstType := p.parseTypeExpr()
		// 检查是否有多个错误类型 !A !B
		if p.curIs(lexer.NOT) {
			// 多个错误类型：收集所有类型
			types := []*Identifier{}
			if id, ok := firstType.(*Identifier); ok {
				types = append(types, id)
			}
			for p.curIs(lexer.NOT) {
				p.nextToken() // 跳过 !
				t := p.parseTypeExpr()
				if id, ok := t.(*Identifier); ok {
					types = append(types, id)
				}
			}
			stmt.ErrorType = &UnionTypeExpr{Types: types}
		} else {
			// 单一错误类型：!XXX
			stmt.ErrorType = firstType
		}
	}

	// 函数体（单行或多行均可，见 block_syntax.md §3）
	if p.curIs(lexer.LBRACE) {
		// view! 的展开需要知道返回类型的消息参数 M（soar.View<Msg> / soar.Node<Msg>）。
		savedMsg, savedKind := p.viewMsgType, p.viewKind
		p.viewMsgType, p.viewKind = viewReturnTypeParam(stmt.ReturnTypes)
		stmt.Body = p.parseBlockStmtOpt(false, "fn")
		p.viewMsgType, p.viewKind = savedMsg, savedKind
	}

	return stmt
}

// parseReturnTypeGroup 解析括号形式的返回类型组 `(T1, T2, ...)`。
// 进入括号即代表多返回值语法：至少需要 2 个返回类型（用户 2026-10-27 决定），
// `: (int)` 与 `: ()` 均为编译错误。当前 token 必须是 '('。
func (p *Parser) parseReturnTypeGroup() []*Identifier {
	var types []*Identifier
	openPos := p.curToken.Pos
	openLine := p.curToken.Pos.Line
	p.nextToken() // 跳过 (
	const (
		retModeUnknown = 0
		retModeSingle  = 1
		retModeMulti   = 2
	)
	mode := retModeUnknown
	prevStartLine := 0
	firstType := true
	sawComma := false
	for !p.curIs(lexer.RPAREN) && !p.curIs(lexer.EOF) {
		for p.curIs(lexer.COMMA) {
			sawComma = true
			p.nextToken()
		}
		if p.curIs(lexer.RPAREN) || p.curIs(lexer.EOF) {
			if sawComma && mode == retModeMulti {
				p.diags.Error(p.curToken.Pos, "多行返回类型的类型之间不能用逗号分隔")
			}
			break
		}
		startLine := p.curToken.Pos.Line
		before := p.curToken.Pos
		types = append(types, p.parseTypeName())
		if firstType {
			if startLine == openLine {
				mode = retModeSingle
			} else {
				mode = retModeMulti
			}
			firstType = false
		} else {
			sameLine := startLine == prevStartLine
			if sameLine && !sawComma {
				p.diags.Error(p.curToken.Pos, "单行返回类型的类型之间必须用逗号分隔")
			}
			if !sameLine && sawComma {
				p.diags.Error(p.curToken.Pos, "多行返回类型的类型之间不能用逗号分隔")
			}
			if (sameLine && mode != retModeSingle) || (!sameLine && mode != retModeMulti) {
				p.diags.Error(p.curToken.Pos,
					"返回类型列表不能混用单行（逗号）与多行（换行）分隔")
			}
		}
		prevStartLine = startLine
		sawComma = false
		if p.curToken.Pos == before && !p.curIs(lexer.COMMA) {
			p.nextToken()
		}
	}
	if p.curIs(lexer.RPAREN) {
		if mode == retModeMulti && p.prevToken.Pos.Line >= p.curToken.Pos.Line {
			p.diags.Error(p.curToken.Pos, "多行返回类型的 ')' 必须独占一行")
		}
		p.nextToken() // 跳过 )
	}
	switch len(types) {
	case 0:
		p.diags.Error(openPos, "返回类型列表不能为空：括号形式至少需要 2 个返回类型")
	case 1:
		p.diags.Error(types[0].GetPos(),
			"括号形式至少需要 2 个返回类型（单个返回值请直接写 ': int'）")
	}
	return types
}

// parseIntrinsicStmt 解析 intrinsic 函数声明
func (p *Parser) parseIntrinsicStmt() *FnStmt {
	p.nextToken() // 跳过 intrinsic
	stmt := p.parseFnStmt()
	if stmt != nil {
		stmt.IsIntrinsic = true
	}
	return stmt
}

// parseExternStmt 解析 extern 声明（文档 01_语法/20_extern.md）：
//   - extern fn 名称(参数) : 返回类型   外部函数（无函数体）
//   - extern val 名称 类型              只读外部全局变量
//   - extern mut 名称 类型              可写外部全局变量
//   - extern type 名称                  不透明外部句柄（C 侧类型）
// 共同点：由外部（C）定义、声明名即链接符号名。
func (p *Parser) parseExternStmt() Stmt {
	kwPos := p.curToken.Pos
	p.nextToken() // 跳过 extern
	// extern val / extern mut：外部全局变量声明（§9）
	if p.curIs(lexer.VAL) || p.curIs(lexer.MUT) {
		return p.parseExternVar(kwPos)
	}
	// extern type 名称：不透明外部句柄（C 侧类型）。
	if p.curIs(lexer.TYPE) {
		p.nextToken() // 跳过 type
		ts := &ExternTypeStmt{}
		ts.ID = p.idGen.Next()
		ts.Pos = kwPos
		ts.Name = p.parseIdentifierName()
		return ts
	}
	// extern struct 名称 { ... }：C 布局结构体（文档 20_extern.md §16）。
	if p.curIs(lexer.STRUCT) {
		ss := p.parseStructStmt()
		if ss != nil {
			ss.IsExtern = true
			ss.Pos = kwPos
		}
		return ss
	}
	stmt := p.parseFnStmt()
	if stmt == nil {
		return nil
	}
	stmt.IsExtern = true
	if stmt.Body != nil {
		p.diags.Error(kwPos,
			"extern 函数不能有函数体（外部符号由 C 提供实现）")
		stmt.Body = nil
	}
	if stmt.Receiver != nil {
		p.diags.Error(kwPos, "extern 函数不能作为 impl 方法（必须是顶层声明）")
	}
	if stmt.ErrorType != nil {
		p.diags.Error(kwPos, "extern 函数不能声明错误类型 '!E'（外部函数没有 Nsoar 错误语义）")
	}
	if len(stmt.TypeParams) > 0 {
		p.diags.Error(kwPos, "extern 函数不能是泛型")
	}
	return stmt
}

// parseExternVar 解析 `extern val 名称 类型` / `extern mut 名称 类型`（§9）。
//
// 外部全局变量声明：无初始化器（由 C 定义），声明名即链接符号名。
// 当前 token 是 val 或 mut。
func (p *Parser) parseExternVar(kwPos core.SourcePos) Stmt {
	stmt := &ValStmt{}
	stmt.ID = p.idGen.Next()
	stmt.Pos = kwPos
	stmt.IsExtern = true
	if p.curIs(lexer.MUT) {
		stmt.IsMut = true
	}
	p.nextToken() // 跳过 val / mut

	stmt.Names = append(stmt.Names, p.parseIdentifierName())
	// 外部变量必须且只能有一个名字（符号名唯一）
	for p.curIs(lexer.COMMA) {
		p.diags.Error(p.curToken.Pos, "extern 变量声明只能有一个名称")
		p.nextToken()
		stmt.Names = append(stmt.Names, p.parseIdentifierName())
	}

	// 类型标注必须用空格形式，且**必须写**（外部符号的 ABI 宽度由它决定）
	if p.curIs(lexer.COLON) {
		p.diags.Error(p.curToken.Pos,
			"extern 变量类型标注必须使用空格形式（如 'extern val stdout ptr'），禁止冒号")
		p.nextToken()
		stmt.Types = append(stmt.Types, p.parseTypeName())
	} else if isTypeStartToken(p.curToken.Type) {
		stmt.Types = append(stmt.Types, p.parseTypeName())
	} else {
		p.diags.Error(kwPos, "extern 变量声明必须写类型（如 'extern val stdout ptr'）")
	}

	// 无初始化器：初始化器与「外部定义」互斥。
	if p.curIs(lexer.ASSIGN) || p.curIs(lexer.COLON_EQ) {
		p.diags.Error(p.curToken.Pos,
			"extern 变量不能有初始化器（外部符号由 C 定义，Nsoar 只声明其存在）")
		p.nextToken()
		stmt.Values = append(stmt.Values, p.parseExpr(LOWEST))
	}
	return stmt
}

// parseStructStmt 解析结构体声明
func (p *Parser) parseStructStmt() *StructStmt {
	stmt := &StructStmt{}
	stmt.ID = p.idGen.Next()
	stmt.Pos = p.curToken.Pos
	// 结构体类型仅允许包级声明（块内声明无法在后续作用域正确解析）
	if p.blockDepth > 0 {
		p.diags.Error(p.curToken.Pos, "struct 只能定义在包级作用域")
	}
	p.nextToken() // 跳过 struct

	stmt.Name = p.parseIdentifierName()

	// 泛型类型参数 <T, U>
	if p.curIs(lexer.LT) {
		stmt.TypeParams = p.parseTypeParams()
	}

	if p.curIs(lexer.LBRACE) {
		// struct 定义仅多行（block_syntax.md 4.4）：
		//   '{' 后必须换行，每个字段独占一行（用换行分隔、不写逗号），'}' 独占一行。
		openLine := p.curToken.Pos.Line
		openPos := p.curToken.Pos
		p.nextToken()
		prevStartLine := 0
		seenFields := make(map[string]bool)
		for !p.curIs(lexer.RBRACE) && !p.curIs(lexer.EOF) {
			// 如果当前 token 不是标识符，跳过以避免无限循环
			if !p.curIs(lexer.IDENT) {
				p.nextToken()
				continue
			}
			fieldPos := p.curToken.Pos
			startLine := fieldPos.Line
			if len(stmt.Fields) == 0 && startLine == openLine {
				p.diags.Error(fieldPos, "struct 定义的 '{' 后必须换行")
			} else if len(stmt.Fields) > 0 && startLine == prevStartLine {
				p.diags.Error(fieldPos, "struct 定义的每个字段必须独占一行")
			}
			fieldName := p.parseIdentifierName()
			if fieldName != nil {
				if seenFields[fieldName.Value] {
					p.diags.Error(fieldPos, "结构体字段 '%s' 重复", fieldName.Value)
				}
				seenFields[fieldName.Value] = true
			}
			// 字段类型必须使用空格形式（struct.md：`x int`）；冒号写法禁止
			if p.curIs(lexer.COLON) {
				p.diags.Error(p.curToken.Pos,
					"结构体字段类型必须使用空格形式（如 'x int'），禁止冒号")
				p.nextToken()
			}
			fieldType := p.parseTypeName()
			stmt.Fields = append(stmt.Fields, StructFieldDef{Name: fieldName, Type: fieldType})
			prevStartLine = startLine
			if p.curIs(lexer.ASSIGN) {
				// 字段不写初始值（未提供的字段自动取零值，07_struct.md §2）
				p.diags.Error(p.curToken.Pos, "struct 字段不能写初始值（未提供的字段自动取零值）")
				initLine := p.curToken.Pos.Line
				for !p.curIs(lexer.EOF) && !p.curIs(lexer.RBRACE) &&
					p.curToken.Pos.Line == initLine {
					p.nextToken()
				}
			}
			if p.curIs(lexer.COMMA) {
				p.diags.Error(p.curToken.Pos, "struct 定义的字段之间不能用逗号分隔")
				p.nextToken()
			}
			if p.curIs(lexer.SEMICOLON) {
				p.rejectSemicolon()
			}
		}
		if p.curIs(lexer.EOF) {
			p.missingClose(openPos, "struct 定义", "}")
		}
		if p.curIs(lexer.RBRACE) {
			// 空结构体同样必须多行：`struct E { }` 的 '}' 与 '{' 同行
			if p.prevToken.Pos.Line == p.curToken.Pos.Line {
				p.diags.Error(p.curToken.Pos, "struct 定义的 '}' 必须独占一行")
			}
			p.nextToken()
		}
	}

	return stmt
}

// parseTypeAliasStmt 解析类型别名声明
func (p *Parser) parseTypeAliasStmt() *TypeAliasStmt {
	stmt := &TypeAliasStmt{}
	stmt.ID = p.idGen.Next()
	stmt.Pos = p.curToken.Pos
	p.nextToken() // 跳过 type

	stmt.Name = p.parseIdentifierName()
	stmt.Target = p.parseTypeName()

	return stmt
}

// parseInterfaceStmt 解析接口声明
func (p *Parser) parseInterfaceStmt() *InterfaceStmt {
	stmt := &InterfaceStmt{}
	stmt.ID = p.idGen.Next()
	stmt.Pos = p.curToken.Pos
	p.nextToken() // 跳过 interface

	stmt.Name = p.parseIdentifierName()

	// 接口嵌入：interface X : Y —— V1 不支持，明确诊断并跳到主体
	if p.curIs(lexer.COLON) {
		p.diags.Error(p.curToken.Pos, "V1 不支持接口嵌入（interface X : Y）")
		for !p.curIs(lexer.LBRACE) && !p.curIs(lexer.EOF) {
			p.nextToken()
		}
	}

	if p.curIs(lexer.LBRACE) {
		openPos := p.curToken.Pos
		p.nextToken()
		for !p.curIs(lexer.RBRACE) && !p.curIs(lexer.EOF) {
			if p.curIs(lexer.FN) {
				methodSig := p.parseMethodSig()
				if methodSig != nil {
					stmt.Methods = append(stmt.Methods, *methodSig)
				}
			} else {
				p.diags.Error(p.curToken.Pos, "接口成员只允许方法签名（fn 名称(...) [: 返回类型]）")
				p.nextToken()
			}
		}
		if p.curIs(lexer.EOF) {
			p.missingClose(openPos, "interface 定义", "}")
		}
		if p.curIs(lexer.RBRACE) {
			p.nextToken()
		}
	}

	return stmt
}

// parseEnumStmt 解析枚举声明
//
// 枚举规范 §3.1 的两套布局：
//   - 多行模式：'{' 后换行、每个选项独占一行、选项之间不用 ','、'}' 独占一行
//   - 单行模式：'{' 与 '}' 同一行，选项之间必须用 ',' 分隔
//
// 另外要求：选项至少 1 个、同一枚举内选项不能重名。
func (p *Parser) parseEnumStmt() *EnumStmt {
	stmt := &EnumStmt{}
	// 枚举类型仅允许包级声明（块内声明无法在后续作用域正确解析）
	if p.blockDepth > 0 {
		p.diags.Error(p.curToken.Pos, "enum 只能定义在包级作用域")
	}
	stmt.ID = p.idGen.Next()
	stmt.Pos = p.curToken.Pos
	p.nextToken() // 跳过 enum

	stmt.Name = p.parseIdentifierName()

	// 泛型类型参数 <T, U: Constraint>（D380）：enum Tree<T> { ... }
	if p.curIs(lexer.LT) {
		stmt.TypeParams = p.parseTypeParams()
	}

	if !p.curIs(lexer.LBRACE) {
		p.diags.Error(p.curToken.Pos, "枚举定义期望 '{'")
		return stmt
	}
	openLine := p.curToken.Pos.Line
	openPos := p.curToken.Pos
	p.nextToken() // 跳过 {

	// 逐项收集：记录每个选项所在行，以及它前面是否出现过逗号。
	type enumEntry struct {
		decl       *EnumVariantDecl
		line       int
		afterComma bool
	}
	var entries []enumEntry
	commaPos := []core.SourcePos{}
	pendingComma := false

	for !p.curIs(lexer.RBRACE) && !p.curIs(lexer.EOF) {
		switch {
		case p.curIs(lexer.IDENT):
			identLine := p.curToken.Pos.Line
			decl := &EnumVariantDecl{Name: p.parseIdentifierName()}
			// 可选载荷：`Circle(radius int, label string)`
			if p.curIs(lexer.LPAREN) {
				decl.Fields = p.parseEnumPayloadFields()
			}
			entries = append(entries, enumEntry{
				decl:       decl,
				line:       identLine,
				afterComma: pendingComma,
			})
			pendingComma = false
		case p.curIs(lexer.COMMA):
			commaPos = append(commaPos, p.curToken.Pos)
			pendingComma = true
			p.nextToken()
		default:
			p.diags.Error(p.curToken.Pos, "枚举选项必须是标识符")
			p.nextToken()
		}
	}

	closeLine := p.curToken.Pos.Line
	singleLine := closeLine == openLine

	// 至少 1 个选项（枚举规范 §3.1）
	if len(entries) == 0 {
		p.diags.Error(p.curToken.Pos, "枚举至少需要 1 个选项")
	}

	// 同一枚举内选项不能重复（枚举规范 §3.1）
	seen := make(map[string]bool, len(entries))
	for _, e := range entries {
		if e.decl == nil || e.decl.Name == nil {
			continue
		}
		if seen[e.decl.Name.Value] {
			p.diags.Error(e.decl.Name.GetPos(), "枚举选项 '%s' 重复", e.decl.Name.Value)
			continue
		}
		seen[e.decl.Name.Value] = true
		stmt.Variants = append(stmt.Variants, e.decl.Name)
		stmt.Decls = append(stmt.Decls, e.decl)
	}

	if singleLine {
		// 单行模式：选项之间必须用 ',' 分隔；不允许前导/尾随逗号
		if len(entries) > 0 && entries[0].afterComma {
			p.diags.Error(entries[0].decl.Name.GetPos(), "枚举不能在第一个选项之前使用逗号")
		}
		for i := 1; i < len(entries); i++ {
			if !entries[i].afterComma {
				p.diags.Error(entries[i].decl.Name.GetPos(), "单行枚举的选项之间必须用 ',' 分隔")
			}
		}
		if pendingComma {
			p.diags.Error(p.curToken.Pos, "单行枚举不能使用尾随逗号")
		}
	} else {
		// 多行模式：不能用 ','；'{' 后必须换行；每个选项独占一行；'}' 独占一行
		for _, pos := range commaPos {
			p.diags.Error(pos, "多行枚举的选项之间不能用 ',' 分隔")
		}
		if len(entries) > 0 && entries[0].line == openLine {
			p.diags.Error(entries[0].decl.Name.GetPos(), "枚举定义的 '{' 后必须换行")
		}
		for i := 1; i < len(entries); i++ {
			if entries[i].line == entries[i-1].line {
				p.diags.Error(entries[i].decl.Name.GetPos(), "多行枚举的每个选项必须独占一行")
			}
		}
		if len(entries) > 0 && p.curIs(lexer.RBRACE) && p.prevToken.Pos.Line == closeLine {
			p.diags.Error(p.curToken.Pos, "枚举定义的 '}' 必须独占一行")
		}
	}

	if p.curIs(lexer.EOF) {
		p.missingClose(openPos, "枚举定义", "}")
	}

	if p.curIs(lexer.RBRACE) {
		p.nextToken()
	}

	return stmt
}

// parseEnumPayloadFields 解析枚举变体的载荷字段列表：
//
//	Circle(radius int, label string)
//
// 当前 cur 在 '('，返回后 cur 在 ')' 之后。
// 写法与函数参数一致（单行用逗号分隔），载荷字段名参与变体作用域，
// 由 match 的绑定变量对应。
func (p *Parser) parseEnumPayloadFields() []StructFieldDef {
	var fields []StructFieldDef
	// `(` 所在行必须在消费它之前记录：多行/单行形态由「第一个字段是否
	// 与 `(` 同行」判定，跳过 `(` 后再取会拿到字段自身的行，永远判成单行。
	openLine := p.curToken.Pos.Line
	openPos := p.curToken.Pos
	p.nextToken() // 跳过 (
	if p.curIs(lexer.RPAREN) {
		p.nextToken()
		return fields // `Variant()`：显式空载荷
	}

	// 布局规则与通用块一致（12_block_syntax.md §6）：
	//   - 单行：字段之间用 `,` 分隔，整块与变体名同行；
	//   - 多行：`(` 后换行、每个字段独占一行、字段间**不写逗号**、
	//     `)` 独占一行；两种形态不能混用。
	// 真实 AST 的变体字段多、类型名长，单行会难以阅读，因此多行是必需形态。
	prevLine := 0
	first := true
	sawComma := false
	modeMulti := false

	for !p.curIs(lexer.RPAREN) && !p.curIs(lexer.EOF) {
		startLine := p.curToken.Pos.Line
		if first {
			modeMulti = startLine != openLine
			first = false
		}
		if p.curIs(lexer.COMMA) {
			if modeMulti {
				p.diags.Error(p.curToken.Pos, "多行枚举载荷字段之间不能用逗号分隔")
			} else if prevLine == 0 {
				p.diags.Error(p.curToken.Pos, "枚举载荷字段不能有前导逗号")
			}
			sawComma = true
			p.nextToken()
			continue
		}
		if modeMulti && !first && startLine == prevLine && prevLine != 0 {
			p.diags.Error(p.curToken.Pos, "多行枚举载荷字段必须独占一行")
		}
		if !modeMulti && prevLine != 0 && !sawComma {
			p.diags.Error(p.curToken.Pos, "单行枚举载荷字段之间必须用 ',' 分隔")
		}
		sawComma = false

		before := p.curToken.Pos
		name := p.parseIdentifierName()
		if p.curIs(lexer.COLON) {
			p.diags.Error(p.curToken.Pos,
				"枚举载荷字段类型必须使用空格形式（如 'radius int'），禁止冒号")
			p.nextToken()
		}
		typ := p.parseTypeName()
		fields = append(fields, StructFieldDef{Name: name, Type: typ})
		// 名字/类型解析失败时两者都可能不消费 token（如 `V(1)`），
		// 必须强制推进，否则循环在同一 token 上无限报错。
		if p.curToken.Pos == before {
			p.diags.Error(p.curToken.Pos, "枚举载荷字段需要 '名字 类型'")
			p.nextToken()
		}
		prevLine = startLine
	}
	if sawComma && !p.curIs(lexer.RPAREN) {
		// 尾随逗号：已在上面报过前导/重复，这里只兜住最后一个
	}
	if p.curIs(lexer.EOF) {
		p.missingClose(openPos, "枚举载荷", ")")
	}
	closeLine := p.curToken.Pos.Line
	if modeMulti && p.curIs(lexer.RPAREN) && prevLine == closeLine {
		p.diags.Error(p.curToken.Pos, "多行枚举载荷的 ')' 必须独占一行")
	}
	if !modeMulti && p.curIs(lexer.RPAREN) && closeLine != openLine {
		p.diags.Error(p.curToken.Pos, "单行枚举载荷必须写在一行内（')' 不能换行）")
	}
	if p.curIs(lexer.RPAREN) {
		p.nextToken()
	}
	return fields
}

// parseMethodSig 解析方法签名（接口中的方法声明）
func (p *Parser) parseMethodSig() *MethodSig {
	sig := &MethodSig{}
	p.nextToken() // 跳过 fn

	sig.Name = p.parseIdentifierName()

	// 参数列表
	if p.curIs(lexer.LPAREN) {
		openLine := p.curToken.Pos.Line
		p.nextToken()
		if !p.curIs(lexer.RPAREN) {
			sig.Params = p.parseParamList(openLine)
		}
		p.nextToken() // 跳过 )
	}

	// 返回类型
	if p.curIs(lexer.COLON) {
		p.nextToken()
		sig.ReturnType = p.parseTypeName()
	}

	// 接口方法只允许签名，不允许方法体
	if p.curIs(lexer.LBRACE) {
		p.diags.Error(p.curToken.Pos, "接口方法只允许签名，不能有方法体")
		depth := 0
		for !p.curIs(lexer.EOF) {
			if p.curIs(lexer.LBRACE) {
				depth++
			} else if p.curIs(lexer.RBRACE) {
				depth--
				if depth == 0 {
					p.nextToken()
					break
				}
			}
			p.nextToken()
		}
	}

	return sig
}

// parseImplStmt 解析 impl 块
func (p *Parser) parseImplStmt() *ImplStmt {
	stmt := &ImplStmt{}
	stmt.ID = p.idGen.Next()
	stmt.Pos = p.curToken.Pos
	p.nextToken() // 跳过 impl

	// 泛型类型参数 <T, U>（impl<T> 形式）
	if p.curIs(lexer.LT) {
		stmt.TypeParams = p.parseTypeParams()
	}

	// 解析结构体名（可能包含泛型参数：Result<T>）
	// 支持内置类型：int, float, bool, string
	var structName string
	if p.curToken.Type.IsTypeKeyword() {
		structName = p.curToken.Literal
		p.nextToken()
	} else {
		structName = p.parseIdentifierName().Value
	}
	if p.curIs(lexer.LT) {
		// 泛型结构体名：Result<T>
		p.nextToken() // 跳过 <
		typeArgs := []string{p.parseTypeName().Value}
		for p.curIs(lexer.COMMA) {
			p.nextToken()
			typeArgs = append(typeArgs, p.parseTypeName().Value)
		}
		if !p.closeGenericArgs() {
			p.diags.Error(p.curToken.Pos, "泛型参数期望 '>', 得到 %s", tokenTypeName(p.curToken.Type))
		}
		structName += "<" + typeArgs[0]
		for _, a := range typeArgs[1:] {
			structName += "," + a
		}
		structName += ">"
	}
	stmt.StructName = &Identifier{nodeBase: nodeBase{ID: p.idGen.Next(), Pos: p.curToken.Pos}, Value: structName}

	// 解析接口关联：impl Type : Interface { ... }
	// 接口可写包限定名：impl Type : pkg.Interface
	if p.curIs(lexer.COLON) {
		p.nextToken() // 跳过 :
		stmt.Interface = p.parseQualifiedName()
		// 一个类型实现多个接口：impl T : A, B —— V1 不支持
		if p.curIs(lexer.COMMA) {
			p.diags.Error(p.curToken.Pos, "V1 不支持一个类型实现多个接口（impl T : A, B）")
			for !p.curIs(lexer.LBRACE) && !p.curIs(lexer.EOF) {
				p.nextToken()
			}
		}
	}

	if p.curIs(lexer.LBRACE) {
		// impl 块仅多行（block_syntax.md 4.5）：'{' 后必须换行，'}' 独占一行。
		openLine := p.curToken.Pos.Line
		openPos := p.curToken.Pos
		p.nextToken()
		firstMember := true
		for !p.curIs(lexer.RBRACE) && !p.curIs(lexer.EOF) {
			if p.curIs(lexer.FN) {
				if firstMember && p.curToken.Pos.Line == openLine {
					p.diags.Error(p.curToken.Pos, "impl 块的 '{' 后必须换行")
				}
				firstMember = false
				method := p.parseFnStmt()
				if method != nil {
					stmt.Methods = append(stmt.Methods, method)
				}
			} else {
				p.nextToken()
			}
		}
		if p.curIs(lexer.EOF) {
			p.missingClose(openPos, "impl 块", "}")
		}
		if p.curIs(lexer.RBRACE) {
			// 空 impl 同样必须多行：`impl P { }` 的 '}' 与 '{' 同行
			if p.prevToken.Pos.Line == p.curToken.Pos.Line {
				p.diags.Error(p.curToken.Pos, "impl 块的 '}' 必须独占一行")
			}
			p.nextToken()
		}
	}

	return stmt
}

// parseLinkNameStmt 解析 linkname 函数（文档 20_extern.md §6.1）。
// 语法：linkname("symbol") fn name(...) : T { body }
// 允许换行（`linkname("x")` 与 `fn` 可以分行）。
func (p *Parser) parseLinkNameStmt() *FnStmt {
	kwPos := p.curToken.Pos
	p.nextToken() // 跳过 linkname
	if p.curToken.Type != lexer.LPAREN {
		p.diags.Error(kwPos, "linkname 需要括号中的符号名：linkname(\"sym\")")
		return nil
	}
	p.nextToken()
	if p.curToken.Type != lexer.STRING_LIT {
		p.diags.Error(kwPos, "linkname 的参数必须是字符串字面量")
		return nil
	}
	sym := p.curToken.Literal
	p.nextToken()
	if p.curToken.Type != lexer.RPAREN {
		p.diags.Error(kwPos, "linkname 缺少右括号")
		return nil
	}
	p.nextToken()
	stmt := p.parseFnStmt()
	if stmt == nil {
		return nil
	}
	if sym == "" {
		p.diags.Error(kwPos, "linkname 的符号名不能为空")
		return stmt
	}
	stmt.LinkName = sym
	if stmt.Body == nil {
		p.diags.Error(kwPos, "linkname 函数必须有函数体（它就是实现本身）")
	}
	if stmt.Receiver != nil {
		p.diags.Error(kwPos, "linkname 函数不能是 impl 方法（必须是顶层函数）")
	}
	return stmt
}

// parseEmbedStmt 解析 `embed("glob") val 名字 := 类型`（21_embed.md）。
//
// 编译期文件嵌入：把文件内容变成编译期常量，产物进 .rodata，
// 运行时不需要读磁盘（编译器内核自举 D246 的基础）。
//
// parser 只负责把模式串与 val 声明绑定起来，**不读文件**（parser 不碰 I/O）。
// 读文件在语义层（embed.go），这样 parser 保持纯函数式。
func (p *Parser) parseEmbedStmt() *ValStmt {
	kwPos := p.curToken.Pos
	p.nextToken() // 跳过 embed
	if p.curToken.Type != lexer.LPAREN {
		p.diags.Error(kwPos, "embed 需要括号中的文件模式：embed(\"*.nsr\")")
		p.synchronize()
		return nil
	}
	p.nextToken()
	if p.curToken.Type != lexer.STRING_LIT {
		p.diags.Error(kwPos, "embed 的路径必须是字符串字面量")
		// 必须**消费掉括号内的内容**再同步，否则 `embed(Pattern)` 里的
		// `Pattern )` 会留给外层，`parseValStmt` 拿到 `)` 后 panic。
		for p.curToken.Type != lexer.RPAREN && p.curToken.Type != lexer.EOF {
			p.nextToken()
		}
		if p.curToken.Type == lexer.RPAREN {
			p.nextToken()
		}
		p.synchronize()
		return nil
	}
	pattern := p.curToken.Literal
	p.nextToken()
	if p.curToken.Type != lexer.RPAREN {
		p.diags.Error(kwPos, "embed 缺少右括号")
		p.synchronize()
		return nil
	}
	p.nextToken()
	if p.curToken.Type != lexer.VAL {
		p.diags.Error(kwPos, "embed 之后必须是包级 val 声明")
		p.synchronize()
		return nil
	}
	stmt := p.parseValStmt()
	if stmt == nil {
		return nil
	}
	stmt.EmbedPattern = pattern
	return stmt
}
