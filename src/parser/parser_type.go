package parser

import (
	"Nsoar/lexer"
	"fmt"
	"strconv"
	"strings"
)

// closeGenericArgs 消费泛型实参列表的闭合 `>`。返回 false 表示当前 token 不是
// 闭合符（调用方自行决定是否报错）。
//
// 嵌套泛型（`Box<Box<int>>`）在词法层被合并成一个 RIGHT_SHIFT：内层只能关闭
// 自己那一层，多出来的一层记进 pendingGT，由外层立刻取走（D304）。
func (p *Parser) closeGenericArgs() bool {
	if p.pendingGT > 0 {
		p.pendingGT--
		return true
	}
	if p.curIs(lexer.GT) {
		p.nextToken()
		return true
	}
	if p.curIs(lexer.RIGHT_SHIFT) {
		p.nextToken()
		p.pendingGT++
		return true
	}
	return false
}

func (p *Parser) parseIdentifierName() *Identifier {
	// 接受 IDENT、UNDERSCORE (_) 或 VAL（val 是常用参数名；声明名位置无歧义）
	if !p.curIs(lexer.IDENT) && !p.curIs(lexer.UNDERSCORE) && !p.curIs(lexer.VAL) {
		p.diags.Error(p.curToken.Pos, "期望标识符, 得到 %s", p.curToken.Literal)
		return &Identifier{nodeBase: nodeBase{ID: p.idGen.Next(), Pos: p.curToken.Pos}}
	}
	node := &Identifier{nodeBase: nodeBase{ID: p.idGen.Next(), Pos: p.curToken.Pos}, Value: p.curToken.Literal}
	p.nextToken()
	return node
}

// parseQualifiedName 解析可带包限定的名字：Name 或 pkg.Name。
// 用于接口约束与 impl 的接口关联（接口可以来自导入包）。
func (p *Parser) parseQualifiedName() *Identifier {
	node := p.parseIdentifierName()
	if node == nil || node.Value == "" {
		return node
	}
	if p.curIs(lexer.DOT) {
		p.nextToken() // 跳过 .
		if p.curIs(lexer.IDENT) {
			right := p.parseIdentifierName()
			node.Value = node.Value + "." + right.Value
		} else {
			p.diags.Error(p.curToken.Pos, "期望接口名, 得到 %s", p.curToken.Literal)
		}
	}
	return node
}

func (p *Parser) parseTypeName() *Identifier {
	// 支持切片类型: []int、[]string；定长数组类型: [3]int、[2][4]int
	if p.curIs(lexer.LBRACKET) {
		startPos := p.curToken.Pos
		p.nextToken() // 跳过 [
		if p.curIs(lexer.RBRACKET) {
			p.nextToken() // 跳过 ]
			// 解析元素类型
			elemType := p.parseTypeName()
			// 构建数组类型名: []<elemType>
			return &Identifier{nodeBase: nodeBase{ID: p.idGen.Next(), Pos: startPos}, Value: "[]" + elemType.Value}
		}
		// 定长数组：[N]T，N 必须是正整数字面量
		if p.curIs(lexer.INT_LIT) {
			lit := p.curToken.Literal
			n, err := strconv.Atoi(lit)
			if err != nil || n <= 0 {
				p.diags.Error(p.curToken.Pos, "定长数组长度必须是正整数，得到 '%s'", lit)
				n = 1
			}
			p.nextToken() // 跳过数字
			if !p.curIs(lexer.RBRACKET) {
				p.diags.Error(p.curToken.Pos, "定长数组类型期望 ']'，得到 %s", tokenTypeName(p.curToken.Type))
				return &Identifier{nodeBase: nodeBase{ID: p.idGen.Next(), Pos: startPos}, Value: fmt.Sprintf("[%d]int", n)}
			}
			p.nextToken() // 跳过 ]
			elemType := p.parseTypeName()
			return &Identifier{nodeBase: nodeBase{ID: p.idGen.Next(), Pos: startPos},
				Value: fmt.Sprintf("[%d]%s", n, elemType.Value)}
		}
		// 不是数组类型：报错并返回占位，避免静默把 `[` 当下标
		p.diags.Error(p.curToken.Pos, "类型位置期望 ']' 或数组长度，得到 %s", tokenTypeName(p.curToken.Type))
		return &Identifier{nodeBase: nodeBase{ID: p.idGen.Next(), Pos: startPos}, Value: "[]"}
	}

	// 支持 Map 类型: map[string]int, map[string][]int
	if p.curIs(lexer.IDENT) && p.curToken.Literal == "map" && p.peekIs(lexer.LBRACKET) {
		startPos := p.curToken.Pos
		p.nextToken() // 跳过 map → cur = [
		p.nextToken() // 跳过 [ → cur = 键类型
		keyType := p.parseTypeName()
		if !p.curIs(lexer.RBRACKET) {
			p.diags.Error(p.curToken.Pos, "期望 ']', 得到 %s", tokenTypeName(p.curToken.Type))
			return &Identifier{nodeBase: nodeBase{ID: p.idGen.Next(), Pos: startPos}, Value: "map"}
		}
		p.nextToken() // 跳过 ] → cur = 值类型
		valType := p.parseTypeName()
		return &Identifier{nodeBase: nodeBase{ID: p.idGen.Next(), Pos: startPos},
			Value: "map[" + keyType.Value + "]" + valType.Value}
	}

	// 支持函数类型: fn(int) : int
	if p.curIs(lexer.FN) {
		p.nextToken() // 跳过 fn
		var paramTypes []string
		if p.curIs(lexer.LPAREN) {
			p.nextToken() // 跳过 (
			// 收集参数类型名（不是只计数）——函数值类型的相等性要逐参数比较，
			// `[]fn(ptr)` 与 `[]fn(int)` 是不同类型，只留数量会让它们混同。
			if !p.curIs(lexer.RPAREN) {
				for !p.curIs(lexer.RPAREN) && !p.curIs(lexer.EOF) {
					paramTypes = append(paramTypes, p.parseTypeName().Value)
					if p.curIs(lexer.COMMA) {
						p.nextToken()
					}
				}
			}
			if p.curIs(lexer.RPAREN) {
				p.nextToken() // 跳过 )
			}
		}
		// 解析返回类型：支持单类型 `fn(int) : int` 与多类型 `fn(int) : (int, string)`。
		// 多返回编码为 `fn_<N>_void__m<K>_<t1>_<t2>__p<paramTypes>`：
		// 返回位置写 void（sret ABI 的 LLVM 返回类型），实际返回列表放 `__m` 段。
		retType := "void"
		var multiRet []string
		if p.curIs(lexer.COLON) {
			p.nextToken() // 跳过 :
			if p.curIs(lexer.LPAREN) {
				p.nextToken() // 跳过 (
				for !p.curIs(lexer.RPAREN) && !p.curIs(lexer.EOF) {
					multiRet = append(multiRet, p.parseTypeName().Value)
					if p.curIs(lexer.COMMA) {
						p.nextToken()
					}
				}
				if p.curIs(lexer.RPAREN) {
					p.nextToken()
				}
				if len(multiRet) < 2 {
					p.diags.Error(p.curToken.Pos, "函数类型的返回列表至少需要 2 个类型")
				}
			} else {
				retType = p.parseTypeName().Value
			}
		}
		// 构建函数类型名：`fn_<paramCount>_<retType>`，参数类型追加在
		// `__p` 段（`fn_2_void__pptr_int`）以保持既有解析器兼容（它们只
		// 关心 `<N>` 与 `<ret>`，忽略 `__p` 后缀）。
		// 必须保留参数类型：`[]fn(ptr)` 与 `[]fn(int)` 是不同类型，只留数量
		// 会让它们混同（drop 登记表要按副作用签名区分）。
		name := fmt.Sprintf("fn_%d_%s", len(paramTypes), retType)
		if len(multiRet) > 0 {
			name += "__m" + strconv.Itoa(len(multiRet)) + "_" + strings.Join(multiRet, "_")
		}
		if len(paramTypes) > 0 {
			name += "__p" + strings.Join(paramTypes, "_")
		}
		return &Identifier{nodeBase: nodeBase{ID: p.idGen.Next(), Pos: p.curToken.Pos}, Value: name}
	}

	if !p.curIs(lexer.IDENT) && !p.curToken.Type.IsTypeKeyword() {
		p.diags.Error(p.curToken.Pos, "期望类型名, 得到 %s", p.curToken.Literal)
		return &Identifier{nodeBase: nodeBase{ID: p.idGen.Next(), Pos: p.curToken.Pos}}
	}
	node := &Identifier{nodeBase: nodeBase{ID: p.idGen.Next(), Pos: p.curToken.Pos}, Value: p.curToken.Literal}
	p.nextToken()

	// 包限定类型名：pkg.Type（如 sync.Atomic / mypkg.Config）。
	// 用户自造并发库时需要把标准库/其它包的类型写进参数、字段与返回值。
	for p.curIs(lexer.DOT) && p.peekIs(lexer.IDENT) {
		p.nextToken() // 跳过 .
		node.Value += "." + p.curToken.Literal
		p.nextToken()
	}

	// 泛型类型参数：Result<int>, Pair<string, int>
	if p.curIs(lexer.LT) {
		p.nextToken() // 跳过 <
		args := []string{p.parseTypeName().Value}
		for p.curIs(lexer.COMMA) {
			p.nextToken()
			args = append(args, p.parseTypeName().Value)
		}
		if !p.closeGenericArgs() {
			p.diags.Error(p.curToken.Pos, "泛型参数期望 '>', 得到 %s", tokenTypeName(p.curToken.Type))
		}
		// 将类型参数附加到类型名：Result<int>
		fullName := node.Value + "<" + args[0]
		for _, a := range args[1:] {
			fullName += "," + a
		}
		fullName += ">"
		node.Value = fullName
	}

	return node
}

// parseTypeExpr 解析类型表达式（支持联合类型 A | B）
func (p *Parser) parseTypeExpr() Expr {
	first := p.parseTypeName()

	// 检查是否是联合类型 A | B
	if p.curIs(lexer.BIT_OR) {
		types := []*Identifier{first}
		for p.curIs(lexer.BIT_OR) {
			p.nextToken() // 跳过 |
			types = append(types, p.parseTypeName())
		}
		return &UnionTypeExpr{
			nodeBase: nodeBase{ID: p.idGen.Next(), Pos: first.GetPos()},
			Types:    types,
		}
	}

	return first
}

// parseTypeParams 解析泛型类型参数列表 <T, U>
func (p *Parser) parseTypeParams() []*TypeParam {
	var params []*TypeParam
	seen := make(map[string]bool)
	openPos := p.curToken.Pos
	p.nextToken() // 跳过 <

	endTypeParams := false
	for !p.curIs(lexer.GT) && !p.curIs(lexer.EOF) && !endTypeParams {
		if p.curIs(lexer.IDENT) {
			typeParam := &TypeParam{}
			typeParam.Name = p.parseIdentifierName()
			// 规范 generics.md §8.3：同名类型参数不能重复定义
			if seen[typeParam.Name.Value] {
				p.diags.Error(typeParam.Name.GetPos(),
					"类型参数 '%s' 重复定义", typeParam.Name.Value)
			}
			seen[typeParam.Name.Value] = true
			// 规范 §8.2：类型参数不能嵌套（T<U>）
			if p.curIs(lexer.LT) {
				p.diags.Error(typeParam.Name.GetPos(), "类型参数不能嵌套")
				depth := 0
				for !p.curIs(lexer.EOF) {
					if p.curIs(lexer.LT) {
						depth++
					} else if p.curIs(lexer.GT) {
						depth--
						if depth == 0 {
							p.nextToken()
							break
						}
					} else if p.curIs(lexer.RIGHT_SHIFT) {
						// `T<U>>` 的词法合并：一个 RIGHT_SHIFT 同时关闭内层与外层，
						// 类型参数列表到此结束（否则外层循环会把后面的 `(`、形参名
						// 误当成类型参数继续解析）。
						p.nextToken()
						endTypeParams = true
						break
					}
					p.nextToken()
				}
			}
			// 支持约束语法：<T: Display> / <T: fmt.Display>
			if p.curIs(lexer.COLON) {
				p.nextToken() // 跳过 :
				typeParam.Constraint = p.parseQualifiedName()
				// 多重约束 T: A + B —— V1 不支持
				if p.curIs(lexer.PLUS) {
					p.diags.Error(p.curToken.Pos, "V1 不支持多重约束（如 T: A + B）")
					for !p.curIs(lexer.COMMA) && !p.curIs(lexer.GT) &&
						!p.curIs(lexer.RIGHT_SHIFT) && !p.curIs(lexer.EOF) {
						p.nextToken()
					}
				}
			}
			params = append(params, typeParam)
		}
		if p.curIs(lexer.COMMA) {
			p.nextToken() // 跳过 ,
		} else if !endTypeParams && !p.curIs(lexer.GT) && !p.curIs(lexer.EOF) {
			// 防御：意外 token 必须前进，否则解析器死循环
			p.nextToken()
		}
	}

	if p.curIs(lexer.EOF) && !endTypeParams {
		p.missingClose(openPos, "类型参数", ">")
	}
	if p.curIs(lexer.GT) {
		p.nextToken() // 跳过 >
	}

	return params
}

// parseParamList 解析函数参数列表（调用方已消费 '('；openLine 为 '(' 所在行）。
// 分隔规则（block_syntax.md 5.6）：单行用逗号，多行用换行且不写逗号，不能混用。
func (p *Parser) parseParamList(openLine int) []Param {
	var params []Param

	const (
		paramModeUnknown = 0
		paramModeSingle  = 1
		paramModeMulti   = 2
	)
	mode := paramModeUnknown
	prevStartLine := 0
	firstParam := true
	sawComma := false

	for !p.curIs(lexer.RPAREN) && !p.curIs(lexer.EOF) {
		for p.curIs(lexer.COMMA) {
			sawComma = true
			p.nextToken()
		}
		if p.curIs(lexer.RPAREN) || p.curIs(lexer.EOF) {
			if sawComma {
				// 末尾逗号（fn f(a int,)）始终不允许
				p.diags.Error(p.curToken.Pos, "参数列表末尾不能有多余的逗号")
			}
			break
		}

		startLine := p.curToken.Pos.Line
		before := p.curToken.Pos
		param, ok := p.parseOneParam()
		if ok {
			params = append(params, param)
		}

		if firstParam {
			if startLine == openLine {
				mode = paramModeSingle
			} else {
				mode = paramModeMulti
			}
			firstParam = false
		} else {
			sameLine := startLine == prevStartLine
			if sameLine && !sawComma {
				p.diags.Error(p.curToken.Pos, "单行参数列表的参数之间必须用逗号分隔")
			}
			if !sameLine && sawComma {
				p.diags.Error(p.curToken.Pos, "多行参数列表的参数之间不能用逗号分隔")
			}
			if (sameLine && mode != paramModeSingle) || (!sameLine && mode != paramModeMulti) {
				p.diags.Error(p.curToken.Pos,
					"参数列表不能混用单行（逗号）与多行（换行）分隔")
			}
		}
		prevStartLine = startLine
		sawComma = false

		// 防御：未前进时强制推进，避免死循环
		if p.curToken.Pos == before && !p.curIs(lexer.COMMA) {
			p.nextToken()
		}
	}

	if p.curIs(lexer.RPAREN) && mode == paramModeMulti &&
		p.prevToken.Pos.Line >= p.curToken.Pos.Line {
		p.diags.Error(p.curToken.Pos, "多行参数列表的 ')' 必须独占一行")
	}
	return params
}

// parseOneParam 解析单个参数。
// 唯一合法写法：空格分隔 (a int)。冒号写法 (a: int) 禁止。
// 也支持函数类型: (f fn(int) : int) 和数组类型: (arr []int)
func (p *Parser) parseOneParam() (Param, bool) {
	// 可变借用参数 `mut xs []int`（D309）。`mut` 是参数名之前的修饰符，
	// 与 `val mut` / `fn self mut` 同一个词法 token。
	isMut := false
	if p.curIs(lexer.MUT) {
		isMut = true
		p.nextToken()
	}
	// 消耗性参数 `take f FILE`（仅 extern fn 声明有效，见 20_extern.md）：
	// `take` 是**上下文修饰符**（不是关键字，避免与同名变量/函数冲突）。
	// 只有「take + 标识符 + 类型起始 token」才当修饰符解析；`take i64` 这种
	// 「参数名叫 take」仍按普通参数解析。
	isTake := false
	if p.curIs(lexer.IDENT) && p.curToken.Literal == "take" && p.peekIs(lexer.IDENT) {
		// 看 peek2 是否为类型起始（否则 `take x` 的两段式是 [名字 take][类型 x]）。
		if p.peek2IsTypeStart() {
			isTake = true
			p.nextToken()
		}
	}
	// 出参 `out db sqlite3`（仅 extern fn 声明有效，20_extern.md §15）：
	// 与 take 同样是**上下文修饰符**，`out` 作普通参数名（`out ptr` 两段式）
	// 仍按普通参数解析——只有「out + 标识符 + 类型起始」才当修饰符。
	isOut := false
	if p.curIs(lexer.IDENT) && p.curToken.Literal == "out" && p.peekIs(lexer.IDENT) {
		if p.peek2IsTypeStart() {
			isOut = true
			p.nextToken()
		}
	}
	name := p.parseIdentifierName()
	typeName := &Identifier{}
	if p.curIs(lexer.COLON) {
		p.diags.Error(p.curToken.Pos,
			"函数参数类型必须使用空格形式（如 'x int'），禁止冒号")
		p.nextToken()
		typeName = p.parseTypeName()
	} else if p.curIs(lexer.IDENT) || p.curIs(lexer.FN) || p.curIs(lexer.LBRACKET) || p.curToken.Type.IsTypeKeyword() {
		typeName = p.parseTypeName()
	}
	// 名字为空（前一 token 不是标识符）→ 不保留残缺参数，交由调用方恢复
	if name.Value == "" {
		return Param{}, false
	}
	return Param{Name: name, Type: typeName, IsMut: isMut, IsTake: isTake, IsOut: isOut}, true
}

// peek2IsTypeStart 第二个前瞻 token 是否是类型起始（用于 take 修饰符消歧）。
func (p *Parser) peek2IsTypeStart() bool {
	if p.pos >= len(p.tokens) {
		return false
	}
	t := p.tokens[p.pos].Type
	return t == lexer.IDENT || t == lexer.LBRACKET || t == lexer.FN || t.IsTypeKeyword()
}

// tokenTypeName 返回 Token 类型的可读名称
func tokenTypeName(t lexer.TokenType) string {
	return lexer.TokenTypeName(t)
}
