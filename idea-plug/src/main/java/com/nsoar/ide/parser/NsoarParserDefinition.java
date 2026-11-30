package com.nsoar.ide.parser;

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
import com.nsoar.ide.lang.NsoarLanguage;
import com.nsoar.ide.lexer.NsoarLexer;
import com.nsoar.ide.lexer.NsoarTokenTypes;
import com.nsoar.ide.psi.NsoarPsiElement;
import com.nsoar.ide.psi.NsoarPsiFile;
import org.jetbrains.annotations.NotNull;

/**
 * Nsoar 语言解析定义。
 */
public final class NsoarParserDefinition implements ParserDefinition {

    public static final IFileElementType FILE = new IFileElementType(NsoarLanguage.INSTANCE);

    @NotNull
    @Override
    public Lexer createLexer(Project project) {
        return new NsoarLexer();
    }

    @NotNull
    @Override
    public PsiParser createParser(Project project) {
        return new NsoarParser();
    }

    @NotNull
    @Override
    public IFileElementType getFileNodeType() {
        return FILE;
    }

    @NotNull
    @Override
    public TokenSet getWhitespaceTokens() {
        return NsoarTokenTypes.WHITESPACES;
    }

    @NotNull
    @Override
    public TokenSet getCommentTokens() {
        return NsoarTokenTypes.COMMENTS;
    }

    @NotNull
    @Override
    public TokenSet getStringLiteralElements() {
        return NsoarTokenTypes.STRINGS;
    }

    @NotNull
    @Override
    public PsiElement createElement(ASTNode node) {
        return new NsoarPsiElement(node);
    }

    @NotNull
    @Override
    public PsiFile createFile(FileViewProvider viewProvider) {
        return new NsoarPsiFile(viewProvider);
    }
}
