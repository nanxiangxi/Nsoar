package com.nsoar.ide.module;

import com.intellij.lexer.LexerBase;
import com.intellij.psi.tree.IElementType;
import org.jetbrains.annotations.NotNull;
import org.jetbrains.annotations.Nullable;

/**
 * {@code nsoar.mod} / {@code nsoar.lock} 词法器。
 * <p>
 * 逐行扫描，引号感知：
 * <ul>
 *   <li>{@code #} 或 {@code //} 开启注释，直到行尾；引号内不生效</li>
 *   <li>{@code [name]} / {@code [[name]]} 是段头，已知段名单独着色</li>
 *   <li>段头之前的 {@code key}、{@code =}、{@code "value"} 分别成 token</li>
 *   <li>{@code [excludes]} 段中的裸文本是 {@link NsoarManifestTokenTypes#VALUE}</li>
 * </ul>
 * 与编译器一致：值去掉包裹引号后使用，转义仅支持
 * {@code \n \t \\ \"}（其余保留反斜杠后的字符）。
 */
public final class NsoarManifestLexer extends LexerBase {

    private CharSequence buffer = "";
    private int bufferEnd;
    private int tokenStart;
    private int tokenEnd;
    private IElementType tokenType;

    @Override
    public void start(@NotNull CharSequence buffer, int startOffset, int endOffset, int initialState) {
        this.buffer = buffer;
        this.bufferEnd = endOffset;
        this.tokenStart = startOffset;
        this.tokenEnd = startOffset;
        this.tokenType = null;
        if (startOffset < endOffset) {
            locateToken();
        }
    }

    @Override
    public int getState() {
        return 0;
    }

    @Nullable
    @Override
    public IElementType getTokenType() {
        return tokenType;
    }

    @Override
    public int getTokenStart() {
        return tokenStart;
    }

    @Override
    public int getTokenEnd() {
        return tokenEnd;
    }

    @Override
    public void advance() {
        if (tokenEnd >= bufferEnd) {
            tokenStart = tokenEnd;
            tokenType = null;
            return;
        }
        tokenStart = tokenEnd;
        locateToken();
    }

    @NotNull
    @Override
    public CharSequence getBufferSequence() {
        return buffer;
    }

    @Override
    public int getBufferEnd() {
        return bufferEnd;
    }

    // ------------------------------------------------------------------ 扫描

    private void locateToken() {
        int pos = tokenStart;
        char c = buffer.charAt(pos);

        if (c == '\n' || c == '\r') {
            tokenEnd = pos + 1;
            tokenType = NsoarManifestTokenTypes.NEWLINE;
            return;
        }

        if (c == ' ' || c == '\t') {
            pos++;
            while (pos < bufferEnd && (buffer.charAt(pos) == ' ' || buffer.charAt(pos) == '\t')) {
                pos++;
            }
            tokenEnd = pos;
            tokenType = NsoarManifestTokenTypes.WHITESPACE;
            return;
        }

        if (c == '#' || (c == '/' && pos + 1 < bufferEnd && buffer.charAt(pos + 1) == '/')) {
            tokenEnd = scanToEndOfLine(pos);
            tokenType = NsoarManifestTokenTypes.COMMENT;
            return;
        }

        if (c == '"') {
            tokenEnd = scanString(pos + 1);
            // 行首的引号串是键名（依赖名、[excludes] 模式），其余才是字符串值。
            if (isAtLineStart(pos)) {
                tokenType = isExcludesSection(pos)
                        ? NsoarManifestTokenTypes.VALUE
                        : NsoarManifestTokenTypes.KEY;
            } else {
                tokenType = NsoarManifestTokenTypes.STRING;
            }
            return;
        }

        if (c == '=') {
            tokenEnd = pos + 1;
            tokenType = NsoarManifestTokenTypes.EQUALS;
            return;
        }

        if (c == '[') {
            int close = scanBracketHeader(pos);
            if (close > pos) {
                String inner = buffer.subSequence(pos, close).toString()
                        .replace("[", "").replace("]", "").trim();
                tokenEnd = close;
                tokenType = NsoarManifestTokenTypes.isKnownSection(inner)
                        ? NsoarManifestTokenTypes.SECTION_NAME
                        : NsoarManifestTokenTypes.BRACKET;
                return;
            }
            tokenEnd = pos + 1;
            tokenType = NsoarManifestTokenTypes.BRACKET;
            return;
        }

        // 普通词：到空白、行尾、注释或等号为止
        int end = pos;
        while (end < bufferEnd) {
            char ch = buffer.charAt(end);
            if (ch == '\n' || ch == '\r' || ch == ' ' || ch == '\t' || ch == '=' || ch == '"') {
                break;
            }
            if (ch == '#' || (ch == '/' && end + 1 < bufferEnd && buffer.charAt(end + 1) == '/')) {
                break;
            }
            end++;
        }
        if (end == pos) {
            tokenEnd = pos + 1;
            tokenType = NsoarManifestTokenTypes.BAD_CHARACTER;
            return;
        }
        tokenEnd = end;

        // 行的第一个词是键；[excludes] 段中的裸模式是值。
        boolean lineStart = isAtLineStart(pos);
        if (lineStart && isExcludesSection(pos)) {
            tokenType = NsoarManifestTokenTypes.VALUE;
        } else if (lineStart) {
            tokenType = NsoarManifestTokenTypes.KEY;
        } else {
            tokenType = NsoarManifestTokenTypes.VALUE;
        }
    }

    private int scanToEndOfLine(int pos) {
        while (pos < bufferEnd && buffer.charAt(pos) != '\n') {
            pos++;
        }
        return pos;
    }

    private int scanString(int pos) {
        while (pos < bufferEnd) {
            char c = buffer.charAt(pos);
            if (c == '\\') {
                pos += 2;
                continue;
            }
            if (c == '"') {
                return pos + 1;
            }
            if (c == '\n') {
                return pos; // 未闭合字符串停在行尾
            }
            pos++;
        }
        return bufferEnd;
    }

    /** 扫描 {@code [x]} 或 {@code [[x]]}，返回结束位置；不是段头返回 -1。 */
    private int scanBracketHeader(int pos) {
        int p = pos;
        boolean doubleBracket = p + 1 < bufferEnd && buffer.charAt(p + 1) == '[';
        int depth = doubleBracket ? 2 : 1;
        p += depth;
        int start = p;
        while (p < bufferEnd) {
            char c = buffer.charAt(p);
            if (c == ']') {
                int closing = p;
                int need = depth;
                while (need > 0 && closing < bufferEnd && buffer.charAt(closing) == ']') {
                    closing++;
                    need--;
                }
                if (need == 0) {
                    // 段名内不能有空白以外的奇怪字符
                    String name = buffer.subSequence(start, p).toString();
                    if (name.isEmpty() || name.contains("[") || name.contains("]")) {
                        return -1;
                    }
                    return closing;
                }
                return -1;
            }
            if (c == '\n' || c == '\r' || c == '[') {
                return -1;
            }
            p++;
        }
        return -1;
    }

    private boolean isAtLineStart(int pos) {
        int p = pos - 1;
        while (p >= 0) {
            char c = buffer.charAt(p);
            if (c == '\n') {
                return true;
            }
            if (c != ' ' && c != '\t' && c != '\r') {
                return false;
            }
            p--;
        }
        return true;
    }

    /** 当前位置是否处于 {@code [excludes]} 段内（向前找最近的段头）。 */
    private boolean isExcludesSection(int pos) {
        int lineStart = pos;
        while (lineStart > 0 && buffer.charAt(lineStart - 1) != '\n') {
            lineStart--;
        }
        int p = lineStart;
        while (p > 0) {
            int prevLineStart = p - 1;
            while (prevLineStart > 0 && buffer.charAt(prevLineStart - 1) != '\n') {
                prevLineStart--;
            }
            String line = buffer.subSequence(prevLineStart, p - 1).toString().trim();
            if (line.startsWith("[") && line.endsWith("]")) {
                return line.replace("[", "").replace("]", "").trim().equals("excludes");
            }
            if (line.isEmpty() || line.startsWith("#") || line.startsWith("//")) {
                p = prevLineStart;
                continue;
            }
            p = prevLineStart;
        }
        return false;
    }
}
