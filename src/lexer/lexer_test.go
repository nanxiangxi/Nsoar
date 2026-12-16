package lexer

import (
	"testing"
)

func TestTokenizeBasic(t *testing.T) {
	input := `package main`
	tokens := Tokenize(input, "test.nsr")

	if len(tokens) < 2 {
		t.Fatalf("期望至少 2 个 token，得到 %d", len(tokens))
	}

	if tokens[0].Type != PACKAGE {
		t.Errorf("期望 PACKAGE，得到 %v", tokens[0].Type)
	}
	if tokens[1].Type != IDENT || tokens[1].Literal != "main" {
		t.Errorf("期望 IDENT 'main'，得到 %v '%s'", tokens[1].Type, tokens[1].Literal)
	}
}

func TestTokenizeKeywords(t *testing.T) {
	tests := []struct {
		input    string
		expected TokenType
	}{
		{"fn", FN},
		{"val", VAL},
		{"mut", MUT},
		{"if", IF},
		{"else", ELSE},
		{"for", FOR},
		{"r>", RETURN},
		{"struct", STRUCT},
		{"impl", IMPL},
		{"impt", IMPORT},
		// 旧关键字不再是保留字：会作为普通标识符，随后导入语句解析失败。
		{"import", IDENT},
		{"switch", SWITCH},
		{"case", CASE},
		{"interface", INTERFACE},
		{"type", TYPE},
		{"true", KW_TRUE},
		{"false", KW_FALSE},
		{"nil", KW_NIL},
	}

	for _, tt := range tests {
		tokens := Tokenize(tt.input, "test.nsr")
		if tokens[0].Type != tt.expected {
			t.Errorf("输入 '%s': 期望 %d，得到 %d", tt.input, tt.expected, tokens[0].Type)
		}
	}
}

func TestTokenizeOperators(t *testing.T) {
	tests := []struct {
		input    string
		expected TokenType
	}{
		{"+", PLUS},
		{"-", MINUS},
		{"*", STAR},
		{"/", SLASH},
		{"%", MOD},
		{"==", EQ},
		{"!=", NOT_EQ},
		{"<", LT},
		{">", GT},
		{"<=", LTE},
		{">=", GTE},
		{"&&", AND},
		{"||", OR},
		{"!", NOT},
		{"=", ASSIGN},
		{":=", COLON_EQ},
		{"->", ARROW},
	}

	for _, tt := range tests {
		tokens := Tokenize(tt.input, "test.nsr")
		if tokens[0].Type != tt.expected {
			t.Errorf("输入 '%s': 期望 %d，得到 %d", tt.input, tt.expected, tokens[0].Type)
		}
	}
}

func TestTokenizeLiterals(t *testing.T) {
	// 整数
	tokens := Tokenize("42", "test.nsr")
	if tokens[0].Type != INT_LIT || tokens[0].Literal != "42" {
		t.Errorf("整数字面量失败: %v %s", tokens[0].Type, tokens[0].Literal)
	}

	// 浮点数
	tokens = Tokenize("3.14", "test.nsr")
	if tokens[0].Type != FLOAT_LIT || tokens[0].Literal != "3.14" {
		t.Errorf("浮点字面量失败: %v %s", tokens[0].Type, tokens[0].Literal)
	}

	// 字符串
	tokens = Tokenize(`"hello"`, "test.nsr")
	if tokens[0].Type != STRING_LIT || tokens[0].Literal != "hello" {
		t.Errorf("字符串字面量失败: %v '%s'", tokens[0].Type, tokens[0].Literal)
	}
}

func TestTokenizeComments(t *testing.T) {
	input := `// 这是注释
val x := 10`
	tokens := Tokenize(input, "test.nsr")

	// 注释应被跳过，第一个 token 应该是 val
	if tokens[0].Type != VAL {
		t.Errorf("注释后期望 VAL，得到 %v", tokens[0].Type)
	}
}

func TestTokenizeBlockComment(t *testing.T) {
	input := `/* 块注释 */ val x := 10`
	tokens := Tokenize(input, "test.nsr")

	if tokens[0].Type != VAL {
		t.Errorf("块注释后期望 VAL，得到 %v", tokens[0].Type)
	}
}

func TestSourcePosition(t *testing.T) {
	input := `val x := 10`
	tokens := Tokenize(input, "test.nsr")

	if tokens[0].Pos.Line != 1 {
		t.Errorf("行号错误: 期望 1，得到 %d", tokens[0].Pos.Line)
	}
	if tokens[0].Pos.File != "test.nsr" {
		t.Errorf("文件名错误: 期望 'test.nsr'，得到 '%s'", tokens[0].Pos.File)
	}
}

func TestNewlineDetection(t *testing.T) {
	// 同一行：无换行
	input := `val x := 10`
	tokens := Tokenize(input, "test.nsr")
	// val, x, :=, 10, EOF
	for i := 0; i < len(tokens)-1; i++ {
		if tokens[i].NewlineAfter {
			t.Errorf("Token %d ('%s') 不应有换行", i, tokens[i].Literal)
		}
	}

	// 不同行：有换行
	input = "val x\n:= 10"
	tokens = Tokenize(input, "test.nsr")
	// val, x(换行), :=, 10, EOF
	if !tokens[1].NewlineAfter {
		t.Errorf("Token 1 ('%s') 应该有换行", tokens[1].Literal)
	}
	if tokens[2].NewlineAfter {
		t.Errorf("Token 2 ('%s') 不应有换行", tokens[2].Literal)
	}
}

func TestYieldKeyword(t *testing.T) {
	tests := []struct {
		input    string
		expected TokenType
	}{
		{"y>", YIELD},
		{"r>", RETURN},
	}

	for _, tt := range tests {
		tokens := Tokenize(tt.input, "test.nsr")
		if tokens[0].Type != tt.expected {
			t.Errorf("输入 '%s': 期望 %d，得到 %d", tt.input, tt.expected, tokens[0].Type)
		}
	}
}

func TestBitwiseOperators(t *testing.T) {
	tests := []struct {
		input    string
		expected TokenType
	}{
		{"&", BIT_AND},
		{"|", BIT_OR},
		{"^", BIT_XOR},
		{"&^", BIT_CLEAR},
		{"<<", LEFT_SHIFT},
		{">>", RIGHT_SHIFT},
	}

	for _, tt := range tests {
		tokens := Tokenize(tt.input, "test.nsr")
		if tokens[0].Type != tt.expected {
			t.Errorf("输入 '%s': 期望 %d，得到 %d", tt.input, tt.expected, tokens[0].Type)
		}
	}
}

func TestStringEscapes(t *testing.T) {
	tests := []struct {
		input    string
		expected string
	}{
		{`"hello\n"`, "hello\n"},
		{`"tab\there"`, "tab\there"},
		{`"quote\"end"`, "quote\"end"},
		{`"back\\slash"`, "back\\slash"},
	}

	for _, tt := range tests {
		tokens := Tokenize(tt.input, "test.nsr")
		if tokens[0].Type != STRING_LIT {
			t.Errorf("输入 %s: 期望 STRING_LIT，得到 %d", tt.input, tokens[0].Type)
		}
		if tokens[0].Literal != tt.expected {
			t.Errorf("输入 %s: 期望 '%s'，得到 '%s'", tt.input, tt.expected, tokens[0].Literal)
		}
	}
}

func TestIllegalCharacter(t *testing.T) {
	input := `val @ x`
	tokens := Tokenize(input, "test.nsr")
	// val, ILLEGAL(@), x, EOF
	if tokens[1].Type != ILLEGAL {
		t.Errorf("期望 ILLEGAL，得到 %d", tokens[1].Type)
	}
	if tokens[1].Literal != "@" {
		t.Errorf("期望 '@'，得到 '%s'", tokens[1].Literal)
	}
}

func TestUnclosedString(t *testing.T) {
	input := `"unclosed`
	tokens := Tokenize(input, "test.nsr")
	if tokens[0].Type != ILLEGAL {
		t.Errorf("期望 ILLEGAL，得到 %d", tokens[0].Type)
	}
}

func TestLineNumberTracking(t *testing.T) {
	input := "val x\nval y\nval z"
	tokens := Tokenize(input, "test.nsr")
	// val(1), x(1), val(2), y(2), val(3), z(3), EOF
	expectedLines := []int{1, 1, 2, 2, 3, 3}
	for i, expected := range expectedLines {
		if tokens[i].Pos.Line != expected {
			t.Errorf("Token %d ('%s'): 期望行号 %d，得到 %d", i, tokens[i].Literal, expected, tokens[i].Pos.Line)
		}
	}
}

func TestMultiLineBlockComment(t *testing.T) {
	input := `/* 多行
注释 */ val x`
	tokens := Tokenize(input, "test.nsr")
	if tokens[0].Type != VAL {
		t.Errorf("期望 VAL，得到 %d", tokens[0].Type)
	}
	// 注释跨越两行，val 应该在第 2 行
	if tokens[0].Pos.Line != 2 {
		t.Errorf("期望行号 2，得到 %d", tokens[0].Pos.Line)
	}
}

func TestSingleLineBlockComment(t *testing.T) {
	input := `/* 注释 */ val x`
	tokens := Tokenize(input, "test.nsr")
	if tokens[0].Type != VAL {
		t.Errorf("期望 VAL，得到 %d", tokens[0].Type)
	}
}
