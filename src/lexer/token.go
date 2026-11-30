package lexer

import (
	"Nsoar/core"
	"fmt"
)

// ============================================================================
// Token 类型定义
// ============================================================================

// TokenType Token 类型枚举
type TokenType int

const (
	// 特殊
	ILLEGAL TokenType = iota //
	EOF

	// 字面量
	IDENT      // 标识符
	INT_LIT    // 整数字面量
	FLOAT_LIT  // 浮点数字面量
	STRING_LIT // 字符串字面量
	CHAR_LIT   // 字符字面量 'a'（值为 uint8）

	// 关键字
	PACKAGE         // package
	IMPORT          // import
	TYPE            // type
	STRUCT          // struct
	ENUM            // enum
	INTERFACE       // interface
	IMPL            // impl
	FN              // fn
	INTRINSIC       // intrinsic
	LINKNAME        // linkname
	EXTERN          // extern
	EMBED           // embed —— 编译期文件嵌入（21_embed.md）
	VAL             // val
	MUT             // mut
	THREAD_LOCAL    // thread_local
	THREAD_LOCAL_AS // thread_local_as
	IF              // if
	ELSE            // else
	SWITCH          // switch
	SELECT          // select
	CASE            // case
	DEFAULT         // default
	FOR             // for
	BREAK           // break
	CONTINUE        // continue
	IN              // in
	MATCH           // match
	RETURN          // r>
	YIELD           // y>
	DEFER           // defer
	SPAWN           // spawn
	SCOPE           // scope
	TRY_SCOPE       // try_scope
	UNSAFE          // unsafe

	// 类型关键字（也作为内置类型名识别；D358 起每个类型只有一个写法）
	KW_INT8
	KW_INT16
	KW_INT32
	KW_INT64
	KW_INT128
	KW_UINT8
	KW_UINT16
	KW_UINT32
	KW_UINT64
	KW_UINT128
	KW_FLOAT32
	KW_FLOAT64
	KW_BOOL
	KW_STRING
	KW_NIL
	KW_TRUE
	KW_FALSE

	// 操作符
	ASSIGN       // =
	COLON_EQ     // :=
	COLON        // :
	DOUBLE_COLON // ::
	SEMICOLON    // ;
	ARROW        // ->

	// 算术
	PLUS  // +
	MINUS // -
	STAR  // *
	SLASH // /
	MOD   // %

	// 比较
	EQ     // ==
	NOT_EQ // !=
	LT     // <
	GT     // >
	LTE    // <=
	GTE    // >=

	// 逻辑
	AND        // &&
	OR         // ||
	NOT        // !
	BANG_ARROW // !> (错误处理覆盖)

	// 位运算
	BIT_AND     // &
	BIT_OR      // |
	BIT_XOR     // ^
	BIT_CLEAR   // &^
	LEFT_SHIFT  // <<
	RIGHT_SHIFT // >>

	// 括号和分隔符
	LPAREN   // (
	RPAREN   // )
	LBRACE   // {
	RBRACE   // }
	LBRACKET // [
	RBRACKET // ]
	COMMA    // ,
	DOT      // .

	// 特殊标识
	UNDERSCORE // _
)

// Token 词法单元
type Token struct {
	Type         TokenType
	Literal      string
	Pos          core.SourcePos
	NewlineAfter bool // 此 token 之后是否有换行（用于语句边界检测）
}

// keywords 关键字映射表
var keywords = map[string]TokenType{
	"_":               UNDERSCORE,
	"if":              IF,
	"else":            ELSE,
	"switch":          SWITCH,
	"select":          SELECT,
	"case":            CASE,
	"default":         DEFAULT,
	"for":             FOR,
	"break":           BREAK,
	"continue":        CONTINUE,
	"in":              IN,
	"match":           MATCH,
	"package":         PACKAGE,
	"import":          IMPORT,
	"type":            TYPE,
	"struct":          STRUCT,
	"enum":            ENUM,
	"interface":       INTERFACE,
	"impl":            IMPL,
	"fn":              FN,
	"intrinsic":       INTRINSIC,
	"extern":          EXTERN,
	"embed":           EMBED,
	"linkname":        LINKNAME,
	"val":             VAL,
	"mut":             MUT,
	"thread_local":    THREAD_LOCAL,
	"thread_local_as": THREAD_LOCAL_AS,
	"r>":              RETURN,
	"y>":              YIELD,
	"defer":           DEFER,
	"spawn":           SPAWN,
	"scope":           SCOPE,
	"try_scope":       TRY_SCOPE,
	"unsafe":          UNSAFE,
	"i8":              KW_INT8,
	"i16":             KW_INT16,
	"i32":             KW_INT32,
	"i64":             KW_INT64,
	"i128":            KW_INT128,
	"u8":              KW_UINT8,
	"u16":             KW_UINT16,
	"u32":             KW_UINT32,
	"u64":             KW_UINT64,
	"u128":            KW_UINT128,
	"f32":             KW_FLOAT32,
	"f64":             KW_FLOAT64,
	"bool":            KW_BOOL,
	"string":          KW_STRING,
	"nil":             KW_NIL,
	"true":            KW_TRUE,
	"false":           KW_FALSE,
}

// LookupKeyword 查找关键字，如果不是关键字返回 IDENT
func LookupKeyword(literal string) TokenType {
	if tok, ok := keywords[literal]; ok {
		return tok
	}
	return IDENT
}

// IsTypeKeyword 是否为类型关键字
func (t TokenType) IsTypeKeyword() bool {
	return t >= KW_INT8 && t <= KW_NIL
}

// tokenTypeNames Token 类型名称映射
var tokenTypeNames = map[TokenType]string{
	ILLEGAL: "ILLEGAL",
	EOF:     "EOF",

	IDENT:      "IDENT",
	INT_LIT:    "INT_LIT",
	FLOAT_LIT:  "FLOAT_LIT",
	STRING_LIT: "STRING_LIT",
	CHAR_LIT:   "CHAR_LIT",

	PACKAGE:         "package",
	IMPORT:          "import",
	TYPE:            "type",
	STRUCT:          "struct",
	ENUM:            "enum",
	INTERFACE:       "interface",
	IMPL:            "impl",
	FN:              "fn",
	INTRINSIC:       "intrinsic",
	EXTERN:          "extern",
	EMBED:           "embed",
	LINKNAME:        "linkname",
	VAL:             "val",
	MUT:             "mut",
	THREAD_LOCAL:    "thread_local",
	THREAD_LOCAL_AS: "thread_local_as",
	IF:              "if",
	ELSE:            "else",
	SWITCH:          "switch",
	SELECT:          "select",
	CASE:            "case",
	DEFAULT:         "default",
	FOR:             "for",
	BREAK:           "break",
	CONTINUE:        "continue",
	MATCH:           "match",
	IN:              "in",
	RETURN:          "r>",
	YIELD:           "y>",
	DEFER:           "defer",
	SPAWN:           "spawn",
	SCOPE:           "scope",
	TRY_SCOPE:       "try_scope",
	UNSAFE:          "unsafe",

	KW_INT8:    "i8",
	KW_INT16:   "i16",
	KW_INT32:   "i32",
	KW_INT64:   "i64",
	KW_INT128:  "i128",
	KW_UINT8:   "u8",
	KW_UINT16:  "u16",
	KW_UINT32:  "u32",
	KW_UINT64:  "u64",
	KW_UINT128: "u128",
	KW_FLOAT32: "f32",
	KW_FLOAT64: "f64",
	KW_BOOL:    "bool",
	KW_STRING:  "string",
	KW_NIL:     "nil",
	KW_TRUE:    "true",
	KW_FALSE:   "false",

	ASSIGN:       "=",
	COLON_EQ:     ":=",
	COLON:        ":",
	DOUBLE_COLON: "::",
	SEMICOLON:    ";",
	ARROW:        "->",

	PLUS:  "+",
	MINUS: "-",
	STAR:  "*",
	SLASH: "/",
	MOD:   "%",

	EQ:     "==",
	NOT_EQ: "!=",
	LT:     "<",
	GT:     ">",
	LTE:    "<=",
	GTE:    ">=",

	AND:        "&&",
	OR:         "||",
	NOT:        "!",
	BANG_ARROW: "!>",

	BIT_AND:     "&",
	BIT_OR:      "|",
	BIT_XOR:     "^",
	BIT_CLEAR:   "&^",
	LEFT_SHIFT:  "<<",
	RIGHT_SHIFT: ">>",

	LPAREN:   "(",
	RPAREN:   ")",
	LBRACE:   "{",
	RBRACE:   "}",
	LBRACKET: "[",
	RBRACKET: "]",
	COMMA:    ",",
	DOT:      ".",

	UNDERSCORE: "_",
}

// TokenTypeName 返回 Token 类型的可读名称
func TokenTypeName(t TokenType) string {
	if name, ok := tokenTypeNames[t]; ok {
		return name
	}
	return fmt.Sprintf("Token(%d)", int(t))
}
