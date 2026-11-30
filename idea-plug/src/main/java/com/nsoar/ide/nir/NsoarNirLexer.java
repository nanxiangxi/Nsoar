package com.nsoar.ide.nir;

import com.intellij.lexer.LexerBase;
import com.intellij.psi.tree.IElementType;
import org.jetbrains.annotations.NotNull;
import org.jetbrains.annotations.Nullable;

/**
 * NIR 文本词法器。
 * <p>
 * 与 {@code src/nir/printer.go} 的输出格式对齐：
 * <ul>
 *   <li>{@code ;} 行注释</li>
 *   <li>{@code @name} / {@code @.str.0} 全局符号</li>
 *   <li>{@code %v0} / {@code %name} 虚拟寄存器与命名值</li>
 *   <li>{@code bb0:} 基本块标签（行首标识符紧跟冒号）</li>
 *   <li>指令助记符、类型、数字、字符串、标点</li>
 * </ul>
 */
public final class NsoarNirLexer extends LexerBase {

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
            tokenType = NsoarNirTokenTypes.NEWLINE;
            return;
        }

        if (c == ' ' || c == '\t') {
            pos++;
            while (pos < bufferEnd && (buffer.charAt(pos) == ' ' || buffer.charAt(pos) == '\t')) {
                pos++;
            }
            tokenEnd = pos;
            tokenType = NsoarNirTokenTypes.WHITESPACE;
            return;
        }

        if (c == ';') {
            while (pos < bufferEnd && buffer.charAt(pos) != '\n') {
                pos++;
            }
            tokenEnd = pos;
            tokenType = NsoarNirTokenTypes.COMMENT;
            return;
        }

        if (c == '"') {
            tokenEnd = scanString(pos + 1);
            tokenType = NsoarNirTokenTypes.STRING;
            return;
        }

        if (c == '@') {
            pos++;
            while (pos < bufferEnd && isSymbolPart(buffer.charAt(pos))) {
                pos++;
            }
            tokenEnd = pos;
            tokenType = NsoarNirTokenTypes.GLOBAL;
            return;
        }

        if (c == '%') {
            pos++;
            while (pos < bufferEnd && isSymbolPart(buffer.charAt(pos))) {
                pos++;
            }
            tokenEnd = pos;
            tokenType = NsoarNirTokenTypes.REGISTER;
            return;
        }

        if (c == '-' && pos + 1 < bufferEnd && isDigit(buffer.charAt(pos + 1))) {
            tokenEnd = scanNumber(pos);
            tokenType = NsoarNirTokenTypes.NUMBER;
            return;
        }

        if (isDigit(c)) {
            tokenEnd = scanNumber(pos);
            tokenType = NsoarNirTokenTypes.NUMBER;
            return;
        }

        if (isWordStart(c)) {
            tokenEnd = scanWord(pos);
            String word = buffer.subSequence(tokenStart, tokenEnd).toString();
            if (isLabelAtLineStart(word, tokenEnd)) {
                tokenType = NsoarNirTokenTypes.LABEL;
            } else if ("true".equals(word) || "false".equals(word) || "nil".equals(word)
                    || "null".equals(word)) {
                tokenType = NsoarNirTokenTypes.CONSTANT;
            } else if (NsoarNirTokenTypes.isType(word)) {
                tokenType = NsoarNirTokenTypes.TYPE;
            } else if (NsoarNirTokenTypes.isOpcode(word)
                    || NsoarNirTokenTypes.isStructureKeyword(word)) {
                tokenType = NsoarNirTokenTypes.OPCODE;
            } else {
                tokenType = NsoarNirTokenTypes.IDENTIFIER;
            }
            return;
        }

        if (isPunctuation(c)) {
            tokenEnd = pos + 1;
            tokenType = NsoarNirTokenTypes.PUNCTUATION;
            return;
        }

        // `<nil>`：PrintValue 对空值输出的占位符（真实 nir1.nir 里会出现）
        if (c == '<' && pos + 4 < bufferEnd
                && buffer.subSequence(pos, pos + 5).toString().equals("<nil>")) {
            tokenEnd = pos + 5;
            tokenType = NsoarNirTokenTypes.CONSTANT;
            return;
        }

        tokenEnd = pos + 1;
        tokenType = NsoarNirTokenTypes.BAD_CHARACTER;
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
            pos++;
        }
        return bufferEnd;
    }

    private int scanNumber(int pos) {
        if (pos < bufferEnd && buffer.charAt(pos) == '-') {
            pos++;
        }
        while (pos < bufferEnd && isDigit(buffer.charAt(pos))) {
            pos++;
        }
        if (pos < bufferEnd && buffer.charAt(pos) == '.'
                && pos + 1 < bufferEnd && isDigit(buffer.charAt(pos + 1))) {
            pos++;
            while (pos < bufferEnd && isDigit(buffer.charAt(pos))) {
                pos++;
            }
        }
        return pos;
    }

    private int scanWord(int pos) {
        while (pos < bufferEnd && isWordPart(buffer.charAt(pos))) {
            pos++;
        }
        return pos;
    }

    /** 行首的标识符若紧跟冒号，则是基本块标签（{@code bb0:}）。 */
    private boolean isLabelAtLineStart(String word, int end) {
        if (!word.startsWith("bb")) {
            return false;
        }
        int p = end;
        while (p < bufferEnd && (buffer.charAt(p) == ' ' || buffer.charAt(p) == '\t')) {
            p++;
        }
        if (p >= bufferEnd || buffer.charAt(p) != ':') {
            return false;
        }
        int before = tokenStart - 1;
        while (before >= 0 && (buffer.charAt(before) == ' ' || buffer.charAt(before) == '\t')) {
            before--;
        }
        return before < 0 || buffer.charAt(before) == '\n';
    }

    private static boolean isPunctuation(char c) {
        // 方括号用于 `bb0: [entry]` 的块标签注释（printer.go 的 block.Label）
        return "=,:(){}[]".indexOf(c) >= 0;
    }

    private static boolean isSymbolPart(char c) {
        return Character.isLetterOrDigit(c) || c == '_' || c == '.' || c == '$' || c == '-';
    }

    private static boolean isWordStart(char c) {
        return Character.isLetter(c) || c == '_';
    }

    private static boolean isWordPart(char c) {
        // `no-arena` 这类带连字符的注解词也按标识符整体识别
        return Character.isLetterOrDigit(c) || c == '_' || c == '.' || c == '-';
    }

    private static boolean isDigit(char c) {
        return Character.isDigit(c);
    }
}
