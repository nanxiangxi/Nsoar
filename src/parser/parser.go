package parser

import (
	"reflect"
	"Nsoar/core"
	"Nsoar/lexer"
)

// ============================================================================
// Pratt 解析器 — Token 流 → AST
// ============================================================================

// 前缀/中缀解析函数类型
type prefixFn func() Expr

type infixFn func(Expr) Expr

// Parser 语法分析器
type Parser struct {
	tokens    []lexer.Token
	pos       int
	curToken  lexer.Token
	peekToken lexer.Token
	prevToken lexer.Token // 前一个 token（用于上下文判断）
	diags     *core.Diagnostics
	idGen     *core.NodeIDGenerator
	filePath  string

	// Pratt 解析函数表
	prefixFns      map[lexer.TokenType]prefixFn
	infixFns       map[lexer.TokenType]infixFn
	pendingImports []*ImportStmt // 批量导入的待处理导入
	// noStructLit：解析 for-in 遍历表达式时禁止把结尾的 `{` 当作结构体字面量
	noStructLit bool
	// matchShorthand：正在解析 `模式 => 表达式` 无块简写。
	// `=>` 的 `>` 会被 isBlockContext 误判为比较上下文，需要放行结构体字面量
	// （`Direction.Up => Point { x: 1 }`）。
	matchShorthand bool
	// blockDepth 代码块嵌套深度（enum 只允许包级声明）
	blockDepth int
	// chainStartPrev 记录当前正在解析的限定名链（a.b.c）最左标识符之前的 token，
	// 用于判断 `lib.Point { ... }` 是否是结构体字面量（而非 if/for 等代码块）。
	chainStartPrev lexer.Token
	// pendingGT 嵌套泛型（`Box<Box<int>>`）的词法合并 `>>` 欠外层几个 `>`。
	// 一个 RIGHT_SHIFT 关闭两层：内层消费整个 token，把多出来的这一层记在这里，
	// 由外层 closeGenericArgs 立刻取走（D304）。
	pendingGT int
	// view! 展开上下文：当前函数返回类型里的消息类型 M（如 soar.View<Msg> → "Msg"）
	// 与根种类（"View" / "Node"）。空 = 当前不在可展开 view! 的函数体里。
	viewMsgType string
	viewKind    string
}

// Parse 将 Token 序列解析为 AST
func Parse(tokens []lexer.Token, filePath string) (*Program, *core.Diagnostics) {
	p := &Parser{
		tokens:    tokens,
		pos:       0,
		diags:     core.NewDiagnostics(),
		idGen:     core.NewNodeIDGenerator(),
		filePath:  filePath,
		prefixFns: make(map[lexer.TokenType]prefixFn),
		infixFns:  make(map[lexer.TokenType]infixFn),
	}

	// 初始化 curToken 和 peekToken
	p.nextToken()
	p.nextToken()

	// 注册前缀解析函数
	p.registerPrefix(lexer.IDENT, p.parseIdentifier)
	p.registerPrefix(lexer.INT_LIT, p.parseIntLiteral)
	// 字符字面量的 Literal 是十进制数值（lexer 已解码），与整数走同一路径。
	p.registerPrefix(lexer.CHAR_LIT, p.parseIntLiteral)
	p.registerPrefix(lexer.FLOAT_LIT, p.parseFloatLiteral)
	p.registerPrefix(lexer.STRING_LIT, p.parseStringLiteral)
	p.registerPrefix(lexer.KW_TRUE, p.parseBoolLiteral)
	p.registerPrefix(lexer.KW_FALSE, p.parseBoolLiteral)
	p.registerPrefix(lexer.KW_NIL, p.parseNilLiteral)
	// 数值类型关键字作为前缀 → 类型转换 float(x) / int(f)
	p.registerPrefix(lexer.KW_INT8, p.parseCastExpr)
	p.registerPrefix(lexer.KW_INT16, p.parseCastExpr)
	p.registerPrefix(lexer.KW_INT32, p.parseCastExpr)
	p.registerPrefix(lexer.KW_INT64, p.parseCastExpr)
	p.registerPrefix(lexer.KW_INT128, p.parseCastExpr)
	p.registerPrefix(lexer.KW_UINT8, p.parseCastExpr)
	p.registerPrefix(lexer.KW_UINT16, p.parseCastExpr)
	p.registerPrefix(lexer.KW_UINT32, p.parseCastExpr)
	p.registerPrefix(lexer.KW_UINT64, p.parseCastExpr)
	p.registerPrefix(lexer.KW_UINT128, p.parseCastExpr)
	p.registerPrefix(lexer.KW_FLOAT32, p.parseCastExpr)
	p.registerPrefix(lexer.KW_FLOAT64, p.parseCastExpr)
	p.registerPrefix(lexer.LBRACKET, p.parseArrayLiteral)
	p.registerPrefix(lexer.LBRACE, p.parseMapLiteral)
	p.registerPrefix(lexer.LPAREN, p.parseGroupedExpr)
	p.registerPrefix(lexer.NOT, p.parsePrefixExpr)
	p.registerPrefix(lexer.MINUS, p.parsePrefixExpr)
	p.registerPrefix(lexer.PLUS, p.parsePrefixExpr)
	p.registerPrefix(lexer.IF, p.parseIfExpr)
	p.registerPrefix(lexer.SWITCH, p.parseSwitchAsExpr)
	p.registerPrefix(lexer.MATCH, p.parseMatchAsExpr)
	p.registerPrefix(lexer.YIELD, p.parseYieldExpr)
	p.registerPrefix(lexer.FN, p.parseClosureExpr)
	p.registerPrefix(lexer.SPAWN, p.parseSpawnExpr)
	p.registerPrefix(lexer.SCOPE, func() Expr { return p.parseScopeExpr(false) })
	p.registerPrefix(lexer.TRY_SCOPE, func() Expr { return p.parseScopeExpr(true) })

	// 注册中缀解析函数
	p.registerInfix(lexer.PLUS, p.parseInfixExpr)
	p.registerInfix(lexer.MINUS, p.parseInfixExpr)
	p.registerInfix(lexer.STAR, p.parseInfixExpr)
	p.registerInfix(lexer.SLASH, p.parseInfixExpr)
	p.registerInfix(lexer.MOD, p.parseInfixExpr)
	p.registerInfix(lexer.EQ, p.parseInfixExpr)
	p.registerInfix(lexer.NOT_EQ, p.parseInfixExpr)
	p.registerInfix(lexer.LT, p.parseInfixExpr)
	p.registerInfix(lexer.GT, p.parseInfixExpr)
	p.registerInfix(lexer.LTE, p.parseInfixExpr)
	p.registerInfix(lexer.GTE, p.parseInfixExpr)
	p.registerInfix(lexer.AND, p.parseInfixExpr)
	p.registerInfix(lexer.OR, p.parseInfixExpr)
	p.registerInfix(lexer.BIT_AND, p.parseInfixExpr)
	p.registerInfix(lexer.BIT_OR, p.parseInfixExpr)
	p.registerInfix(lexer.BIT_XOR, p.parseInfixExpr)
	p.registerInfix(lexer.BIT_CLEAR, p.parseInfixExpr)
	p.registerInfix(lexer.LEFT_SHIFT, p.parseInfixExpr)
	p.registerInfix(lexer.RIGHT_SHIFT, p.parseInfixExpr)
	p.registerInfix(lexer.DOT, p.parseInfixExpr)
	p.registerInfix(lexer.BANG_ARROW, p.parseBangArrowExpr)
	p.registerInfix(lexer.LPAREN, p.parseCallExpr)
	p.registerInfix(lexer.LBRACKET, p.parseIndexOrSliceExpr)
	p.registerInfix(lexer.LBRACE, p.parseStructLit)
	p.registerInfix(lexer.ASSIGN, p.parseAssignExpr)
	p.registerInfix(lexer.COLON_EQ, p.parseAssignExpr)

	return p.parseProgram()
}

// nb 生成当前 Token 位置的 nodeBase
func (p *Parser) nb() nodeBase {
	return nodeBase{ID: p.idGen.Next(), Pos: p.curToken.Pos}
}

// --- Token 导航 ---

func (p *Parser) nextToken() {
	p.prevToken = p.curToken
	p.curToken = p.peekToken
	if p.pos < len(p.tokens) {
		p.peekToken = p.tokens[p.pos]
		p.pos++
	} else {
		p.peekToken = lexer.Token{Type: lexer.EOF}
	}
}

func (p *Parser) curIs(t lexer.TokenType) bool { return p.curToken.Type == t }

func (p *Parser) peekIs(t lexer.TokenType) bool { return p.peekToken.Type == t }

// isKeyword 判断 token 类型是否是关键字（允许关键字用作包名等）
func isKeyword(t lexer.TokenType) bool {
	switch t {
	case lexer.PACKAGE, lexer.IMPORT, lexer.TYPE, lexer.STRUCT, lexer.ENUM,
		lexer.INTERFACE, lexer.IMPL, lexer.FN, lexer.INTRINSIC, lexer.EXTERN, lexer.VAL, lexer.IF,
		lexer.SWITCH, lexer.FOR, lexer.BREAK, lexer.CONTINUE, lexer.RETURN, lexer.YIELD,
		lexer.KW_INT8, lexer.KW_INT16, lexer.KW_INT32, lexer.KW_INT64, lexer.KW_INT128,
		lexer.KW_UINT8, lexer.KW_UINT16, lexer.KW_UINT32, lexer.KW_UINT64, lexer.KW_UINT128,
		lexer.KW_FLOAT32, lexer.KW_FLOAT64,
		lexer.KW_BOOL, lexer.KW_STRING,
		lexer.KW_NIL, lexer.KW_TRUE, lexer.KW_FALSE:
		return true
	}
	return false
}

// rejectSemicolon 拒绝分号：Nsoar 以换行分隔语句（val.md §1），
// 分号不是合法分隔符。消费该 token 以便继续解析后续语句。
func (p *Parser) rejectSemicolon() {
	p.diags.Error(p.curToken.Pos, "Nsoar 语句以换行分隔，不能使用分号 ';'")
	p.nextToken()
}

// synchronize 跳过 token 直到语句边界，用于错误恢复
// 语句边界：分号、右花括号、或语句起始关键字
func (p *Parser) synchronize() {
	for !p.curIs(lexer.EOF) {
		// 分号和右花括号是明确的语句边界
		if p.curIs(lexer.SEMICOLON) || p.curIs(lexer.RBRACE) {
			p.nextToken()
			return
		}
		// 语句起始关键字
		switch p.curToken.Type {
		case lexer.PACKAGE, lexer.IMPORT, lexer.FN, lexer.INTRINSIC, lexer.EXTERN,
			lexer.STRUCT, lexer.TYPE, lexer.INTERFACE, lexer.IMPL,
			lexer.VAL, lexer.RETURN, lexer.IF, lexer.SWITCH, lexer.MATCH,
			lexer.FOR, lexer.BREAK, lexer.CONTINUE:
			return
		}
		p.nextToken()
	}
}


// missingClose 在文件于构造内部结束时报告缺少闭合符。
// open 是构造开始位置（'{'/'('/'['/'<' 或关键字），label 用于诊断文本。
func (p *Parser) missingClose(open core.SourcePos, label string, closer string) {
	p.diags.Error(open, "%s缺少 '%s'（文件在 %s 内结束）", label, closer, label)
}


// closeIndex 关闭索引/切片表达式的 ']'；文件在索引内结束时报告。
func (p *Parser) closeIndex(openPos core.SourcePos) {
	if p.curIs(lexer.EOF) {
		p.missingClose(openPos, "索引/切片", "]")
	}
	if p.curIs(lexer.RBRACKET) {
		p.nextToken()
	}
}

// registerPrefix 注册前缀解析函数
func (p *Parser) registerPrefix(t lexer.TokenType, fn prefixFn) {
	p.prefixFns[t] = fn
}

// registerInfix 注册中缀解析函数
func (p *Parser) registerInfix(t lexer.TokenType, fn infixFn) {
	p.infixFns[t] = fn
}

// --- 程序解析 ---

func (p *Parser) parseProgram() (*Program, *core.Diagnostics) {
	prog := &Program{}
	prog.ID = p.idGen.Next()
	prog.Pos = p.curToken.Pos

	// 包声明
	if p.curIs(lexer.PACKAGE) {
		p.nextToken() // 跳过 package
		if p.curIs(lexer.IDENT) || isKeyword(p.curToken.Type) {
			// 允许标识符或关键字作为包名（如 package string）
			prog.PackageName = p.curToken.Literal
			p.nextToken()
		} else {
			p.diags.Error(p.curToken.Pos, "期望包名")
		}
	} else {
		if p.curIs(lexer.ILLEGAL) {
			p.diags.Error(p.curToken.Pos, "源文件开头是非法输入：%s", p.curToken.Literal)
		} else {
			p.diags.Error(p.curToken.Pos, "每个源文件必须包含 package 声明")
		}
	}

	// 解析顶层语句
	const maxErrors = 100
	for !p.curIs(lexer.EOF) {
		// 错误过多时停止解析
		if p.diags.Count() >= maxErrors {
			p.diags.Error(p.curToken.Pos, "错误过多，停止解析")
			break
		}
		if p.curIs(lexer.SEMICOLON) {
			p.rejectSemicolon()
			continue
		}
		if p.curIs(lexer.PACKAGE) {
			p.diags.Error(p.curToken.Pos, "包声明只能出现一次（每个文件一个 package）")
			p.nextToken() // 跳过 package
			if p.curIs(lexer.IDENT) || isKeyword(p.curToken.Type) {
				p.nextToken()
			}
			continue
		}
		stmts := p.parseStmtMulti()
		if len(stmts) > 0 {
			for _, stmt := range stmts {
				// 导入语句单独存储
				if importStmt, ok := stmt.(*ImportStmt); ok {
					prog.Imports = append(prog.Imports, importStmt)
					// 处理批量导入的待处理导入
					if len(p.pendingImports) > 0 {
						prog.Imports = append(prog.Imports, p.pendingImports...)
						p.pendingImports = nil
					}
				} else {
					prog.Stmts = append(prog.Stmts, stmt)
				}
			}
		} else {
			// 解析失败，跳到下一个语句边界
			p.synchronize()
		}
	}

	return prog, p.diags
}

// --- 语句解析 ---

// parseStmtMulti 解析一条「逻辑语句」，返回 0..n 条 AST 语句。
// 块声明有两种形式（设计见 val.md）：
//
//	val ( ... )       块内全部不可变
//	val mut ( ... )   块内全部可变
//
// 均展开为多条 ValStmt。
func (p *Parser) parseStmtMulti() []Stmt {
	if p.curIs(lexer.VAL) {
		if p.peekIs(lexer.LPAREN) {
			return p.parseValBlock(false)
		}
		if p.peekIs(lexer.MUT) && p.peek2Is(lexer.LPAREN) {
			return p.parseValBlock(true)
		}
	}
	st := p.parseStmt()
	if st == nil {
		return nil
	}
	// 典型坑：parseXxx 返回的是具体指针类型（如 *ValStmt）。把 nil 指针
	// 装进 Stmt 接口后接口本身**非 nil**（类型非空、值为 nil），于是上面
	// 的 `st == nil` 检查不到，nil 元素会漏进 AST，语义层 GetPos() 直接
	// 段错误。这里用 reflect 兜住「接口非 nil 但值为 nil」的情况。
	if rv := reflect.ValueOf(st); rv.Kind() == reflect.Ptr && rv.IsNil() {
		return nil
	}
	return []Stmt{st}
}

// peek2Is 判断 cur 之后第二个 token 的类型（peek 再往后一个）
func (p *Parser) peek2Is(t lexer.TokenType) bool {
	return p.pos < len(p.tokens) && p.tokens[p.pos].Type == t
}

// parseValBlock 解析块声明。
//
// 变异性是块级的：blockMut 决定块内所有条目的 IsMut；括号内出现 mut 是错误。
// 条目数：块声明用于批量声明，至少 2 个条目（val.md §2）。
// 分隔规则（val.md §2）：
//   - 单行：条目之间必须用逗号分隔；
//   - 多行：条目之间用换行分隔、不能用逗号；'(' 后必须换行，')' 必须独占一行；
//   - 单行与多行不能混用。
func (p *Parser) parseValBlock(blockMut bool) []Stmt {
	p.nextToken() // 跳过 val
	if blockMut {
		p.nextToken() // 跳过 mut
	}
	if !p.curIs(lexer.LPAREN) {
		p.diags.Error(p.curToken.Pos, "块声明期望 '('，得到 %s", tokenTypeName(p.curToken.Type))
		return nil
	}
	openLine := p.curToken.Pos.Line
	openPos := p.curToken.Pos
	p.nextToken() // 跳过 (

	var out []Stmt
	const (
		modeUnknown = 0
		modeSingle  = 1 // 单行：逗号分隔
		modeMulti   = 2 // 多行：换行分隔
	)
	mode := modeUnknown
	prevStartLine := 0
	firstEntry := true
	firstEntryPos := core.SourcePos{}
	sawComma := false

	for !p.curIs(lexer.RPAREN) && !p.curIs(lexer.EOF) {
		// 分隔符状态：逗号要记录（单行必需 / 多行禁止）
		for p.curIs(lexer.COMMA) {
			sawComma = true
			p.nextToken()
		}
		for p.curIs(lexer.SEMICOLON) {
			p.rejectSemicolon()
		}
		if p.curIs(lexer.RPAREN) || p.curIs(lexer.EOF) {
			// 尾随逗号：单行/多行都不允许
			if sawComma && mode == modeMulti {
				p.diags.Error(p.curToken.Pos, "多行块声明的条目之间不能用逗号分隔")
			} else if sawComma && mode == modeSingle {
				p.diags.Error(p.curToken.Pos, "单行块声明不能使用尾随逗号")
			}
			break
		}
		if firstEntry && sawComma {
			p.diags.Error(p.curToken.Pos, "块声明不能在第一个条目之前使用逗号")
		}

		startLine := p.curToken.Pos.Line
		start := p.curToken.Pos
		stmt := &ValStmt{}
		stmt.ID = p.idGen.Next()
		stmt.Pos = start
		stmt.IsMut = blockMut

		if p.curIs(lexer.MUT) {
			p.diags.Error(p.curToken.Pos,
				"块声明的 mut 必须写在 val 之后（如 'val mut ( ... )'），不能写在括号内")
			p.nextToken()
		}
		before := p.curToken.Pos
		stmt.Names = append(stmt.Names, p.parseIdentifierName())
		// 类型：只允许规范的空格形式；冒号显式报错
		hasType := false
		if p.curIs(lexer.COLON) {
			p.diags.Error(p.curToken.Pos,
				"val 类型标注必须使用空格形式（如 'val x int = 1'），禁止冒号")
			p.nextToken()
			p.parseTypeName()
			hasType = true
		} else if isTypeStartToken(p.curToken.Type) {
			stmt.Types = append(stmt.Types, p.parseTypeName())
			hasType = true
			// 显式类型必须用 '='；不能与 ':=' 混用（val.md §2）
			if p.curIs(lexer.COLON_EQ) {
				p.diags.Error(p.curToken.Pos,
					"显式类型初始化必须使用 '='，不能与 ':=' 混用")
			}
		}
		// 初始化
		if p.curIs(lexer.COLON_EQ) || p.curIs(lexer.ASSIGN) {
			// 无类型标注只能用 ':=' 做类型推断（val.md §2）
			if !hasType && p.curIs(lexer.ASSIGN) {
				p.diags.Error(p.curToken.Pos,
					"无类型标注的声明必须使用 ':=' 进行类型推断")
			}
			p.nextToken()
			stmt.Values = append(stmt.Values, p.parseExpr(LOWEST))
		}
		if len(stmt.Values) == 0 && !hasType {
			p.diags.Error(stmt.Pos, "块声明的每个条目需要初始值或类型标注")
		}

		// 布局/分隔判定：由第一条条目所在行决定单行/多行，后续条目必须
		// 与该形态一致（val.md §2）。
		if firstEntry {
			firstEntryPos = start
			if startLine == openLine {
				mode = modeSingle
			} else {
				mode = modeMulti
			}
			firstEntry = false
		} else if mode == modeSingle {
			if startLine != openLine {
				// 单行形态却换行写后续条目：违反「多行时 '(' 后必须换行」。
				p.diags.Error(firstEntryPos,
					"多行块声明的 '(' 后必须换行（单行块声明必须写在一行内）")
				mode = modeMulti
			} else if !sawComma {
				p.diags.Error(stmt.Pos, "单行块声明的条目之间必须用逗号分隔")
			}
		} else {
			sameLine := startLine == prevStartLine
			if sameLine {
				p.diags.Error(stmt.Pos, "多行块声明的每个条目必须独占一行")
			}
			if sawComma {
				p.diags.Error(stmt.Pos, "多行块声明的条目之间不能用逗号分隔")
			}
		}
		prevStartLine = startLine
		sawComma = false

		out = append(out, stmt)
		// 防御：条目解析完全没前进时强制推进，避免死循环
		if p.curToken.Pos == before && p.curToken.Pos == start {
			p.nextToken()
		}
	}

	if !p.curIs(lexer.RPAREN) {
		return out // EOF：由上层诊断收尾
	}
	// 块声明用于一次声明多个值；单个值应使用普通 val 语法。
	if len(out) < 2 {
		p.diags.Error(openPos,
			"块声明至少需要 2 个条目（单个值请直接使用 'val 名称 := 值'）")
	}
	// 收尾：')' 的位置规则
	closeLine := p.curToken.Pos.Line
	lastEndLine := p.prevToken.Pos.Line
	if mode == modeMulti {
		if lastEndLine >= closeLine {
			p.diags.Error(p.curToken.Pos, "多行块声明的 ')' 必须独占一行")
		}
	} else if mode == modeSingle && closeLine != openLine {
		p.diags.Error(p.curToken.Pos, "单行块声明必须写在一行内（')' 不能换行）")
	}
	p.nextToken() // 跳过 )
	return out
}

// isTypeStartToken 判断 token 是否可能开始一个类型名
func isTypeStartToken(t lexer.TokenType) bool {
	return t == lexer.IDENT || t == lexer.LBRACKET || t == lexer.FN || t.IsTypeKeyword()
}

func (p *Parser) parseStmt() Stmt {
	// 嵌套泛型的 `>>` 欠账（D304）必须在本语句内结清：上一条语句若在
	// 语法错误后提前返回，残留的 pendingGT 会让下一条语句里一个**本该报错**
	// 的缺失 `>` 被静默吞掉。
	p.pendingGT = 0
	switch p.curToken.Type {
	case lexer.IMPORT:
		return p.parseImportStmt()
	case lexer.FN:
		return p.parseFnStmt()
	case lexer.INTRINSIC:
		return p.parseIntrinsicStmt()
	case lexer.EXTERN:
		return p.parseExternStmt()
	case lexer.LINKNAME:
		return p.parseLinkNameStmt()
	case lexer.UNSAFE:
		return p.parseUnsafeStmt()
	case lexer.STRUCT:
		return p.parseStructStmt()
	case lexer.ENUM:
		return p.parseEnumStmt()
	case lexer.TYPE:
		return p.parseTypeAliasStmt()
	case lexer.INTERFACE:
		return p.parseInterfaceStmt()
	case lexer.IMPL:
		return p.parseImplStmt()
	case lexer.VAL:
		return p.parseValStmt()
	case lexer.THREAD_LOCAL:
		return p.parseThreadLocalStmt()
	case lexer.EMBED:
		return p.parseEmbedStmt()
	case lexer.THREAD_LOCAL_AS:
		return p.parseThreadLocalAsStmt()
	case lexer.RETURN:
		return p.parseReturnStmt()
	case lexer.IF:
		return p.parseIfStmt()
	case lexer.SWITCH:
		return p.parseSwitchStmt()
	case lexer.SELECT:
		return p.parseSelectStmt()
	case lexer.FOR:
		return p.parseForStmt()
	case lexer.MATCH:
		return p.parseMatchStmt()
	case lexer.BREAK:
		return p.parseBreakStmt()
	case lexer.CONTINUE:
		return p.parseContinueStmt()
	case lexer.DEFER:
		return p.parseDeferStmt()
	case lexer.IDENT:
		// 可能是表达式语句（赋值、函数调用等）
		return p.parseExprStmt()
	default:
		// 尝试作为表达式语句
		return p.parseExprStmt()
	}
}
