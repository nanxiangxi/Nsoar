package com.nsoar.ide.module;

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
 * {@code nsoar.mod} / {@code nsoar.lock} 语法高亮。
 */
public final class NsoarManifestSyntaxHighlighter extends SyntaxHighlighterBase {

    private static TextAttributesKey key(String name, TextAttributesKey fallback) {
        return TextAttributesKey.createTextAttributesKey(name, fallback);
    }

    public static final TextAttributesKey KEY =
            key("NSOAR_MANIFEST_KEY", DefaultLanguageHighlighterColors.KEYWORD);
    public static final TextAttributesKey SECTION =
            key("NSOAR_MANIFEST_SECTION", DefaultLanguageHighlighterColors.CLASS_NAME);
    public static final TextAttributesKey STRING =
            key("NSOAR_MANIFEST_STRING", DefaultLanguageHighlighterColors.STRING);
    public static final TextAttributesKey VALUE =
            key("NSOAR_MANIFEST_VALUE", DefaultLanguageHighlighterColors.STRING);
    public static final TextAttributesKey COMMENT =
            key("NSOAR_MANIFEST_COMMENT", DefaultLanguageHighlighterColors.LINE_COMMENT);
    public static final TextAttributesKey OPERATOR =
            key("NSOAR_MANIFEST_OPERATOR", DefaultLanguageHighlighterColors.OPERATION_SIGN);
    public static final TextAttributesKey BRACKET =
            key("NSOAR_MANIFEST_BRACKET", DefaultLanguageHighlighterColors.BRACKETS);
    public static final TextAttributesKey BAD =
            key("NSOAR_MANIFEST_BAD", HighlighterColors.BAD_CHARACTER);

    private static final TextAttributesKey[] NO_KEYS = new TextAttributesKey[0];

    private static final Map<IElementType, TextAttributesKey> ATTRIBUTES = new HashMap<>();

    static {
        ATTRIBUTES.put(NsoarManifestTokenTypes.KEY, KEY);
        ATTRIBUTES.put(NsoarManifestTokenTypes.SECTION_NAME, SECTION);
        ATTRIBUTES.put(NsoarManifestTokenTypes.STRING, STRING);
        ATTRIBUTES.put(NsoarManifestTokenTypes.VALUE, VALUE);
        ATTRIBUTES.put(NsoarManifestTokenTypes.COMMENT, COMMENT);
        ATTRIBUTES.put(NsoarManifestTokenTypes.EQUALS, OPERATOR);
        ATTRIBUTES.put(NsoarManifestTokenTypes.BRACKET, BRACKET);
        ATTRIBUTES.put(NsoarManifestTokenTypes.BAD_CHARACTER, BAD);
    }

    @NotNull
    @Override
    public Lexer getHighlightingLexer() {
        return new NsoarManifestLexer();
    }

    @NotNull
    @Override
    public TextAttributesKey[] getTokenHighlights(IElementType tokenType) {
        TextAttributesKey key = ATTRIBUTES.get(tokenType);
        return key == null ? NO_KEYS : pack(key);
    }
}
