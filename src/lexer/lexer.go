package lexer

import (
	"Nsoar/core"
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Tokenize 将源代码字符串切分为 Token 序列
func Tokenize(input string, filePath string) []Token {
	// UTF-8 BOM：Windows 编辑器常见。它不是语言的一部分，直接跳过，
	// 否则首个 token 是 ILLEGAL，用户只会看到「缺少 package 声明」。
	if strings.HasPrefix(input, "\uFEFF") {
		input = input[len("\uFEFF"):]
	}
	l := &lexer{
		input:    input,
		filePath: filePath,
		line:     1,
		column:   1,
	}
	l.readChar()

	var tokens []Token
	for {
		tok := l.nextToken()
		tokens = append(tokens, tok)
		if tok.Type == EOF {
			break
		}
	}
	return tokens
}

// lexer 内部扫描器状态
type lexer struct {
	input        string
	filePath     string
	position     int
	readPosition int
	ch           rune
	chSize       int
	line         int
	column       int
}

// readChar 读取下一个字符
func (l *lexer) readChar() {
	if l.readPosition >= len(l.input) {
		l.ch = 0
		l.chSize = 0
	} else {
		r, size := utf8.DecodeRuneInString(l.input[l.readPosition:])
		if l.ch == '\n' {
			l.line++
			l.column = 1
		} else {
			l.column++
		}
		l.ch = r
		l.chSize = size
	}
	l.position = l.readPosition
	l.readPosition += l.chSize
}

// peekChar 查看下一个字符但不移动
func (l *lexer) peekChar() rune {
	if l.readPosition >= len(l.input) {
		return 0
	}
	r, _ := utf8.DecodeRuneInString(l.input[l.readPosition:])
	return r
}

// skipWhitespace 跳过空白字符
func (l *lexer) skipWhitespace() {
	for l.ch == ' ' || l.ch == '\t' || l.ch == '\n' || l.ch == '\r' {
		l.readChar()
	}
}

// peekNewline 检查从当前位置开始，跳过空白后是否遇到换行
func (l *lexer) peekNewline() bool {
	pos := l.readPosition
	for pos < len(l.input) {
		r, size := utf8.DecodeRuneInString(l.input[pos:])
		if r == '\n' {
			return true
		}
		if r != ' ' && r != '\t' && r != '\r' {
			return false
		}
		pos += size
	}
	return false
}

// skipLineComment 跳过单行注释（停在换行符上，由 skipWhitespace 处理）
func (l *lexer) skipLineComment() {
	for l.ch != '\n' && l.ch != 0 {
		l.readChar()
	}
}

// skipBlockComment 跳过块注释；返回是否遇到配对的 '*/'。
func (l *lexer) skipBlockComment() bool {
	l.readChar() // 跳过 '*'
	for {
		if l.ch == 0 {
			return false // 未终止
		}
		if l.ch == '*' && l.peekChar() == '/' {
			l.readChar() // 跳过 '*'
			l.readChar() // 跳过 '/'
			return true
		}
		l.readChar()
	}
}

// nextToken 获取下一个 Token
func (l *lexer) nextToken() Token {
	l.skipWhitespace()

	line := l.line
	column := l.column
	pos := core.SourcePos{File: l.filePath, Line: line, Column: column}

	// 检测当前 token 之后是否有换行
	hasNewline := l.peekNewline()

	// NUL 字节与真正的文件结束都用 ch==0 表示；只有位置到达输入末尾
	// 才是 EOF，否则 0x00 必须作为非法字符进入诊断（否则二进制文件
	// 会被当成空文件报「缺少 package 声明」）。
	if l.ch == 0 && l.position >= len(l.input) {
		return Token{Type: EOF, Pos: pos, NewlineAfter: hasNewline}
	}

	switch l.ch {
	case '=':
		if l.peekChar() == '=' {
			l.readChar()
			l.readChar()
			return Token{Type: EQ, Literal: "==", Pos: pos, NewlineAfter: hasNewline}
		}
		l.readChar()
		return Token{Type: ASSIGN, Literal: "=", Pos: pos, NewlineAfter: hasNewline}

	case ':':
		if l.peekChar() == '=' {
			l.readChar()
			l.readChar()
			return Token{Type: COLON_EQ, Literal: ":=", Pos: pos, NewlineAfter: hasNewline}
		}
		if l.peekChar() == ':' {
			l.readChar()
			l.readChar()
			return Token{Type: DOUBLE_COLON, Literal: "::", Pos: pos, NewlineAfter: hasNewline}
		}
		l.readChar()
		return Token{Type: COLON, Literal: ":", Pos: pos, NewlineAfter: hasNewline}

	case ';':
		l.readChar()
		return Token{Type: SEMICOLON, Literal: ";", Pos: pos, NewlineAfter: hasNewline}

	case '+':
		l.readChar()
		return Token{Type: PLUS, Literal: "+", Pos: pos, NewlineAfter: hasNewline}

	case '-':
		if l.peekChar() == '>' {
			l.readChar()
			l.readChar()
			return Token{Type: ARROW, Literal: "->", Pos: pos, NewlineAfter: hasNewline}
		}
		l.readChar()
		return Token{Type: MINUS, Literal: "-", Pos: pos, NewlineAfter: hasNewline}

	case '*':
		l.readChar()
		return Token{Type: STAR, Literal: "*", Pos: pos, NewlineAfter: hasNewline}

	case '/':
		if l.peekChar() == '/' {
			l.skipLineComment()
			return l.nextToken()
		}
		if l.peekChar() == '*' {
			if !l.skipBlockComment() {
				return Token{Type: ILLEGAL, Literal: "未终止的多行注释", Pos: pos, NewlineAfter: hasNewline}
			}
			return l.nextToken()
		}
		l.readChar()
		return Token{Type: SLASH, Literal: "/", Pos: pos, NewlineAfter: hasNewline}

	case '%':
		l.readChar()
		return Token{Type: MOD, Literal: "%", Pos: pos, NewlineAfter: hasNewline}

	case '!':
		if l.peekChar() == '=' {
			l.readChar()
			l.readChar()
			return Token{Type: NOT_EQ, Literal: "!=", Pos: pos, NewlineAfter: hasNewline}
		}
		if l.peekChar() == '>' {
			l.readChar()
			l.readChar()
			return Token{Type: BANG_ARROW, Literal: "!>", Pos: pos, NewlineAfter: hasNewline}
		}
		l.readChar()
		return Token{Type: NOT, Literal: "!", Pos: pos, NewlineAfter: hasNewline}

	case '<':
		if l.peekChar() == '=' {
			l.readChar()
			l.readChar()
			return Token{Type: LTE, Literal: "<=", Pos: pos, NewlineAfter: hasNewline}
		}
		if l.peekChar() == '<' {
			l.readChar()
			l.readChar()
			return Token{Type: LEFT_SHIFT, Literal: "<<", Pos: pos, NewlineAfter: hasNewline}
		}
		l.readChar()
		return Token{Type: LT, Literal: "<", Pos: pos, NewlineAfter: hasNewline}

	case '>':
		if l.peekChar() == '=' {
			l.readChar()
			l.readChar()
			return Token{Type: GTE, Literal: ">=", Pos: pos, NewlineAfter: hasNewline}
		}
		if l.peekChar() == '>' {
			l.readChar()
			l.readChar()
			return Token{Type: RIGHT_SHIFT, Literal: ">>", Pos: pos, NewlineAfter: hasNewline}
		}
		l.readChar()
		return Token{Type: GT, Literal: ">", Pos: pos, NewlineAfter: hasNewline}

	case '&':
		if l.peekChar() == '&' {
			l.readChar()
			l.readChar()
			return Token{Type: AND, Literal: "&&", Pos: pos, NewlineAfter: hasNewline}
		}
		if l.peekChar() == '^' {
			l.readChar()
			l.readChar()
			return Token{Type: BIT_CLEAR, Literal: "&^", Pos: pos, NewlineAfter: hasNewline}
		}
		l.readChar()
		return Token{Type: BIT_AND, Literal: "&", Pos: pos, NewlineAfter: hasNewline}

	case '|':
		if l.peekChar() == '|' {
			l.readChar()
			l.readChar()
			return Token{Type: OR, Literal: "||", Pos: pos, NewlineAfter: hasNewline}
		}
		l.readChar()
		return Token{Type: BIT_OR, Literal: "|", Pos: pos, NewlineAfter: hasNewline}

	case '^':
		l.readChar()
		return Token{Type: BIT_XOR, Literal: "^", Pos: pos, NewlineAfter: hasNewline}

	case '(':
		l.readChar()
		return Token{Type: LPAREN, Literal: "(", Pos: pos, NewlineAfter: hasNewline}
	case ')':
		l.readChar()
		return Token{Type: RPAREN, Literal: ")", Pos: pos, NewlineAfter: hasNewline}
	case '{':
		l.readChar()
		return Token{Type: LBRACE, Literal: "{", Pos: pos, NewlineAfter: hasNewline}
	case '}':
		l.readChar()
		return Token{Type: RBRACE, Literal: "}", Pos: pos, NewlineAfter: hasNewline}
	case '[':
		l.readChar()
		return Token{Type: LBRACKET, Literal: "[", Pos: pos, NewlineAfter: hasNewline}
	case ']':
		l.readChar()
		return Token{Type: RBRACKET, Literal: "]", Pos: pos, NewlineAfter: hasNewline}
	case ',':
		l.readChar()
		return Token{Type: COMMA, Literal: ",", Pos: pos, NewlineAfter: hasNewline}
	case '.':
		l.readChar()
		return Token{Type: DOT, Literal: ".", Pos: pos, NewlineAfter: hasNewline}

	case '"':
		return l.readString(pos, hasNewline)

	case '\'':
		return l.readCharLit(pos, hasNewline)
	}

	if isLetter(l.ch) {
		return l.readIdentifierOrKeyword(pos, hasNewline)
	}
	if isDigit(l.ch) {
		return l.readNumber(pos, hasNewline)
	}

	// 未知字符：区分非法 UTF-8 字节与控制字符，避免用户只看到
	// 「缺少 package 声明」这类无关级联诊断。
	ch := l.ch
	size := l.chSize
	lit := string(ch)
	if ch == utf8.RuneError && size == 1 && l.position < len(l.input) {
		lit = fmt.Sprintf("非法字节 0x%02X", l.input[l.position])
	} else if ch == 0 {
		lit = "非法字符 0x00（NUL）"
	} else if !unicode.IsPrint(ch) {
		lit = fmt.Sprintf("非法字符 U+%04X", ch)
	}
	l.readChar()
	return Token{Type: ILLEGAL, Literal: lit, Pos: pos, NewlineAfter: hasNewline}
}

// readIdentifierOrKeyword 读取标识符或关键字
func (l *lexer) readIdentifierOrKeyword(pos core.SourcePos, hasNewline bool) Token {
	// 检查 y> / r> 语法糖
	if l.ch == 'y' && l.peekChar() == '>' {
		l.readChar()
		l.readChar()
		return Token{Type: YIELD, Literal: "y>", Pos: pos, NewlineAfter: hasNewline}
	}
	if l.ch == 'r' && l.peekChar() == '>' {
		l.readChar()
		l.readChar()
		return Token{Type: RETURN, Literal: "r>", Pos: pos, NewlineAfter: hasNewline}
	}

	start := l.position
	for isLetter(l.ch) || isDigit(l.ch) {
		l.readChar()
	}
	literal := l.input[start:l.position]
	// 实现上限：LLVM 对局部名长度有上限（超过约 1KB 会报
	// "multiple definition of local value"），且 Diagnostics 输出也会被超长名淹没。
	// 语言规范不承诺无限长度标识符；这里在词法层给出明确诊断，而不是
	// 让超长名一路生成非法 IR。
	const maxIdentifierBytes = 1024
	if len(literal) > maxIdentifierBytes {
		return Token{Type: ILLEGAL, Literal: "标识符过长（上限 1024 字节）", Pos: pos, NewlineAfter: hasNewline}
	}
	tokType := LookupKeyword(literal)
	return Token{Type: tokType, Literal: literal, Pos: pos, NewlineAfter: hasNewline}
}

// readNumber 读取数字
//
// 支持：
//   - 进制前缀 0x/0b/0o
//   - 十进制整数
//   - 小数 1.5（点后必须有数字，避免 `1.foo` 被当成浮点）
//   - 科学计数法 1.5e10 / 2E-3 / 1e6（指数部分可带正负号）
func (l *lexer) readNumber(pos core.SourcePos, hasNewline bool) Token {
	start := l.position
	// 进制前缀：0x/0X（十六进制）、0b/0B（二进制）、0o/0O（八进制）
	// （此前 `0b1010` 被拆成 `0` + 标识符 `b1010`，位运算示例全部无法编译）
	if l.ch == '0' {
		switch l.peekChar() {
		case 'x', 'X', 'b', 'B', 'o', 'O':
			l.readChar() // 跳过 '0'
			l.readChar() // 跳过前缀字母
			for isHexDigit(l.ch) {
				l.readChar()
			}
			literal := l.input[start:l.position]
			return Token{Type: INT_LIT, Literal: literal, Pos: pos, NewlineAfter: hasNewline}
		}
	}
	isFloat := false
	for isDigit(l.ch) {
		l.readChar()
	}
	if l.ch == '.' && isDigit(l.peekChar()) {
		isFloat = true
		l.readChar()
		for isDigit(l.ch) {
			l.readChar()
		}
	}
	// 科学计数法：e/E 后面必须跟「可选正负号 + 至少一位数字」。
	// 否则 `1e` 会被误读成 `1` + 标识符 `e`，或更糟——把 `a.e` 这类
	// 结构体字段访问吞掉。所以先看三个字符再决定是否消费。
	if l.ch == 'e' || l.ch == 'E' {
		if isDigit(l.peekChar()) || ((l.peekChar() == '+' || l.peekChar() == '-') && isDigit(l.peekAhead(2))) {
			isFloat = true
			l.readChar() // 吃掉 e/E
			if l.ch == '+' || l.ch == '-' {
				l.readChar()
			}
			for isDigit(l.ch) {
				l.readChar()
			}
		}
	}
	literal := l.input[start:l.position]
	if isFloat {
		return Token{Type: FLOAT_LIT, Literal: literal, Pos: pos, NewlineAfter: hasNewline}
	}
	return Token{Type: INT_LIT, Literal: literal, Pos: pos, NewlineAfter: hasNewline}
}

// peekAhead 返回当前字符之后第 n 个字符（n=1 等同 peekChar）。
func (l *lexer) peekAhead(n int) rune {
	if l.position+n >= len(l.input) {
		return 0
	}
	return rune(l.input[l.position+n])
}

// readString 读取字符串
// readCharLit 读取字符字面量 'a' / '\n' / '\''。
//
// 语义：值是一个 u8，Literal 存**十进制数值的字符串形式**，
// 由语义层解析成整数常量。这样 NIR/codegen 无需为字符单独加类型，
// 与整数常量走完全相同的路径。
//
// 只接受「单个码点」：`'ab'` 是错误（不是字符串的简写）。
// 支持与字符串相同的转义集：\n \t \r \0 \\ \' \"。
func (l *lexer) readCharLit(pos core.SourcePos, hasNewline bool) Token {
	l.readChar() // 跳过起始 '
	if l.ch == 0 || l.ch == '\n' {
		return Token{Type: ILLEGAL, Literal: "未闭合的字符字面量", Pos: pos, NewlineAfter: hasNewline}
	}

	var value rune
	if l.ch == '\\' {
		l.readChar() // 取转义字符本身
		switch l.ch {
		case 'n':
			value = '\n'
		case 't':
			value = '\t'
		case 'r':
			value = '\r'
		case '0':
			value = 0
		case '\\':
			value = '\\'
		case '\'':
			value = '\''
		case '"':
			value = '"'
		case 0:
			return Token{Type: ILLEGAL, Literal: "未闭合的字符字面量", Pos: pos, NewlineAfter: hasNewline}
		default:
			return Token{Type: ILLEGAL, Literal: "未知的字符转义", Pos: pos, NewlineAfter: hasNewline}
		}
		l.readChar() // 跳过转义字符，指向结束引号
	} else {
		value = l.ch
		l.readChar() // 跳过字符本身，指向结束引号
	}

	if l.ch != '\'' {
		// 区分两种错误：未闭合（遇到行尾/文件尾）与多码点（'ab'）。
		// 分开报错是因为修法完全不同——前者是漏写结束引号，后者是误把
		// 字符串当字符写。
		unclosed := l.ch == 0 || l.ch == '\n'
		for l.ch != 0 && l.ch != '\'' && l.ch != '\n' {
			l.readChar()
		}
		if l.ch == '\'' {
			l.readChar()
		}
		if unclosed {
			return Token{Type: ILLEGAL, Literal: "未闭合的字符字面量", Pos: pos, NewlineAfter: hasNewline}
		}
		return Token{Type: ILLEGAL, Literal: "字符字面量必须恰好包含一个字符", Pos: pos, NewlineAfter: hasNewline}
	}
	l.readChar() // 跳过结束 '
	// 字符字面量是 u8：码点必须在 0..255 内。超范围时不能静默截断——
	// 那样 `'中'`（U+4E2D）会变成 45，用户完全看不出发生了什么。
	if value < 0 || value > 255 {
		return Token{Type: ILLEGAL, Literal: "字符字面量超出 u8 范围（0..255）", Pos: pos, NewlineAfter: hasNewline}
	}
	return Token{Type: CHAR_LIT, Literal: strconv.FormatInt(int64(value), 10), Pos: pos, NewlineAfter: hasNewline}
}

func (l *lexer) readString(pos core.SourcePos, hasNewline bool) Token {
	var result []rune
	for {
		l.readChar()
		if l.ch == 0 {
			// 未闭合的字符串
			return Token{Type: ILLEGAL, Literal: "未闭合的字符串", Pos: pos, NewlineAfter: hasNewline}
		}
		if l.ch == '"' {
			break
		}
		if l.ch == '\\' {
			l.readChar()
			switch l.ch {
			case 'n':
				result = append(result, '\n')
			case 't':
				result = append(result, '\t')
			case 'r':
				result = append(result, '\r')
			case '0':
				result = append(result, 0)
			case '\\':
				result = append(result, '\\')
			case '\'':
				// 与字符字面量对称：字符串里也能写 \'。
				// （单引号在双引号字符串里本无需转义，但允许转义更一致，
				//  也便于在两者之间搬运内容。）
				result = append(result, '\'')
			case '"':
				result = append(result, '"')
			default:
				result = append(result, '\\', l.ch)
			}
		} else {
			result = append(result, l.ch)
		}
	}
	l.readChar() // 跳过结束引号
	return Token{Type: STRING_LIT, Literal: string(result), Pos: pos, NewlineAfter: hasNewline}
}

func isLetter(ch rune) bool {
	return unicode.IsLetter(ch) || ch == '_'
}

func isHexDigit(ch rune) bool {
	return isDigit(ch) || (ch >= 'a' && ch <= 'f') || (ch >= 'A' && ch <= 'F')
}

func isDigit(ch rune) bool {
	return unicode.IsDigit(ch)
}
