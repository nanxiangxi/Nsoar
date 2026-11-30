package com.nsoar.ide.module;

import com.intellij.lang.ASTNode;
import com.intellij.lang.ParserDefinition;
import com.intellij.lang.PsiParser;
import com.intellij.lexer.Lexer;
import com.intellij.openapi.project.Project;
import com.intellij.psi.FileViewProvider;
import com.intellij.psi.PsiElement;
import com.intellij.psi.PsiFile;
import com.intellij.psi.tree.IFileElementType;
import com.intellij.psi.tree.TokenSet;
import com.nsoar.ide.psi.NsoarPsiElement;
import org.jetbrains.annotations.NotNull;

/**
 * {@code nsoar.mod} / {@code nsoar.lock} 的解析定义（扁平 AST）。
 */
public final class NsoarManifestParserDefinition implements ParserDefinition {

    public static final IFileElementType FILE = new IFileElementType(NsoarManifestLanguage.INSTANCE);

    @NotNull
    @Override
    public Lexer createLexer(Project project) {
        return new NsoarManifestLexer();
    }

    @NotNull
    @Override
    public PsiParser createParser(Project project) {
        return (root, builder) -> {
            PsiBuilderMarker marker = PsiBuilderMarker.start(builder);
            while (!builder.eof()) {
                builder.advanceLexer();
            }
            marker.done(root);
            return builder.getTreeBuilt();
        };
    }

    @NotNull
    @Override
    public IFileElementType getFileNodeType() {
        return FILE;
    }

    @NotNull
    @Override
    public TokenSet getWhitespaceTokens() {
        return NsoarManifestTokenTypes.WHITESPACES;
    }

    @NotNull
    @Override
    public TokenSet getCommentTokens() {
        return NsoarManifestTokenTypes.COMMENTS;
    }

    @NotNull
    @Override
    public TokenSet getStringLiteralElements() {
        return NsoarManifestTokenTypes.STRINGS;
    }

    @NotNull
    @Override
    public PsiElement createElement(ASTNode node) {
        return new NsoarPsiElement(node);
    }

    @NotNull
    @Override
    public PsiFile createFile(FileViewProvider viewProvider) {
        return new NsoarManifestPsiFile(viewProvider);
    }

    /** 极小的 marker 封装，避免在 lambda 中重复写 try/finally。 */
    private static final class PsiBuilderMarker {
        private final com.intellij.lang.PsiBuilder.Marker marker;

        private PsiBuilderMarker(com.intellij.lang.PsiBuilder.Marker marker) {
            this.marker = marker;
        }

        static PsiBuilderMarker start(com.intellij.lang.PsiBuilder builder) {
            return new PsiBuilderMarker(builder.mark());
        }

        void done(com.intellij.psi.tree.IElementType type) {
            marker.done(type);
        }
    }
}
