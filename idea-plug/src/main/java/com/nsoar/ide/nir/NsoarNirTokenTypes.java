package com.nsoar.ide.nir;

import com.intellij.psi.tree.IElementType;
import com.intellij.psi.tree.TokenSet;

import java.util.Arrays;
import java.util.HashSet;
import java.util.Set;

/**
 * NIR 文本词法单元。
 * <p>
 * 格式来自编译器 {@code src/nir/printer.go} 与 {@code instructions.go}：
 * <pre>
 * ; NIR 模块: name
 * ; === String Constants ===
 * ; @.str.0 = "..."
 * @g = global i64
 * export define i64 @f(%a: i64) {
 *   bb0: ; label
 *     %v1 = add %v0, 1
 *     br label %bb1
 * }
 * </pre>
 */
public final class NsoarNirTokenTypes {

    private NsoarNirTokenTypes() {
    }

    private static NsoarNirTokenType token(String name) {
        return new NsoarNirTokenType(name);
    }

    public static final IElementType FILE = token("FILE");

    public static final NsoarNirTokenType WHITESPACE = token("WHITESPACE");
    public static final NsoarNirTokenType NEWLINE = token("NEWLINE");
    public static final NsoarNirTokenType COMMENT = token("COMMENT");
    public static final NsoarNirTokenType BAD_CHARACTER = token("BAD_CHARACTER");

    /** 指令助记符：add / call / br / ret … */
    public static final NsoarNirTokenType OPCODE = token("OPCODE");

    /** 类型：i1 / i8 / i64 / f64 / ptr … */
    public static final NsoarNirTokenType TYPE = token("TYPE");

    /** 虚拟寄存器 {@code %v0} 或命名值 {@code %name}。 */
    public static final NsoarNirTokenType REGISTER = token("REGISTER");

    /** 全局符号 {@code @name} 与字符串常量 {@code @.str.0}。 */
    public static final NsoarNirTokenType GLOBAL = token("GLOBAL");

    /** 基本块标签 {@code bb0}（出现在标签位置）。 */
    public static final NsoarNirTokenType LABEL = token("LABEL");

    /** 数字常量（含负数与浮点）。 */
    public static final NsoarNirTokenType NUMBER = token("NUMBER");

    /** 布尔 / nil 常量。 */
    public static final NsoarNirTokenType CONSTANT = token("CONSTANT");

    /** 字符串字面量。 */
    public static final NsoarNirTokenType STRING = token("STRING");

    /** 标点：{@code = , : ( ) { } [ ]}。 */
    public static final NsoarNirTokenType PUNCTUATION = token("PUNCTUATION");

    /** 普通标识符。 */
    public static final NsoarNirTokenType IDENTIFIER = token("IDENTIFIER");

    public static final TokenSet WHITESPACES = TokenSet.create(WHITESPACE);
    public static final TokenSet COMMENTS = TokenSet.create(COMMENT);
    public static final TokenSet STRINGS = TokenSet.create(STRING);

    /** 定义/声明的结构关键字。 */
    private static final Set<String> STRUCTURE_KEYWORDS = new HashSet<>(Arrays.asList(
            "define", "declare", "global", "constant", "export", "private", "internal",
            "linkonce_odr", "extern", "module"));

    /**
     * 全部指令助记符（取自 {@code instructions.go} 的 String() 实现）。
     */
    private static final Set<String> OPCODES = new HashSet<>(Arrays.asList(
            // 算术
            "add", "sub", "mul", "div", "mod",
            // 比较
            "icmp", "fcmp",
            // 逻辑 / 位运算
            "and", "or", "not", "bitand", "bitor", "bitxor", "bitnot", "shl", "shr",
            // 内存
            "alloca", "load", "store", "frame_alloc", "frame_free", "stackalloc",
            "global_addr", "global_load", "global_store", "val_addr", "val_ref",
            // 控制流
            "br", "ret", "state_ret", "cancel_ret", "state_dispatch", "suspend",
            "state_call", "cancel_state_call", "cancel_drop", "cancel_defer", "cancel_drops",
            // 调用
            "call",
            // 类型转换
            "bitcast", "trunc", "sext", "zext", "sitofp", "fptosi", "fpext", "fptrunc",
            "ptrtoint", "inttoptr",
            // 数组
            "arr.new", "arr.get", "arr.set", "arr.len", "arr.push", "arr.pop", "arr.remove",
            // Map
            "map.new", "map.get", "map.set", "map.del", "map.has", "map.len",
            "map.keys", "map.values",
            // 结构体 / 元组
            "struct.new", "struct.get", "struct.set", "tuple.set", "tuple.get",
            // 字符串
            "str.new", "str.concat", "str.len",
            // 所有权
            "drop", "move", "clone", "borrow",
            // 作用域
            "scope_begin", "scope_end",
            // 变量
            "val_decl",
            // 错误处理
            "error_raise", "error_handler",
            // 写入
            "write", "atomic"));

    /** 类型关键字。 */
    private static final Set<String> TYPES = new HashSet<>(Arrays.asList(
            "i1", "i8", "i16", "i32", "i64", "i128",
            "u8", "u16", "u32", "u64",
            "f32", "f64", "ptr", "void"));

    public static boolean isStructureKeyword(String word) {
        return STRUCTURE_KEYWORDS.contains(word);
    }

    public static boolean isOpcode(String word) {
        return OPCODES.contains(word);
    }

    public static boolean isType(String word) {
        return TYPES.contains(word);
    }
}
