package com.nsoar.ide;

import com.intellij.lang.BracePair;
import com.intellij.lang.PairedBraceMatcher;
import com.intellij.psi.PsiFile;
import com.intellij.psi.tree.IElementType;
import com.nsoar.ide.lexer.NsoarTokenTypes;
import org.jetbrains.annotations.NotNull;
import org.jetbrains.annotations.Nullable;

/**
 * 括号匹配：{@code ()}、{@code []}、{@code {}}。
 */
public final class NsoarBraceMatcher implements PairedBraceMatcher {

    private static final BracePair[] PAIRS = {
            new BracePair(NsoarTokenTypes.LPAREN, NsoarTokenTypes.RPAREN, false),
            new BracePair(NsoarTokenTypes.LBRACKET, NsoarTokenTypes.RBRACKET, false),
            new BracePair(NsoarTokenTypes.LBRACE, NsoarTokenTypes.RBRACE, true),
    };

    @NotNull
    @Override
    public BracePair[] getPairs() {
        return PAIRS;
    }

    @Override
    public boolean isPairedBracesAllowedBeforeType(@NotNull IElementType lbraceType,
                                                   @Nullable IElementType contextType) {
        return true;
    }

    @Override
    public int getCodeConstructStart(PsiFile file, int openingBraceOffset) {
        return openingBraceOffset;
    }
}
