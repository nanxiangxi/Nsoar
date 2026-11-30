package com.nsoar.ide.module;

import com.intellij.psi.tree.IElementType;
import com.intellij.psi.tree.TokenSet;

/**
 * {@code nsoar.mod} / {@code nsoar.lock} 的词法单元。
 * <p>
 * 格式规则来自编译器 {@code src/module/modfile.go}：
 * <ul>
 *   <li>注释：{@code #} 或 {@code //}，引号内的不算注释</li>
 *   <li>行结构：{@code key = "value"}（等号在引号外按第一个切分）</li>
 *   <li>段头：{@code [dependencies]} / {@code [replacements]} / {@code [excludes]}</li>
 *   <li>表头：{@code [[packages]]}（仅锁文件）</li>
 *   <li>{@code [excludes]} 段每行一个裸模式，不使用 key = value</li>
 * </ul>
 */
public final class NsoarManifestTokenTypes {

    private NsoarManifestTokenTypes() {
    }

    private static NsoarManifestTokenType token(String name) {
        return new NsoarManifestTokenType(name);
    }

    public static final IElementType FILE = token("FILE");

    public static final NsoarManifestTokenType WHITESPACE = token("WHITESPACE");
    public static final NsoarManifestTokenType NEWLINE = token("NEWLINE");
    public static final NsoarManifestTokenType COMMENT = token("COMMENT");
    public static final NsoarManifestTokenType BAD_CHARACTER = token("BAD_CHARACTER");

    /** 键名（{@code name}、{@code version}、依赖名等）。 */
    public static final NsoarManifestTokenType KEY = token("KEY");

    /** 双引号字符串值（含引号）。 */
    public static final NsoarManifestTokenType STRING = token("STRING");

    /** 未加引号的裸值（{@code [excludes]} 的 glob 模式）。 */
    public static final NsoarManifestTokenType VALUE = token("VALUE");

    public static final NsoarManifestTokenType EQUALS = token("EQUALS");
    public static final NsoarManifestTokenType BRACKET = token("BRACKET");

    /** 已知段名：dependencies / replacements / excludes / packages。 */
    public static final NsoarManifestTokenType SECTION_NAME = token("SECTION_NAME");

    public static final TokenSet WHITESPACES = TokenSet.create(WHITESPACE);
    public static final TokenSet COMMENTS = TokenSet.create(COMMENT);
    public static final TokenSet STRINGS = TokenSet.create(STRING);

    /** 清单中已知的段名。 */
    public static final String[] SECTIONS = {"dependencies", "replacements", "excludes", "packages"};

    /** {@code nsoar.mod} 顶层允许的字段。 */
    public static final String[] MOD_TOP_LEVEL_KEYS = {"name", "version", "nsoar"};

    /** {@code nsoar.lock} 顶层允许的字段。 */
    public static final String[] LOCK_TOP_LEVEL_KEYS = {"lock_version"};

    /** {@code [[packages]]} 中允许的字段。 */
    public static final String[] PACKAGE_KEYS = {"name", "version", "source", "checksum"};

    /** 锁文件 source 允许的取值。 */
    public static final String[] LOCK_SOURCES = {"stdlib", "local", "registry"};

    public static boolean isKnownSection(String name) {
        for (String section : SECTIONS) {
            if (section.equals(name)) {
                return true;
            }
        }
        return false;
    }
}
