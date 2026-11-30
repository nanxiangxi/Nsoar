package com.nsoar.ide.lexer;

import com.intellij.psi.tree.IElementType;
import com.intellij.psi.tree.TokenSet;

import java.util.HashMap;
import java.util.HashSet;
import java.util.Map;
import java.util.Set;

/**
 * Nsoar 全部词法单元。
 */
public final class NsoarTokenTypes {

    private NsoarTokenTypes() {
    }

    private static NsoarTokenType token(String name) {
        return new NsoarTokenType(name);
    }

    // ---------------------------------------------------------------- 基础

    /** 文件根节点（由 parser definition 使用）。 */
    public static final IElementType FILE = token("FILE");

    /** 语法错误 / 非法字符。 */
    public static final NsoarTokenType BAD_CHARACTER = token("BAD_CHARACTER");

    /** 空白（空格、制表符、换行）。 */
    public static final NsoarTokenType WHITESPACE = token("WHITESPACE");

    // ---------------------------------------------------------------- 注释

    public static final NsoarTokenType LINE_COMMENT = token("LINE_COMMENT");
    public static final NsoarTokenType BLOCK_COMMENT = token("BLOCK_COMMENT");

    // ---------------------------------------------------------------- 字面量

    public static final NsoarTokenType IDENTIFIER = token("IDENTIFIER");

    // ------------------------------------------------ 标识符的语义细分（上下文判定）
    // 词法器能看到完整文本，因此在扫描时就能区分下面几类，避免所有名字
    // 都落到默认的正文色（很多主题里 IDENTIFIER 就是普通文本色）。

    /** 声明位置的名字：{@code fn NAME}、{@code struct NAME}、{@code val NAME} 等。 */
    public static final NsoarTokenType DECLARATION_NAME = token("DECLARATION_NAME");

    /** 类型名：PascalCase 且处于类型位置或后接 {@code {} / {@code <}。 */
    public static final NsoarTokenType TYPE_NAME = token("TYPE_NAME");

    /** 函数调用名：后接 {@code (}。 */
    public static final NsoarTokenType FUNCTION_CALL = token("FUNCTION_CALL");

    /** 方法调用名：点号之后且后接 {@code (}。 */
    public static final NsoarTokenType METHOD_CALL = token("METHOD_CALL");

    /** 字段 / 成员名：点号之后且不接 {@code (}。 */
    public static final NsoarTokenType FIELD_ACCESS = token("FIELD_ACCESS");

    /** 包名：{@code pkg.Name} 里点号之前、且不是本地变量的首段。 */
    public static final NsoarTokenType PACKAGE_NAME = token("PACKAGE_NAME");
    public static final NsoarTokenType INTEGER_LITERAL = token("INTEGER_LITERAL");
    public static final NsoarTokenType FLOAT_LITERAL = token("FLOAT_LITERAL");
    public static final NsoarTokenType STRING_LITERAL = token("STRING_LITERAL");

    /**
     * 字符字面量 {@code 'a'}（类型 {@code char}，即 uint8，0..255）。
     * 注意它不是字符串的另一种写法：{@code 'a'} 是数值 97。
     */
    public static final NsoarTokenType CHAR_LITERAL = token("CHAR_LITERAL");

    // ---------------------------------------------------------------- 关键字

    public static final NsoarTokenType KEYWORD = token("KEYWORD");

    // ---------------------------------------------------------------- 类型关键字（与 KEYWORD 区分着色）

    public static final NsoarTokenType TYPE_KEYWORD = token("TYPE_KEYWORD");

    // ---------------------------------------------------------------- 内置常量

    public static final NsoarTokenType BOOLEAN_LITERAL = token("BOOLEAN_LITERAL");
    public static final NsoarTokenType NIL_LITERAL = token("NIL_LITERAL");

    // ---------------------------------------------------------------- 操作符与分隔符

    public static final NsoarTokenType OPERATOR = token("OPERATOR");
    public static final NsoarTokenType ASSIGN = token("ASSIGN");
    public static final NsoarTokenType ARROW = token("ARROW");
    public static final NsoarTokenType BANG_ARROW = token("BANG_ARROW");
    public static final NsoarTokenType COLON = token("COLON");
    public static final NsoarTokenType COMMA = token("COMMA");
    public static final NsoarTokenType DOT = token("DOT");
    public static final NsoarTokenType SEMICOLON = token("SEMICOLON");
    public static final NsoarTokenType LPAREN = token("LPAREN");
    public static final NsoarTokenType RPAREN = token("RPAREN");
    public static final NsoarTokenType LBRACE = token("LBRACE");
    public static final NsoarTokenType RBRACE = token("RBRACE");
    public static final NsoarTokenType LBRACKET = token("LBRACKET");
    public static final NsoarTokenType RBRACKET = token("RBRACKET");

    // ---------------------------------------------------------------- 集合

    public static final TokenSet WHITESPACES = TokenSet.create(WHITESPACE);
    public static final TokenSet COMMENTS = TokenSet.create(LINE_COMMENT, BLOCK_COMMENT);
    public static final TokenSet STRINGS = TokenSet.create(STRING_LITERAL, CHAR_LITERAL);

    /** 所有括号类 token（用于括号匹配与折叠）。 */
    public static final TokenSet BRACES = TokenSet.create(
            LPAREN, RPAREN, LBRACE, RBRACE, LBRACKET, RBRACKET);

    // ---------------------------------------------------------------- 关键字表

    /** 控制流 / 声明类关键字（编译器 {@code lexer.keywords} 中除类型名与字面量以外的部分）。 */
    private static final Set<String> KEYWORDS = new HashSet<>();

    /** 类型关键字与内置类型名。 */
    private static final Set<String> TYPE_KEYWORDS = new HashSet<>();

    /** 布尔字面量。 */
    private static final Set<String> BOOLEAN_LITERALS = new HashSet<>();

    /** 字面量 {@code nil}。 */
    private static final Set<String> NIL_LITERALS = new HashSet<>();

    /** 全部关键字 → token 类型。 */
    private static final Map<String, NsoarTokenType> KEYWORD_TOKENS = new HashMap<>();

    static {
        // 声明与结构
        KEYWORDS.add("package");
        KEYWORDS.add("import");
        KEYWORDS.add("type");
        KEYWORDS.add("struct");
        KEYWORDS.add("enum");
        KEYWORDS.add("interface");
        KEYWORDS.add("impl");
        KEYWORDS.add("fn");
        KEYWORDS.add("intrinsic");
        KEYWORDS.add("extern");
        KEYWORDS.add("linkname");
        KEYWORDS.add("val");
        KEYWORDS.add("mut");
        KEYWORDS.add("thread_local");
        KEYWORDS.add("thread_local_as");

        // 控制流
        KEYWORDS.add("if");
        KEYWORDS.add("else");
        KEYWORDS.add("switch");
        KEYWORDS.add("select");
        KEYWORDS.add("case");
        KEYWORDS.add("default");
        KEYWORDS.add("for");
        KEYWORDS.add("break");
        KEYWORDS.add("continue");
        KEYWORDS.add("in");
        KEYWORDS.add("match");
        KEYWORDS.add("defer");
        KEYWORDS.add("spawn");
        KEYWORDS.add("scope");
        KEYWORDS.add("try_scope");
        KEYWORDS.add("unsafe");
        // 注意：编译器关键字表里没有 self —— 它是普通标识符，只在
        // `fn self name(...)` 的接收者位置有特殊含义（parseFnStmt 按位置识别）。
        // 这里也不把它列为关键字，避免与词法层不一致。

        // 类型关键字（D358「唯一命名」：每个类型只有一个写法）
        // 有符号：i8 / i16 / i32 / i64 / i128
        TYPE_KEYWORDS.add("i8");
        TYPE_KEYWORDS.add("i16");
        TYPE_KEYWORDS.add("i32");
        TYPE_KEYWORDS.add("i64");
        TYPE_KEYWORDS.add("i128");
        // 无符号：u8 / u16 / u32 / u64 / u128
        TYPE_KEYWORDS.add("u8");
        TYPE_KEYWORDS.add("u16");
        TYPE_KEYWORDS.add("u32");
        TYPE_KEYWORDS.add("u64");
        TYPE_KEYWORDS.add("u128");
        // 浮点：f32 / f64
        TYPE_KEYWORDS.add("f32");
        TYPE_KEYWORDS.add("f64");
        // 其他内建类型
        TYPE_KEYWORDS.add("bool");
        TYPE_KEYWORDS.add("string");
        // 平台字长整数（D313）与裸指针：都是内置类型名，但不在词法关键字表里
        // （按标识符解析），这里作为类型名着色。
        TYPE_KEYWORDS.add("isize");
        TYPE_KEYWORDS.add("usize");
        TYPE_KEYWORDS.add("ptr");

        // 字面量
        BOOLEAN_LITERALS.add("true");
        BOOLEAN_LITERALS.add("false");
        NIL_LITERALS.add("nil");

        for (String keyword : KEYWORDS) {
            KEYWORD_TOKENS.put(keyword, KEYWORD);
        }
        for (String keyword : TYPE_KEYWORDS) {
            KEYWORD_TOKENS.put(keyword, TYPE_KEYWORD);
        }
        for (String keyword : BOOLEAN_LITERALS) {
            KEYWORD_TOKENS.put(keyword, BOOLEAN_LITERAL);
        }
        for (String keyword : NIL_LITERALS) {
            KEYWORD_TOKENS.put(keyword, NIL_LITERAL);
        }
    }

    /**
     * 关键字识别。注意 {@code r>} / {@code y>} 由词法器单独处理。
     *
     * @return 对应的 token 类型；普通标识符返回 {@code null}
     */
    public static NsoarTokenType keywordType(String text) {
        return KEYWORD_TOKENS.get(text);
    }

    public static boolean isKeyword(String text) {
        return KEYWORD_TOKENS.containsKey(text);
    }

    /**
     * D358 之前的类型别名 → 新写法。
     * <p>
     * 与编译器 {@code core.LegacyTypeAlias} 逐条对应：这些名字现在只是普通
     * 标识符，语义层会报「类型 'X' 已移除（D358）：请改用 'Y'」。
     * 插件用它在编辑时提前提示。
     */
    private static final Map<String, String> LEGACY_TYPE_ALIASES = new HashMap<>();

    static {
        LEGACY_TYPE_ALIASES.put("int", "i64");
        LEGACY_TYPE_ALIASES.put("int8", "i8");
        LEGACY_TYPE_ALIASES.put("int16", "i16");
        LEGACY_TYPE_ALIASES.put("int32", "i32");
        LEGACY_TYPE_ALIASES.put("int64", "i64");
        LEGACY_TYPE_ALIASES.put("int128", "i128");
        LEGACY_TYPE_ALIASES.put("uint", "u64");
        LEGACY_TYPE_ALIASES.put("uint8", "u8");
        LEGACY_TYPE_ALIASES.put("byte", "u8");
        LEGACY_TYPE_ALIASES.put("char", "u8");
        LEGACY_TYPE_ALIASES.put("uint16", "u16");
        LEGACY_TYPE_ALIASES.put("uint32", "u32");
        LEGACY_TYPE_ALIASES.put("uint64", "u64");
        LEGACY_TYPE_ALIASES.put("uint128", "u128");
        LEGACY_TYPE_ALIASES.put("float", "f64");
        LEGACY_TYPE_ALIASES.put("float32", "f32");
        LEGACY_TYPE_ALIASES.put("float64", "f64");
    }

    /**
     * 若 {@code text} 是 D358 已移除的类型别名，返回建议写法；否则返回 null。
     */
    public static String legacyTypeSuggestion(String text) {
        return LEGACY_TYPE_ALIASES.get(text);
    }
}
