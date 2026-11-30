package com.nsoar.ide.highlight;

import com.intellij.lexer.Lexer;
import com.intellij.openapi.editor.DefaultLanguageHighlighterColors;
import com.intellij.openapi.editor.HighlighterColors;
import com.intellij.openapi.editor.colors.TextAttributesKey;
import com.intellij.openapi.fileTypes.SyntaxHighlighterBase;
import com.intellij.psi.tree.IElementType;
import com.nsoar.ide.lexer.NsoarLexer;
import com.nsoar.ide.lexer.NsoarTokenTypes;
import org.jetbrains.annotations.NotNull;

import java.util.HashMap;
import java.util.Map;

/**
 * Nsoar 语法高亮器。所有颜色键都以 {@code NSOAR_} 开头，
 * 便于用户在颜色设置页单独调整。
 */
public final class NsoarSyntaxHighlighter extends SyntaxHighlighterBase {

    private static TextAttributesKey key(String name, TextAttributesKey fallback) {
        return TextAttributesKey.createTextAttributesKey(name, fallback);
    }

    public static final TextAttributesKey KEYWORD =
            key("NSOAR_KEYWORD", DefaultLanguageHighlighterColors.KEYWORD);
    public static final TextAttributesKey TYPE_KEYWORD =
            key("NSOAR_TYPE_KEYWORD", DefaultLanguageHighlighterColors.KEYWORD);
    public static final TextAttributesKey CONSTANT =
            key("NSOAR_CONSTANT", DefaultLanguageHighlighterColors.CONSTANT);
    /**
     * 普通标识符（变量名、参数名、未判定语义的名字）。
     * 兜底用 {@code LOCAL_VARIABLE} 而不是 {@code IDENTIFIER}：
     * 多数主题里 {@code IDENTIFIER} 与正文同色，看起来就是「没有高亮」。
     */
    public static final TextAttributesKey IDENTIFIER =
            key("NSOAR_IDENTIFIER", DefaultLanguageHighlighterColors.LOCAL_VARIABLE);
    /** 函数调用名：{@code foo(...)}、{@code pkg.Foo(...)}、{@code obj.method(...)}。 */
    public static final TextAttributesKey FUNCTION_CALL =
            key("NSOAR_FUNCTION_CALL", DefaultLanguageHighlighterColors.FUNCTION_CALL);
    /** 方法调用名（{@code recv.name(...)} 中点号之后的名字）。 */
    public static final TextAttributesKey METHOD_CALL =
            key("NSOAR_METHOD_CALL", DefaultLanguageHighlighterColors.INSTANCE_METHOD);
    /** 类型名（PascalCase 且后接 {@code {} / {@code <} / 类型位置）。 */
    public static final TextAttributesKey TYPE_NAME =
            key("NSOAR_TYPE_NAME", DefaultLanguageHighlighterColors.CLASS_NAME);
    /** 字段 / 成员访问名（点号之后、不跟括号）。 */
    public static final TextAttributesKey FIELD =
            key("NSOAR_FIELD", DefaultLanguageHighlighterColors.INSTANCE_FIELD);
    /** 声明位置的名字：{@code fn NAME}、{@code struct NAME}、{@code val NAME} 等。 */
    public static final TextAttributesKey DECLARATION =
            key("NSOAR_DECLARATION", DefaultLanguageHighlighterColors.FUNCTION_DECLARATION);
    /** 参数名（函数签名括号内）。 */
    public static final TextAttributesKey PARAMETER =
            key("NSOAR_PARAMETER", DefaultLanguageHighlighterColors.PARAMETER);
    /** 包名（{@code pkg.Name} 中的 pkg）。 */
    public static final TextAttributesKey PACKAGE =
            key("NSOAR_PACKAGE", DefaultLanguageHighlighterColors.CLASS_REFERENCE);
    public static final TextAttributesKey NUMBER =
            key("NSOAR_NUMBER", DefaultLanguageHighlighterColors.NUMBER);
    public static final TextAttributesKey STRING =
            key("NSOAR_STRING", DefaultLanguageHighlighterColors.STRING);
    /** 字符字面量 'a'：数值常量，与布尔/nil 同色。 */
    public static final TextAttributesKey CHAR_LITERAL =
            key("NSOAR_CHAR_LITERAL", DefaultLanguageHighlighterColors.CONSTANT);
    public static final TextAttributesKey LINE_COMMENT =
            key("NSOAR_LINE_COMMENT", DefaultLanguageHighlighterColors.LINE_COMMENT);
    public static final TextAttributesKey BLOCK_COMMENT =
            key("NSOAR_BLOCK_COMMENT", DefaultLanguageHighlighterColors.BLOCK_COMMENT);
    public static final TextAttributesKey OPERATION_SIGN =
            key("NSOAR_OPERATION_SIGN", DefaultLanguageHighlighterColors.OPERATION_SIGN);
    public static final TextAttributesKey BANG_ARROW =
            key("NSOAR_BANG_ARROW", DefaultLanguageHighlighterColors.OPERATION_SIGN);
    public static final TextAttributesKey BRACES =
            key("NSOAR_BRACES", DefaultLanguageHighlighterColors.BRACES);
    public static final TextAttributesKey BRACKETS =
            key("NSOAR_BRACKETS", DefaultLanguageHighlighterColors.BRACKETS);
    public static final TextAttributesKey PARENTHESES =
            key("NSOAR_PARENTHESES", DefaultLanguageHighlighterColors.PARENTHESES);
    public static final TextAttributesKey COMMA =
            key("NSOAR_COMMA", DefaultLanguageHighlighterColors.COMMA);
    public static final TextAttributesKey DOT =
            key("NSOAR_DOT", DefaultLanguageHighlighterColors.DOT);
    public static final TextAttributesKey COLON =
            key("NSOAR_COLON", DefaultLanguageHighlighterColors.OPERATION_SIGN);
    public static final TextAttributesKey SEMICOLON =
            key("NSOAR_SEMICOLON", DefaultLanguageHighlighterColors.SEMICOLON);
    public static final TextAttributesKey BAD_CHARACTER =
            key("NSOAR_BAD_CHARACTER", HighlighterColors.BAD_CHARACTER);

    private static final Map<IElementType, TextAttributesKey> ATTRIBUTES = new HashMap<>();

    static {
        ATTRIBUTES.put(NsoarTokenTypes.KEYWORD, KEYWORD);
        ATTRIBUTES.put(NsoarTokenTypes.TYPE_KEYWORD, TYPE_KEYWORD);
        ATTRIBUTES.put(NsoarTokenTypes.BOOLEAN_LITERAL, CONSTANT);
        ATTRIBUTES.put(NsoarTokenTypes.NIL_LITERAL, CONSTANT);
        ATTRIBUTES.put(NsoarTokenTypes.INTEGER_LITERAL, NUMBER);
        ATTRIBUTES.put(NsoarTokenTypes.FLOAT_LITERAL, NUMBER);
        ATTRIBUTES.put(NsoarTokenTypes.STRING_LITERAL, STRING);
        ATTRIBUTES.put(NsoarTokenTypes.IDENTIFIER, IDENTIFIER);
        ATTRIBUTES.put(NsoarTokenTypes.CHAR_LITERAL, CHAR_LITERAL);
        // 标识符的语义细分（词法器已按上下文判定）
        ATTRIBUTES.put(NsoarTokenTypes.DECLARATION_NAME, DECLARATION);
        ATTRIBUTES.put(NsoarTokenTypes.TYPE_NAME, TYPE_NAME);
        ATTRIBUTES.put(NsoarTokenTypes.FUNCTION_CALL, FUNCTION_CALL);
        ATTRIBUTES.put(NsoarTokenTypes.METHOD_CALL, METHOD_CALL);
        ATTRIBUTES.put(NsoarTokenTypes.FIELD_ACCESS, FIELD);
        ATTRIBUTES.put(NsoarTokenTypes.PACKAGE_NAME, PACKAGE);
        ATTRIBUTES.put(NsoarTokenTypes.LINE_COMMENT, LINE_COMMENT);
        ATTRIBUTES.put(NsoarTokenTypes.BLOCK_COMMENT, BLOCK_COMMENT);
        ATTRIBUTES.put(NsoarTokenTypes.OPERATOR, OPERATION_SIGN);
        ATTRIBUTES.put(NsoarTokenTypes.ASSIGN, OPERATION_SIGN);
        ATTRIBUTES.put(NsoarTokenTypes.ARROW, OPERATION_SIGN);
        ATTRIBUTES.put(NsoarTokenTypes.BANG_ARROW, BANG_ARROW);
        ATTRIBUTES.put(NsoarTokenTypes.LBRACE, BRACES);
        ATTRIBUTES.put(NsoarTokenTypes.RBRACE, BRACES);
        ATTRIBUTES.put(NsoarTokenTypes.LBRACKET, BRACKETS);
        ATTRIBUTES.put(NsoarTokenTypes.RBRACKET, BRACKETS);
        ATTRIBUTES.put(NsoarTokenTypes.LPAREN, PARENTHESES);
        ATTRIBUTES.put(NsoarTokenTypes.RPAREN, PARENTHESES);
        ATTRIBUTES.put(NsoarTokenTypes.COMMA, COMMA);
        ATTRIBUTES.put(NsoarTokenTypes.DOT, DOT);
        ATTRIBUTES.put(NsoarTokenTypes.COLON, COLON);
        ATTRIBUTES.put(NsoarTokenTypes.SEMICOLON, SEMICOLON);
        ATTRIBUTES.put(NsoarTokenTypes.BAD_CHARACTER, BAD_CHARACTER);
    }

    @NotNull
    @Override
    public Lexer getHighlightingLexer() {
        return new NsoarLexer();
    }

    private static final TextAttributesKey[] NO_KEYS = new TextAttributesKey[0];

    @NotNull
    @Override
    public TextAttributesKey[] getTokenHighlights(IElementType tokenType) {
        TextAttributesKey key = ATTRIBUTES.get(tokenType);
        return key == null ? NO_KEYS : pack(key);
    }

    /**
     * 带上下文的着色：标识符按「声明名 / 类型名 / 函数调用 / 方法调用 / 字段 / 参数」
     * 区分颜色。{@code SyntaxHighlighter} 只拿到单个 token，因此这里用
     * {@link #getHighlightingLexer()} 之外的一条轻量规则：
     * 由 {@link NsoarIdentifierHighlighter} 在注释者层做上下文判定，
     * 本方法仅处理与上下文无关的 token。
     */
    @NotNull
    public static TextAttributesKey[] highlightIdentifier(@NotNull TextAttributesKey semantic) {
        return semantic == null ? NO_KEYS : pack(semantic);
    }
}
