package com.nsoar.ide;

import com.intellij.codeInsight.editorActions.QuoteHandler;
import com.intellij.openapi.editor.Editor;
import com.intellij.openapi.editor.highlighter.HighlighterIterator;
import com.intellij.psi.tree.IElementType;
import com.nsoar.ide.lexer.NsoarTokenTypes;

/**
 * 双引号自动配对。Nsoar 字符串只用 {@code "}，没有字符字面量。
 */
public final class NsoarQuoteHandler implements QuoteHandler {

    @Override
    public boolean isClosingQuote(HighlighterIterator iterator, int offset) {
        IElementType type = iterator.getTokenType();
        if (type != NsoarTokenTypes.STRING_LITERAL) {
            return false;
        }
        int start = iterator.getStart();
        int end = iterator.getEnd();
        return offset == end - 1 && end - start >= 2;
    }

    @Override
    public boolean isOpeningQuote(HighlighterIterator iterator, int offset) {
        IElementType type = iterator.getTokenType();
        if (type != NsoarTokenTypes.STRING_LITERAL) {
            return false;
        }
        return offset == iterator.getStart();
    }

    @Override
    public boolean hasNonClosedLiteral(Editor editor, HighlighterIterator iterator, int offset) {
        IElementType type = iterator.getTokenType();
        if (type != NsoarTokenTypes.STRING_LITERAL) {
            return false;
        }
        CharSequence text = editor.getDocument().getCharsSequence();
        return iterator.getEnd() >= text.length() || text.charAt(iterator.getEnd() - 1) != '"';
    }

    @Override
    public boolean isInsideLiteral(HighlighterIterator iterator) {
        return iterator.getTokenType() == NsoarTokenTypes.STRING_LITERAL;
    }
}
