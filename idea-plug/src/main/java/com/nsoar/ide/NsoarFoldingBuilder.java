package com.nsoar.ide;

import com.intellij.lang.ASTNode;
import com.intellij.lang.folding.FoldingBuilderEx;
import com.intellij.lang.folding.FoldingDescriptor;
import com.intellij.openapi.editor.Document;
import com.intellij.openapi.project.DumbAware;
import com.intellij.openapi.util.TextRange;
import com.intellij.psi.PsiElement;
import com.nsoar.ide.lexer.NsoarLexer;
import com.nsoar.ide.lexer.NsoarTokenTypes;
import org.jetbrains.annotations.NotNull;
import org.jetbrains.annotations.Nullable;

import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.Deque;
import java.util.List;

/**
 * 代码折叠：
 * <ul>
 *   <li>跨行的 {@code { ... }} / {@code ( ... )} / {@code [ ... ]}</li>
 *   <li>跨行的块注释</li>
 * </ul>
 * 基于词法器扫描文本，不依赖结构化 AST。
 */
public final class NsoarFoldingBuilder extends FoldingBuilderEx implements DumbAware {

    @NotNull
    @Override
    public FoldingDescriptor[] buildFoldRegions(@NotNull PsiElement root,
                                                @NotNull Document document,
                                                boolean quick) {
        CharSequence text = document.getCharsSequence();
        if (text.length() == 0) {
            return new FoldingDescriptor[0];
        }

        List<FoldingDescriptor> descriptors = new ArrayList<>();
        Deque<Open> stack = new ArrayDeque<>();
        NsoarLexer lexer = new NsoarLexer();
        lexer.start(text);

        while (lexer.getTokenType() != null) {
            int start = lexer.getTokenStart();
            int end = lexer.getTokenEnd();

            if (lexer.getTokenType() == NsoarTokenTypes.BLOCK_COMMENT) {
                if (document.getLineNumber(start) != document.getLineNumber(Math.max(start, end - 1))) {
                    descriptors.add(new FoldingDescriptor(root, new TextRange(start, end)));
                }
            } else if (lexer.getTokenType() == NsoarTokenTypes.LBRACE
                    || lexer.getTokenType() == NsoarTokenTypes.LPAREN
                    || lexer.getTokenType() == NsoarTokenTypes.LBRACKET) {
                stack.push(new Open(lexer.getTokenType(), start));
            } else if (lexer.getTokenType() == NsoarTokenTypes.RBRACE
                    || lexer.getTokenType() == NsoarTokenTypes.RPAREN
                    || lexer.getTokenType() == NsoarTokenTypes.RBRACKET) {
                if (!stack.isEmpty()) {
                    Open open = stack.pop();
                    if (matches(open.type, lexer.getTokenType())
                            && document.getLineNumber(open.start) < document.getLineNumber(start)) {
                        descriptors.add(new FoldingDescriptor(root, new TextRange(open.start, end)));
                    }
                }
            }
            lexer.advance();
        }

        return descriptors.toArray(new FoldingDescriptor[0]);
    }

    private static boolean matches(Object open, Object close) {
        return (open == NsoarTokenTypes.LBRACE && close == NsoarTokenTypes.RBRACE)
                || (open == NsoarTokenTypes.LPAREN && close == NsoarTokenTypes.RPAREN)
                || (open == NsoarTokenTypes.LBRACKET && close == NsoarTokenTypes.RBRACKET);
    }

    @Nullable
    @Override
    public String getPlaceholderText(@NotNull ASTNode node) {
        return "{...}";
    }

    @Override
    public boolean isCollapsedByDefault(@NotNull ASTNode node) {
        return false;
    }

    private static final class Open {
        final Object type;
        final int start;

        Open(Object type, int start) {
            this.type = type;
            this.start = start;
        }
    }
}
