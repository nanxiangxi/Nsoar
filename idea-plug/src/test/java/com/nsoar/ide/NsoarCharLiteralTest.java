package com.nsoar.ide;

import com.intellij.psi.tree.IElementType;
import com.nsoar.ide.lexer.NsoarLexer;
import com.nsoar.ide.lexer.NsoarTokenTypes;
import org.junit.jupiter.api.Test;

import java.util.ArrayList;
import java.util.List;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertTrue;

/**
 * 字符字面量 {@code 'a'} 与字符串内单引号的词法测试。
 * <p>
 * 规则来源：编译器 {@code readCharLit} 与 {@code docs/语言文档/01_语法/10_string.md §2.1}。
 */
class NsoarCharLiteralTest {

    private static List<Token> significant(String text) {
        NsoarLexer lexer = new NsoarLexer();
        lexer.start(text);
        List<Token> result = new ArrayList<>();
        while (lexer.getTokenType() != null) {
            IElementType type = lexer.getTokenType();
            if (type != NsoarTokenTypes.WHITESPACE && type != NsoarTokenTypes.LINE_COMMENT) {
                result.add(new Token(type, lexer.getTokenText()));
            }
            lexer.advance();
        }
        return result;
    }

    @Test
    void basicCharLiteral() {
        List<Token> ts = significant("'a'");
        assertEquals(1, ts.size());
        assertEquals(NsoarTokenTypes.CHAR_LITERAL, ts.get(0).type);
        assertEquals("'a'", ts.get(0).text);
    }

    @Test
    void escapedCharLiterals() {
        String[] cases = {"'\\n'", "'\\t'", "'\\r'", "'\\0'", "'\\\\'", "'\\''", "'\"'"};
        for (String source : cases) {
            List<Token> ts = significant(source);
            assertEquals(1, ts.size(), source);
            assertEquals(NsoarTokenTypes.CHAR_LITERAL, ts.get(0).type, source);
            assertEquals(source, ts.get(0).text, source);
        }
    }

    @Test
    void switchCaseCharLiteralFromRealSource() {
        // 用户报告的真实代码：case '"':
        List<Token> ts = significant("case '\"':");
        assertEquals(NsoarTokenTypes.KEYWORD, ts.get(0).type);
        assertEquals(NsoarTokenTypes.CHAR_LITERAL, ts.get(1).type);
        assertEquals("'\"'", ts.get(1).text);
        assertEquals(NsoarTokenTypes.COLON, ts.get(2).type);
    }

    @Test
    void singleQuoteInsideStringIsNotCharLiteral() {
        List<Token> ts = significant("\"it's ok\"");
        assertEquals(1, ts.size());
        assertEquals(NsoarTokenTypes.STRING_LITERAL, ts.get(0).type);
        assertEquals("\"it's ok\"", ts.get(0).text);
    }

    @Test
    void escapedSingleQuoteInsideString() {
        List<Token> ts = significant("\"he said \\\"hi\\\" and \\'bye\\'\"");
        assertEquals(1, ts.size());
        assertEquals(NsoarTokenTypes.STRING_LITERAL, ts.get(0).type);
    }

    @Test
    void charLiteralInArrayAndMap() {
        List<Token> ts = significant("['a', 'b', 'c']");
        long chars = ts.stream().filter(t -> t.type == NsoarTokenTypes.CHAR_LITERAL).count();
        assertEquals(3, chars);
    }

    @Test
    void unclosedCharLiteralStopsAtLineEnd() {
        List<Token> ts = significant("val c := 'a\nval d := 'b'");
        // val, c, :=, 'a, val, d, :=, 'b'
        assertEquals(NsoarTokenTypes.CHAR_LITERAL, ts.get(3).type);
        assertEquals("'a", ts.get(3).text);
        // 后续行仍能正常切分
        assertTrue(ts.stream().anyMatch(t -> "'b'".equals(t.text)));
    }

    @Test
    void multiCodepointCharLiteralIsOneToken() {
        List<Token> ts = significant("'ab'");
        assertEquals(1, ts.size());
        assertEquals(NsoarTokenTypes.CHAR_LITERAL, ts.get(0).type);
        assertEquals("'ab'", ts.get(0).text);
    }

    @Test
    void coversWholeBufferWithCharLiterals() {
        String text = "val c := 'a'\nval q := '\"'\nval s := \"it's\"\n";
        int covered = 0;
        NsoarLexer lexer = new NsoarLexer();
        lexer.start(text);
        while (lexer.getTokenType() != null) {
            covered += lexer.getTokenText().length();
            lexer.advance();
        }
        assertEquals(text.length(), covered);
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
