package com.nsoar.ide;

import com.intellij.psi.tree.IElementType;
import com.nsoar.ide.highlight.NsoarSyntaxHighlighter;
import com.nsoar.ide.lexer.NsoarLexer;
import com.nsoar.ide.lexer.NsoarTokenTypes;
import org.junit.jupiter.api.Test;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertTrue;

/**
 * 高亮映射测试：确保每个词法单元都能落到颜色键上。
 */
class NsoarSyntaxHighlighterTest {

    private static final IElementType[] ALL_TOKENS = {
            NsoarTokenTypes.KEYWORD,
            NsoarTokenTypes.TYPE_KEYWORD,
            NsoarTokenTypes.BOOLEAN_LITERAL,
            NsoarTokenTypes.NIL_LITERAL,
            NsoarTokenTypes.IDENTIFIER,
            NsoarTokenTypes.INTEGER_LITERAL,
            NsoarTokenTypes.FLOAT_LITERAL,
            NsoarTokenTypes.STRING_LITERAL,
            NsoarTokenTypes.LINE_COMMENT,
            NsoarTokenTypes.BLOCK_COMMENT,
            NsoarTokenTypes.OPERATOR,
            NsoarTokenTypes.ASSIGN,
            NsoarTokenTypes.ARROW,
            NsoarTokenTypes.BANG_ARROW,
            NsoarTokenTypes.LBRACE,
            NsoarTokenTypes.RBRACE,
            NsoarTokenTypes.LBRACKET,
            NsoarTokenTypes.RBRACKET,
            NsoarTokenTypes.LPAREN,
            NsoarTokenTypes.RPAREN,
            NsoarTokenTypes.COMMA,
            NsoarTokenTypes.DOT,
            NsoarTokenTypes.COLON,
            NsoarTokenTypes.SEMICOLON,
            NsoarTokenTypes.BAD_CHARACTER,
    };

    @Test
    void everyTokenHasColor() {
        NsoarSyntaxHighlighter highlighter = new NsoarSyntaxHighlighter();
        for (IElementType token : ALL_TOKENS) {
            assertTrue(highlighter.getTokenHighlights(token).length > 0, "缺少颜色: " + token);
        }
    }

    @Test
    void unknownTokenHasNoColor() {
        NsoarSyntaxHighlighter highlighter = new NsoarSyntaxHighlighter();
        assertEquals(0, highlighter.getTokenHighlights(NsoarTokenTypes.WHITESPACE).length);
        assertEquals(0, highlighter.getTokenHighlights(NsoarTokenTypes.FILE).length);
    }

    @Test
    void highlighterUsesNsoarLexer() {
        NsoarSyntaxHighlighter highlighter = new NsoarSyntaxHighlighter();
        assertNotNull(highlighter.getHighlightingLexer());
        assertTrue(highlighter.getHighlightingLexer() instanceof NsoarLexer);
    }
}
