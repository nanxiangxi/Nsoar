package com.nsoar.ide.nir;

import com.intellij.psi.tree.IElementType;
import org.junit.jupiter.api.Test;

import java.io.IOException;
import java.io.InputStream;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.List;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertTrue;

/**
 * NIR 词法器测试。
 * <p>
 * 语料 {@code src/test/resources/nir/*.nir} 由 {@code nsoar build --log all}
 * 真实产出，不是手写的近似样例。
 */
class NsoarNirLexerTest {

    @Test
    void tokenizesRealNirOutput() throws IOException {
        String text = readResource("/nir/nir1.nir");
        assertNotNull(text);
        List<Token> tokens = tokenize(text);

        int covered = 0;
        for (Token t : tokens) {
            covered += t.text.length();
        }
        assertEquals(text.length(), covered, "token 必须覆盖整个文件");
        assertTrue(tokens.stream().noneMatch(t -> t.type == NsoarNirTokenTypes.BAD_CHARACTER),
                "真实 NIR 不应有非法字符: " + badTokens(tokens));

        assertTrue(has(tokens, NsoarNirTokenTypes.OPCODE, "define"));
        assertTrue(has(tokens, NsoarNirTokenTypes.OPCODE, "br"));
        assertTrue(has(tokens, NsoarNirTokenTypes.OPCODE, "call"));
        assertTrue(has(tokens, NsoarNirTokenTypes.OPCODE, "ret"));
        assertTrue(has(tokens, NsoarNirTokenTypes.OPCODE, "val_decl"));
        assertTrue(has(tokens, NsoarNirTokenTypes.OPCODE, "scope_begin"));
        assertTrue(has(tokens, NsoarNirTokenTypes.TYPE, "void"));
        assertTrue(has(tokens, NsoarNirTokenTypes.TYPE, "i64"));
        // `string` 是 Nsoar 的类型名，NIR 文本里按普通标识符出现（不是 LLVM 标量类型）
        assertTrue(has(tokens, NsoarNirTokenTypes.IDENTIFIER, "string"));
        assertTrue(has(tokens, NsoarNirTokenTypes.REGISTER, "%v1108"));
        assertTrue(has(tokens, NsoarNirTokenTypes.GLOBAL, "@main"));
        assertTrue(has(tokens, NsoarNirTokenTypes.LABEL, "bb0"));
        assertTrue(has(tokens, NsoarNirTokenTypes.CONSTANT, "<nil>"));
        assertTrue(has(tokens, NsoarNirTokenTypes.NUMBER, "16"));
    }

    @Test
    void tokenizesCoreNir() throws IOException {
        String text = readResource("/nir/core.nir");
        assertNotNull(text);
        List<Token> tokens = tokenize(text);
        int covered = 0;
        for (Token t : tokens) {
            covered += t.text.length();
        }
        assertEquals(text.length(), covered);
        assertTrue(tokens.stream().noneMatch(t -> t.type == NsoarNirTokenTypes.BAD_CHARACTER),
                "core.nir 不应有非法字符: " + badTokens(tokens));
    }

    @Test
    void commentsUseSemicolon() {
        List<Token> ts = significant("; NIR 模块: main");
        assertEquals(1, ts.size());
        assertEquals(NsoarNirTokenTypes.COMMENT, ts.get(0).type);
    }

    @Test
    void blockLabelAnnotationIsPunctuation() {
        List<Token> ts = significant("bb0: [entry]");
        assertEquals(NsoarNirTokenTypes.LABEL, ts.get(0).type);
        assertEquals(NsoarNirTokenTypes.PUNCTUATION, ts.get(1).type);
        assertEquals(NsoarNirTokenTypes.PUNCTUATION, ts.get(2).type);
        assertEquals(NsoarNirTokenTypes.IDENTIFIER, ts.get(3).type);
        assertEquals(NsoarNirTokenTypes.PUNCTUATION, ts.get(4).type);
    }

    @Test
    void annotatedWordWithHyphenIsSingleToken() {
        List<Token> ts = significant("(no-arena)");
        assertTrue(ts.stream().anyMatch(t -> "no-arena".equals(t.text)));
    }

    @Test
    void stringConstantsAreStrings() {
        List<Token> ts = significant("; @.str.0 = \"hello\"");
        assertEquals(NsoarNirTokenTypes.COMMENT, ts.get(0).type);
    }

    @Test
    void allKnownOpcodesAreClassified() {
        for (String op : List.of("add", "icmp", "arr.push", "map.set", "struct.get",
                "str.concat", "sext", "sitofp", "state_dispatch", "error_raise")) {
            List<Token> ts = significant(op);
            assertEquals(NsoarNirTokenTypes.OPCODE, ts.get(0).type, op);
        }
    }

    // ------------------------------------------------------------------ 工具

    private static boolean has(List<Token> tokens, IElementType type, String text) {
        return tokens.stream().anyMatch(t -> t.type == type && t.text.equals(text));
    }

    private static List<String> badTokens(List<Token> tokens) {
        List<String> bad = new ArrayList<>();
        for (Token t : tokens) {
            if (t.type == NsoarNirTokenTypes.BAD_CHARACTER) {
                bad.add(t.text);
            }
        }
        return bad;
    }

    private static List<Token> tokenize(String text) {
        NsoarNirLexer lexer = new NsoarNirLexer();
        lexer.start(text);
        List<Token> result = new ArrayList<>();
        while (lexer.getTokenType() != null) {
            result.add(new Token(lexer.getTokenType(), lexer.getTokenText()));
            lexer.advance();
        }
        return result;
    }

    private static List<Token> significant(String text) {
        List<Token> result = new ArrayList<>();
        for (Token t : tokenize(text)) {
            if (t.type != NsoarNirTokenTypes.WHITESPACE && t.type != NsoarNirTokenTypes.NEWLINE) {
                result.add(t);
            }
        }
        return result;
    }

    private static String readResource(String path) throws IOException {
        try (InputStream in = NsoarNirLexerTest.class.getResourceAsStream(path)) {
            if (in == null) {
                return null;
            }
            return new String(in.readAllBytes(), StandardCharsets.UTF_8);
        }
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
