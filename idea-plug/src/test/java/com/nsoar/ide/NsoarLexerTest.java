package com.nsoar.ide;

import com.intellij.psi.tree.IElementType;
import com.nsoar.ide.lexer.NsoarLexer;
import com.nsoar.ide.lexer.NsoarTokenTypes;
import org.junit.jupiter.api.Test;

import java.util.ArrayList;
import java.util.List;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertTrue;

/**
 * 词法器单元测试：直接驱动 {@link NsoarLexer}，不依赖 IDE 运行时。
 */
class NsoarLexerTest {

    private static List<Token> tokenize(String text) {
        NsoarLexer lexer = new NsoarLexer();
        lexer.start(text);
        List<Token> tokens = new ArrayList<>();
        while (lexer.getTokenType() != null) {
            tokens.add(new Token(lexer.getTokenType(), lexer.getTokenText()));
            lexer.advance();
        }
        return tokens;
    }

    private static List<Token> significant(String text) {
        List<Token> result = new ArrayList<>();
        for (Token token : tokenize(text)) {
            if (token.type != NsoarTokenTypes.WHITESPACE) {
                result.add(token);
            }
        }
        return result;
    }

    @Test
    void coversWholeBuffer() {
        String text = "package main\n\nfn main()\n{\n    val x := 1\n}\n";
        int covered = 0;
        for (Token token : tokenize(text)) {
            covered += token.text.length();
        }
        assertEquals(text.length(), covered);
    }

    @Test
    void classifiesKeywordsAndTypes() {
        List<Token> tokens = significant("fn main() { val mut x i64 = 1 }");
        assertEquals(NsoarTokenTypes.KEYWORD, tokens.get(0).type);
        assertEquals("fn", tokens.get(0).text);
        // fn 之后的名字是声明名（语义细分后的 token 类型）
        assertEquals(NsoarTokenTypes.DECLARATION_NAME, tokens.get(1).type);
        assertEquals(NsoarTokenTypes.KEYWORD, tokens.get(5).type);
        assertEquals("val", tokens.get(5).text);
        assertEquals(NsoarTokenTypes.KEYWORD, tokens.get(6).type);
        assertEquals("mut", tokens.get(6).text);
        // D358：类型只有 i8…i128 / u8…u128 / f32 / f64 一种写法
        assertEquals(NsoarTokenTypes.TYPE_KEYWORD, tokens.get(8).type);
        assertEquals("i64", tokens.get(8).text);
    }

    @Test
    void recognizesReturnAndYieldSugar() {
        List<Token> tokens = significant("r> 1\ny> 2");
        assertEquals(NsoarTokenTypes.KEYWORD, tokens.get(0).type);
        assertEquals("r>", tokens.get(0).text);
        assertEquals(NsoarTokenTypes.KEYWORD, tokens.get(2).type);
        assertEquals("y>", tokens.get(2).text);
    }

    @Test
    void distinguishesComparisonFromReturnSugar() {
        List<Token> tokens = significant("if r > 1 { }");
        assertEquals(NsoarTokenTypes.IDENTIFIER, tokens.get(1).type);
        assertEquals("r", tokens.get(1).text);
        assertEquals(NsoarTokenTypes.OPERATOR, tokens.get(2).type);
        assertEquals(">", tokens.get(2).text);
    }

    @Test
    void tokenizesNumbers() {
        List<Token> tokens = significant("1 2.5 0xFF 0b1010 0o17");
        assertEquals(NsoarTokenTypes.INTEGER_LITERAL, tokens.get(0).type);
        assertEquals(NsoarTokenTypes.FLOAT_LITERAL, tokens.get(1).type);
        assertEquals(NsoarTokenTypes.INTEGER_LITERAL, tokens.get(2).type);
        assertEquals("0xFF", tokens.get(2).text);
        assertEquals(NsoarTokenTypes.INTEGER_LITERAL, tokens.get(3).type);
        assertEquals("0b1010", tokens.get(3).text);
        assertEquals(NsoarTokenTypes.INTEGER_LITERAL, tokens.get(4).type);
        assertEquals("0o17", tokens.get(4).text);
    }

    @Test
    void tokenizesCommentsAndStrings() {
        List<Token> tokens = significant("// line\nval s := \"a\\\"b\" /* block */");
        assertEquals(NsoarTokenTypes.LINE_COMMENT, tokens.get(0).type);
        assertEquals("// line", tokens.get(0).text);
        assertTrue(tokens.stream().anyMatch(t -> t.type == NsoarTokenTypes.STRING_LITERAL));
        assertEquals(NsoarTokenTypes.BLOCK_COMMENT, tokens.get(tokens.size() - 1).type);
        assertEquals("/* block */", tokens.get(tokens.size() - 1).text);
    }

    @Test
    void unterminatedStringStopsAtEnd() {
        List<Token> tokens = significant("val s := \"abc");
        Token last = tokens.get(tokens.size() - 1);
        assertEquals(NsoarTokenTypes.STRING_LITERAL, last.type);
        assertEquals("\"abc", last.text);
    }

    @Test
    void unterminatedBlockCommentStopsAtEnd() {
        List<Token> tokens = significant("/* abc");
        Token last = tokens.get(tokens.size() - 1);
        assertEquals(NsoarTokenTypes.BLOCK_COMMENT, last.type);
        assertEquals("/* abc", last.text);
    }

    @Test
    void recognizesMultiCharOperators() {
        List<Token> tokens = significant(":= :: -> !> == != <= >= << >> && || &^");
        List<IElementType> expected = List.of(
                NsoarTokenTypes.ASSIGN,
                NsoarTokenTypes.COLON,
                NsoarTokenTypes.ARROW,
                NsoarTokenTypes.BANG_ARROW,
                NsoarTokenTypes.OPERATOR,
                NsoarTokenTypes.OPERATOR,
                NsoarTokenTypes.OPERATOR,
                NsoarTokenTypes.OPERATOR,
                NsoarTokenTypes.OPERATOR,
                NsoarTokenTypes.OPERATOR,
                NsoarTokenTypes.OPERATOR,
                NsoarTokenTypes.OPERATOR,
                NsoarTokenTypes.OPERATOR);
        assertEquals(expected.size(), tokens.size());
        for (int i = 0; i < expected.size(); i++) {
            assertEquals(expected.get(i), tokens.get(i).type, "token #" + i + " = " + tokens.get(i).text);
        }
    }

    @Test
    void identifiesIllegalCharacter() {
        List<Token> tokens = significant("val x := 1 @ 2");
        assertTrue(tokens.stream().anyMatch(t -> t.type == NsoarTokenTypes.BAD_CHARACTER && "@".equals(t.text)));
    }

    @Test
    void lexerCanRestart() {
        NsoarLexer lexer = new NsoarLexer();
        lexer.start("val a := 1");
        assertNotNull(lexer.getTokenType());
        lexer.start("fn main() {}", 3, 10, 0);
        assertEquals("main", lexer.getTokenText());
    }

    private static final class Token {
        final IElementType type;
        final String text;

        Token(IElementType type, String text) {
            this.type = type;
            this.text = text;
        }
    }
}
