package com.nsoar.ide.nir;

import com.intellij.lexer.Lexer;
import com.intellij.openapi.editor.DefaultLanguageHighlighterColors;
import com.intellij.openapi.editor.HighlighterColors;
import com.intellij.openapi.editor.colors.TextAttributesKey;
import com.intellij.openapi.fileTypes.SyntaxHighlighterBase;
import com.intellij.psi.tree.IElementType;
import org.jetbrains.annotations.NotNull;

import java.util.HashMap;
import java.util.Map;

/**
 * NIR 语法高亮。
 */
public final class NsoarNirSyntaxHighlighter extends SyntaxHighlighterBase {

    private static TextAttributesKey key(String name, TextAttributesKey fallback) {
        return TextAttributesKey.createTextAttributesKey(name, fallback);
    }

    public static final TextAttributesKey OPCODE =
            key("NSOAR_NIR_OPCODE", DefaultLanguageHighlighterColors.KEYWORD);
    public static final TextAttributesKey TYPE =
            key("NSOAR_NIR_TYPE", DefaultLanguageHighlighterColors.PREDEFINED_SYMBOL);
    public static final TextAttributesKey REGISTER =
            key("NSOAR_NIR_REGISTER", DefaultLanguageHighlighterColors.LOCAL_VARIABLE);
    public static final TextAttributesKey GLOBAL =
            key("NSOAR_NIR_GLOBAL", DefaultLanguageHighlighterColors.GLOBAL_VARIABLE);
    public static final TextAttributesKey LABEL =
            key("NSOAR_NIR_LABEL", DefaultLanguageHighlighterColors.LABEL);
    public static final TextAttributesKey NUMBER =
            key("NSOAR_NIR_NUMBER", DefaultLanguageHighlighterColors.NUMBER);
    public static final TextAttributesKey CONSTANT =
            key("NSOAR_NIR_CONSTANT", DefaultLanguageHighlighterColors.CONSTANT);
    public static final TextAttributesKey STRING =
            key("NSOAR_NIR_STRING", DefaultLanguageHighlighterColors.STRING);
    public static final TextAttributesKey COMMENT =
            key("NSOAR_NIR_COMMENT", DefaultLanguageHighlighterColors.LINE_COMMENT);
    public static final TextAttributesKey PUNCTUATION =
            key("NSOAR_NIR_PUNCTUATION", DefaultLanguageHighlighterColors.OPERATION_SIGN);
    public static final TextAttributesKey IDENTIFIER =
            key("NSOAR_NIR_IDENTIFIER", DefaultLanguageHighlighterColors.IDENTIFIER);
    public static final TextAttributesKey BAD =
            key("NSOAR_NIR_BAD", HighlighterColors.BAD_CHARACTER);

    private static final TextAttributesKey[] NO_KEYS = new TextAttributesKey[0];
    private static final Map<IElementType, TextAttributesKey> ATTRIBUTES = new HashMap<>();

    static {
        ATTRIBUTES.put(NsoarNirTokenTypes.OPCODE, OPCODE);
        ATTRIBUTES.put(NsoarNirTokenTypes.TYPE, TYPE);
        ATTRIBUTES.put(NsoarNirTokenTypes.REGISTER, REGISTER);
        ATTRIBUTES.put(NsoarNirTokenTypes.GLOBAL, GLOBAL);
        ATTRIBUTES.put(NsoarNirTokenTypes.LABEL, LABEL);
        ATTRIBUTES.put(NsoarNirTokenTypes.NUMBER, NUMBER);
        ATTRIBUTES.put(NsoarNirTokenTypes.CONSTANT, CONSTANT);
        ATTRIBUTES.put(NsoarNirTokenTypes.STRING, STRING);
        ATTRIBUTES.put(NsoarNirTokenTypes.COMMENT, COMMENT);
        ATTRIBUTES.put(NsoarNirTokenTypes.PUNCTUATION, PUNCTUATION);
        ATTRIBUTES.put(NsoarNirTokenTypes.IDENTIFIER, IDENTIFIER);
        ATTRIBUTES.put(NsoarNirTokenTypes.BAD_CHARACTER, BAD);
    }

    @NotNull
    @Override
    public Lexer getHighlightingLexer() {
        return new NsoarNirLexer();
    }

    @NotNull
    @Override
    public TextAttributesKey[] getTokenHighlights(IElementType tokenType) {
        TextAttributesKey key = ATTRIBUTES.get(tokenType);
        return key == null ? NO_KEYS : pack(key);
    }
}
