# 词法分析器 (Lexer)

## 职责

将源代码字符串切分为 Token 序列，供语法分析器使用。

## 文件结构

```
lexer/
├── lexer.go       # 扫描器核心逻辑
├── token.go       # Token 类型定义和关键字映射
├── lexer_test.go  # 测试（16 个）
└── README.md      # 本文件
```

## 核心类型

### Token

```go
type Token struct {
    Type         TokenType      // Token 类型
    Literal      string         // 字面量值
    Pos          core.SourcePos // 源码位置（文件:行:列）
    NewlineAfter bool           // 此 token 之后是否有换行
}
```

### TokenType 枚举

| 类别 | Token | 说明 |
|------|-------|------|
| 特殊 | `ILLEGAL` | 非法字符 |
| 特殊 | `EOF` | 文件结束 |
| 字面量 | `IDENT` | 标识符 |
| 字面量 | `INT_LIT` | 整数字面量 |
| 字面量 | `FLOAT_LIT` | 浮点数字面量 |
| 字面量 | `STRING_LIT` | 字符串字面量 |
| 字面量 | `CHAR_LIT` | 字符字面量（`'a'`，值域 0..255） |
| 关键字 | `PACKAGE` `IMPORT` `FN` `VAL` `MUT` 等 | 语言关键字 |
| 关键字 | `RETURN` `YIELD` | `r>` `y>` 语法糖 |
| 类型关键字 | `KW_INT` `KW_STRING` `KW_BOOL` 等 | 内置类型名 |
| 操作符 | `PLUS` `MINUS` `STAR` `SLASH` `MOD` | 算术 |
| 操作符 | `EQ` `NOT_EQ` `LT` `GT` `LTE` `GTE` | 比较 |
| 操作符 | `AND` `OR` `NOT` | 逻辑 |
| 操作符 | `BIT_AND` `BIT_OR` `BIT_XOR` `BIT_CLEAR` `LEFT_SHIFT` `RIGHT_SHIFT` | 位运算 |
| 分隔符 | `LPAREN` `RPAREN` `LBRACE` `RBRACE` `LBRACKET` `RBRACKET` `COMMA` `DOT` | 括号和分隔符 |

## 关键设计

### 换行检测

Nsoar 使用换行作为语句分隔符（无分号）。`NewlineAfter` 字段标记 token 之后是否有换行，语法分析器用它判断语句边界。

检测方式：`peekNewline()` 从当前位置前瞻，跳过空白后检测是否有 `\n`。

### `r>` / `y>` 处理

`r>` 和 `y>` 以字母开头，在 `readIdentifierOrKeyword()` 中特殊处理：先检查 `y`/`r` 后跟 `>`，匹配则返回 `YIELD`/`RETURN`，否则继续读取标识符。

### 注释处理

- 单行注释 `//`：跳过到行尾（停在 `\n` 上，由 `skipWhitespace` 处理）
- 块注释 `/* */`：跳过到 `*/`，不支持嵌套

注释被跳过后递归调用 `nextToken()` 获取下一个有效 token。

### 错误处理

| 情况 | 处理 |
|------|------|
| 非法字符（如 `@`） | 返回 `ILLEGAL` token，继续解析 |
| 未闭合字符串 | 返回 `ILLEGAL` token，literal 为错误信息 |

## 公开 API

```go
// Tokenize 将源代码字符串切分为 Token 序列
func Tokenize(input string, filePath string) []Token

// LookupKeyword 查找关键字，如果不是关键字返回 IDENT
func LookupKeyword(literal string) TokenType

// IsTypeKeyword 是否为类型关键字
func (t TokenType) IsTypeKeyword() bool
```

## 测试覆盖

| 测试 | 场景 |
|------|------|
| `TestTokenizeBasic` | 基本 token 识别 |
| `TestTokenizeKeywords` | 所有关键字 |
| `TestTokenizeOperators` | 所有操作符 |
| `TestTokenizeLiterals` | 整数、浮点数、字符串 |
| `TestTokenizeComments` | 单行注释 |
| `TestTokenizeBlockComment` | 块注释 |
| `TestSourcePosition` | 源码位置追踪 |
| `TestNewlineDetection` | 换行检测 |
| `TestYieldKeyword` | `y>` `r>` 关键字 |
| `TestBitwiseOperators` | 位运算符 |
| `TestStringEscapes` | 字符串转义 |
| `TestIllegalCharacter` | 非法字符 |
| `TestUnclosedString` | 未闭合字符串 |
| `TestLineNumberTracking` | 多行行号追踪 |
| `TestMultiLineBlockComment` | 多行块注释 |
| `TestSingleLineBlockComment` | 单行块注释 |

## 依赖

```
lexer → core (SourcePos 类型)
```

## 已知限制

以下为**语言设计决定**（不是待实现项），规范已明文规定：

- **无反引号原始字符串**：只支持双引号字符串，反引号是编译错误（`10_string.md:34`）
- **块注释不嵌套**：`/*` 内再出现 `/*` 只是普通内容，遇第一个 `*/` 即结束
  （`13_comments.md`）；未终止块注释是编译错误

以下能力**已支持**（本段早前列为限制，已按实测修正）：

- 数字字面量进制前缀 `0x`/`0X`、`0b`/`0B`、`0o`/`0O`（`readNumber` 开头分支）
- 字符字面量 `'a'`（值域 0..255，超范围报 ILLEGAL，`readCharLit`）
- 科学计数法 `1e9`、`1.5e-3`（`e`/`E` 后须跟「可选正负号 + 至少一位数字」）
- Unicode 标识符（中文变量名），按码点推进而非按字节
