package com.nsoar.ide.lexer;

import com.intellij.lexer.LexerBase;
import com.intellij.psi.tree.IElementType;
import org.jetbrains.annotations.NotNull;
import org.jetbrains.annotations.Nullable;

/**
 * Nsoar 词法分析器。
 * <p>
 * 与编译器 {@code src/lexer/lexer.go} 保持一致：
 * <ul>
 *   <li>空白：空格、制表符、回车、换行</li>
 *   <li>注释：{@code //} 到行尾；{@code /* ... *\/} 不支持嵌套</li>
 *   <li>标识符：Unicode 字母或下划线开头，后续字母 / 数字</li>
 *   <li>数字：{@code 0x} / {@code 0b} / {@code 0o} 前缀，或十进制整数 / 小数</li>
 *   <li>字符串：仅双引号，支持 {@code \n \t \r \0 \\ \"} 转义</li>
 *   <li>{@code r>} / {@code y>} 在字母紧跟 {@code >} 时作为关键字整体识别</li>
 * </ul>
 * 词法错误（非法字符、未闭合字符串 / 块注释）交给 annotator 报告，
 * 这里尽量产出完整 token 以保证编辑体验。
 */
public final class NsoarLexer extends LexerBase {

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

        if (isWhitespace(c)) {
            pos++;
            while (pos < bufferEnd && isWhitespace(buffer.charAt(pos))) {
                pos++;
            }
            tokenType = NsoarTokenTypes.WHITESPACE;
            tokenEnd = pos;
            return;
        }

        if (c == '/' && pos + 1 < bufferEnd) {
            char next = buffer.charAt(pos + 1);
            if (next == '/') {
                tokenEnd = scanLineComment(pos + 2);
                tokenType = NsoarTokenTypes.LINE_COMMENT;
                return;
            }
            if (next == '*') {
                tokenEnd = scanBlockComment(pos + 2);
                tokenType = NsoarTokenTypes.BLOCK_COMMENT;
                return;
            }
        }

        if (c == '"') {
            tokenEnd = scanString(pos + 1);
            tokenType = NsoarTokenTypes.STRING_LITERAL;
            return;
        }

        // 字符字面量 'a' / '\n' / '\''（类型 char = uint8，0..255）。
        // 与编译器 readCharLit 一致：必须恰好一个码点，转义集同字符串。
        if (c == '\'') {
            tokenEnd = scanCharLiteral(pos + 1);
            tokenType = NsoarTokenTypes.CHAR_LITERAL;
            return;
        }

        // 数字：十进制，或 0x / 0b / 0o 前缀（编译器 readNumber 同款规则）
        if (isDigit(c)) {
            tokenEnd = scanNumber(pos);
            tokenType = isFloatNumber(tokenStart, tokenEnd)
                    ? NsoarTokenTypes.FLOAT_LITERAL
                    : NsoarTokenTypes.INTEGER_LITERAL;
            return;
        }

        // 标识符：Unicode 字母或 '_' 开头（编译器 isLetter 允许 Unicode）
        if (isIdentifierStart(c)) {
            tokenEnd = scanIdentifier(pos);
            String text = buffer.subSequence(tokenStart, tokenEnd).toString();
            // r> / y> 语法糖：字母 r / y 紧跟 '>' 时整体作为关键字
            if (("r>".equals(text) || "y>".equals(text))) {
                tokenType = NsoarTokenTypes.KEYWORD;
                return;
            }
            NsoarTokenType keyword = NsoarTokenTypes.keywordType(text);
            tokenType = keyword != null ? keyword : classifyIdentifier(tokenStart, tokenEnd, text);
            return;
        }

        int opLength = operatorLength(pos);
        if (opLength > 0) {
            tokenEnd = pos + opLength;
            tokenType = classifyOperator(buffer.subSequence(pos, tokenEnd).toString());
            return;
        }

        tokenEnd = pos + 1;
        tokenType = NsoarTokenTypes.BAD_CHARACTER;
    }

    // ------------------------------------------------------------------ 标识符语义判定

    /** 声明位置关键字：其后的标识符是声明名。 */
    private static final java.util.Set<String> DECL_KEYWORDS = new java.util.HashSet<>(java.util.Arrays.asList(
            "fn", "struct", "enum", "interface", "impl", "type", "val", "mut",
            "thread_local", "thread_local_as", "package", "import", "linkname", "intrinsic", "extern"));

    /**
     * 按上下文把标识符细分为声明名 / 类型名 / 函数调用 / 方法调用 / 字段 / 包名。
     * <p>
     * 依据（全部来自语法结构，不做类型推断）：
     * <ul>
     *   <li>前一个有效 token 是 {@code fn} / {@code struct} / {@code val} 等 → 声明名</li>
     *   <li>后一个有效 token 是 {@code (} → 函数调用；若前面是 {@code .} 则为方法调用</li>
     *   <li>前面是 {@code .} 且不接 {@code (} → 字段</li>
     *   <li>PascalCase 且后接左花括号或 {@code <}、或出现在类型位置 → 类型名</li>
     *   <li>其余保持普通标识符</li>
     * </ul>
     */
    private NsoarTokenType classifyIdentifier(int start, int end, String text) {
        String prev = previousSignificantToken(start);
        String next = nextSignificantChar(end);
        boolean afterDot = ".".equals(prev);
        boolean callFollows = "(".equals(next);

        // 1) 点号之后：方法调用 / 字段 / 嵌套类型名
        if (afterDot) {
            if (callFollows) {
                return NsoarTokenTypes.METHOD_CALL;
            }
            // pkg.Node / core.Kind：PascalCase 视为类型名（类型名本身也可当限定前缀）
            if (isPascalCase(text)) {
                return NsoarTokenTypes.TYPE_NAME;
            }
            return NsoarTokenTypes.FIELD_ACCESS;
        }

        // 2) 声明名：fn Foo / struct Point / val count / package main
        //    `fn self` 的 self 是接收者，不按声明名着色。
        if (prev != null && DECL_KEYWORDS.contains(prev) && !"self".equals(text)) {
            return NsoarTokenTypes.DECLARATION_NAME;
        }

        // 3) 后接 '(' ：函数调用
        if (callFollows) {
            return NsoarTokenTypes.FUNCTION_CALL;
        }

        // 4) 类型名：PascalCase，且后接 { 或 < 或处于类型位置
        if (isPascalCase(text) && isTypePosition(next)) {
            return NsoarTokenTypes.TYPE_NAME;
        }

        // 5) pkg.Name 形态：点号之前的小写段视为包名。
        //    `self` 是接收者（编译器里是普通标识符，但语义上是 this），不算包名。
        if (".".equals(next) && isLowerCaseStart(text) && !"self".equals(text)) {
            return NsoarTokenTypes.PACKAGE_NAME;
        }
        return NsoarTokenTypes.IDENTIFIER;
    }

    /** 标识符后接这些字符时，它很可能处于类型位置。 */
    private static boolean isTypePosition(String next) {
        if (next == null) {
            return false;
        }
        switch (next) {
            case "{":
            case "<":
            case "=":
            case ",":
            case ")":
            case "]":
            case ";":
            case "|":
            case "!":
            case ">":
                return true;
            default:
                return false;
        }
    }

    /** 向前找最近的非空白 token 文本（跳过注释）。 */
    private String previousSignificantToken(int from) {
        int p = from - 1;
        while (p >= 0) {
            char c = buffer.charAt(p);
            if (isWhitespace(c)) {
                p--;
                continue;
            }
            if (c == '/' && p + 1 < bufferEnd && buffer.charAt(p + 1) == '/') {
                while (p >= 0 && buffer.charAt(p) != '\n') {
                    p--;
                }
                continue;
            }
            int end = p + 1;
            if (isIdentifierPart(c)) {
                while (p >= 0 && isIdentifierPart(buffer.charAt(p))) {
                    p--;
                }
                return buffer.subSequence(p + 1, end).toString();
            }
            return String.valueOf(c);
        }
        return null;
    }

    /** 向后找最近的非空白字符（跳过注释）。 */
    private String nextSignificantChar(int from) {
        int p = from;
        while (p < bufferEnd) {
            char c = buffer.charAt(p);
            if (isWhitespace(c)) {
                p++;
                continue;
            }
            if (c == '/' && p + 1 < bufferEnd) {
                char n = buffer.charAt(p + 1);
                if (n == '/') {
                    while (p < bufferEnd && buffer.charAt(p) != '\n') {
                        p++;
                    }
                    continue;
                }
                if (n == '*') {
                    int close = -1;
                    for (int i = p + 2; i + 1 < bufferEnd; i++) {
                        if (buffer.charAt(i) == '*' && buffer.charAt(i + 1) == '/') {
                            close = i + 2;
                            break;
                        }
                    }
                    p = close < 0 ? bufferEnd : close;
                    continue;
                }
            }
            return String.valueOf(c);
        }
        return null;
    }


    private static boolean isPascalCase(String text) {
        return !text.isEmpty() && Character.isUpperCase(text.charAt(0));
    }

    private static boolean isLowerCaseStart(String text) {
        return !text.isEmpty() && Character.isLowerCase(text.charAt(0));
    }

    private int scanIdentifier(int pos) {
        while (pos < bufferEnd && isIdentifierPart(buffer.charAt(pos))) {
            pos++;
        }
        // r> / y>：字母后紧跟 '>' 时把 '>' 一并纳入
        if (pos == tokenStart + 1 && pos < bufferEnd && buffer.charAt(pos) == '>') {
            char first = buffer.charAt(tokenStart);
            if (first == 'r' || first == 'y') {
                return pos + 1;
            }
        }
        return pos;
    }

    private int scanLineComment(int pos) {
        while (pos < bufferEnd && buffer.charAt(pos) != '\n') {
            pos++;
        }
        return pos;
    }

    private int scanBlockComment(int pos) {
        while (pos < bufferEnd) {
            if (buffer.charAt(pos) == '*' && pos + 1 < bufferEnd && buffer.charAt(pos + 1) == '/') {
                return pos + 2;
            }
            pos++;
        }
        return bufferEnd;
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

    /**
     * 扫描字符字面量（起始单引号之后）。与编译器 {@code readCharLit} 对齐：
     * <ul>
     *   <li>转义 {@code \n \t \r \0 \\ \' \"}</li>
     *   <li>必须恰好一个码点；{@code 'ab'}、{@code ''} 都非法</li>
     *   <li>遇到行尾或文件尾视为未闭合，停在行尾便于后续继续着色</li>
     * </ul>
     * 非法形态仍然产出 {@link NsoarTokenTypes#CHAR_LITERAL}，由 annotator 报告，
     * 避免在编辑过程中把整行后续代码染红。
     */
    private int scanCharLiteral(int pos) {
        if (pos >= bufferEnd || buffer.charAt(pos) == '\n' || buffer.charAt(pos) == '\r') {
            return pos;
        }
        if (buffer.charAt(pos) == '\\') {
            // 转义：跳过反斜杠与被转义字符
            if (pos + 1 < bufferEnd && buffer.charAt(pos + 1) != '\n') {
                pos += 2;
            } else {
                pos += 1;
            }
        } else {
            pos++; // 单个码点（char 是 Java 的 UTF-16 单元；代理对见下）
            // 代理对（非 BMP 字符）：把低位也纳入，标注时由 annotator 报超范围
            if (pos < bufferEnd && Character.isLowSurrogate(buffer.charAt(pos))
                    && Character.isHighSurrogate(buffer.charAt(pos - 1))) {
                pos++;
            }
        }
        if (pos < bufferEnd && buffer.charAt(pos) == '\'') {
            return pos + 1;
        }
        // 未闭合或多码点：吃到行尾（不跨越换行），保证后续 token 正常
        while (pos < bufferEnd && buffer.charAt(pos) != '\'' && buffer.charAt(pos) != '\n') {
            pos++;
        }
        if (pos < bufferEnd && buffer.charAt(pos) == '\'') {
            return pos + 1;
        }
        return pos;
    }

    private int scanNumber(int pos) {
        char first = buffer.charAt(pos);
        if (first == '0' && pos + 1 < bufferEnd) {
            char prefix = buffer.charAt(pos + 1);
            if (prefix == 'x' || prefix == 'X' || prefix == 'b' || prefix == 'B'
                    || prefix == 'o' || prefix == 'O') {
                pos += 2;
                while (pos < bufferEnd && isHexDigit(buffer.charAt(pos))) {
                    pos++;
                }
                return pos;
            }
        }
        while (pos < bufferEnd && isDigit(buffer.charAt(pos))) {
            pos++;
        }
        if (pos + 1 < bufferEnd && buffer.charAt(pos) == '.' && isDigit(buffer.charAt(pos + 1))) {
            pos++;
            while (pos < bufferEnd && isDigit(buffer.charAt(pos))) {
                pos++;
            }
        }
        return pos;
    }

    /** 判断刚扫描的数字是否带小数部分（用于区分 int / float 字面量）。 */
    private boolean isFloatNumber(int start, int end) {
        for (int i = start; i < end; i++) {
            if (buffer.charAt(i) == '.') {
                return true;
            }
        }
        return false;
    }

    // ------------------------------------------------------------------ 操作符

    private static final String[] TWO_CHAR_OPERATORS = {
            "==", ":=", "::", "->", "!=", "!>", "<=", "<<", ">=", ">>",
            "&&", "&^", "||"
    };

    private static final String SINGLE_CHAR_OPERATORS = "=:+-*/%!<>&|^(){},.[];";

    private int operatorLength(int pos) {
        for (String op : TWO_CHAR_OPERATORS) {
            if (regionMatches(pos, op)) {
                return op.length();
            }
        }
        return SINGLE_CHAR_OPERATORS.indexOf(buffer.charAt(pos)) >= 0 ? 1 : 0;
    }

    private boolean regionMatches(int pos, String text) {
        if (pos + text.length() > bufferEnd) {
            return false;
        }
        for (int i = 0; i < text.length(); i++) {
            if (buffer.charAt(pos + i) != text.charAt(i)) {
                return false;
            }
        }
        return true;
    }

    private static IElementType classifyOperator(String op) {
        switch (op) {
            case "=":
            case ":=":
                return NsoarTokenTypes.ASSIGN;
            case "->":
                return NsoarTokenTypes.ARROW;
            case "!>":
                return NsoarTokenTypes.BANG_ARROW;
            case ":":
            case "::":
                return NsoarTokenTypes.COLON;
            case ",":
                return NsoarTokenTypes.COMMA;
            case ".":
                return NsoarTokenTypes.DOT;
            case ";":
                return NsoarTokenTypes.SEMICOLON;
            case "(":
                return NsoarTokenTypes.LPAREN;
            case ")":
                return NsoarTokenTypes.RPAREN;
            case "{":
                return NsoarTokenTypes.LBRACE;
            case "}":
                return NsoarTokenTypes.RBRACE;
            case "[":
                return NsoarTokenTypes.LBRACKET;
            case "]":
                return NsoarTokenTypes.RBRACKET;
            default:
                return NsoarTokenTypes.OPERATOR;
        }
    }

    // ------------------------------------------------------------------ 字符判定

    private static boolean isWhitespace(char c) {
        return c == ' ' || c == '\t' || c == '\n' || c == '\r';
    }

    private static boolean isDigit(char c) {
        return Character.isDigit(c);
    }

    private static boolean isHexDigit(char c) {
        return isDigit(c) || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F');
    }

    private static boolean isIdentifierStart(char c) {
        return Character.isLetter(c) || c == '_';
    }

    private static boolean isIdentifierPart(char c) {
        return Character.isLetter(c) || Character.isDigit(c) || c == '_';
    }
}
