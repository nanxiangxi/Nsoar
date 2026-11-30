package com.nsoar.ide;

import com.intellij.psi.tree.IElementType;
import com.nsoar.ide.lexer.NsoarLexer;
import com.nsoar.ide.lexer.NsoarTokenTypes;
import org.junit.jupiter.api.Test;

import java.util.ArrayList;
import java.util.List;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNull;

/**
 * D358「唯一命名」：每个类型只有一个写法。
 * <p>
 * 编译器 {@code lexer/token.go} 的类型关键字只剩
 * {@code i8…i128} / {@code u8…u128} / {@code f32} / {@code f64} / {@code bool} /
 * {@code string}；旧别名 {@code int} / {@code byte} / {@code char} / {@code float64}
 * 等已全部移除（{@code core.LegacyTypeAlias}）。
 */
class NsoarTypeKeywordTest {

    private static final String[] VALID_TYPES = {
            "i8", "i16", "i32", "i64", "i128",
            "u8", "u16", "u32", "u64", "u128",
            "f32", "f64", "bool", "string"
    };

    private static final String[] REMOVED_TYPES = {
            "int", "int8", "int16", "int32", "int64", "int128",
            "uint", "uint8", "uint16", "uint32", "uint64", "uint128",
            "float", "float32", "float64", "byte", "char"
    };

    @Test
    void validTypesAreTypeKeywords() {
        for (String type : VALID_TYPES) {
            assertEquals(NsoarTokenTypes.TYPE_KEYWORD, first(type).type, type);
        }
    }

    @Test
    void removedTypesAreNoLongerTypeKeywords() {
        for (String type : REMOVED_TYPES) {
            IElementType actual = first(type).type;
            assertEquals(NsoarTokenTypes.IDENTIFIER, actual,
                    type + " 已按 D358 移除，应为普通标识符而不是类型关键字");
        }
    }

    @Test
    void removedTypesGiveSuggestion() {
        // 与编译器 core.LegacyTypeAlias 的映射一致
        assertEquals("i64", NsoarTokenTypes.legacyTypeSuggestion("int"));
        assertEquals("i64", NsoarTokenTypes.legacyTypeSuggestion("int64"));
        assertEquals("i8", NsoarTokenTypes.legacyTypeSuggestion("int8"));
        assertEquals("i128", NsoarTokenTypes.legacyTypeSuggestion("int128"));
        assertEquals("u64", NsoarTokenTypes.legacyTypeSuggestion("uint"));
        assertEquals("u8", NsoarTokenTypes.legacyTypeSuggestion("uint8"));
        assertEquals("u8", NsoarTokenTypes.legacyTypeSuggestion("byte"));
        assertEquals("u8", NsoarTokenTypes.legacyTypeSuggestion("char"));
        assertEquals("u128", NsoarTokenTypes.legacyTypeSuggestion("uint128"));
        assertEquals("f64", NsoarTokenTypes.legacyTypeSuggestion("float"));
        assertEquals("f64", NsoarTokenTypes.legacyTypeSuggestion("float64"));
        assertEquals("f32", NsoarTokenTypes.legacyTypeSuggestion("float32"));
    }

    @Test
    void currentTypesHaveNoSuggestion() {
        for (String type : VALID_TYPES) {
            assertNull(NsoarTokenTypes.legacyTypeSuggestion(type), type);
        }
        assertNull(NsoarTokenTypes.legacyTypeSuggestion("MyStruct"));
    }

    @Test
    void isizeUsizePtrAreTypeNames() {
        // 内置类型名（不在词法关键字表，但仍是类型名）
        assertEquals(NsoarTokenTypes.TYPE_KEYWORD, first("isize").type);
        assertEquals(NsoarTokenTypes.TYPE_KEYWORD, first("usize").type);
        assertEquals(NsoarTokenTypes.TYPE_KEYWORD, first("ptr").type);
        // 但它们不是「已移除别名」
        assertNull(NsoarTokenTypes.legacyTypeSuggestion("isize"));
        assertNull(NsoarTokenTypes.legacyTypeSuggestion("ptr"));
    }

    // ------------------------------------------------------------------ 工具

    private static Token first(String text) {
        NsoarLexer lexer = new NsoarLexer();
        lexer.start(text);
        List<Token> result = new ArrayList<>();
        while (lexer.getTokenType() != null) {
            IElementType type = lexer.getTokenType();
            if (type != NsoarTokenTypes.WHITESPACE && type != NsoarTokenTypes.LINE_COMMENT) {
                result.add(new Token(type, lexer.getTokenText()));
            }
            lexer.advance();
        }
        return result.get(0);
    }

    private static final class Token {
        final IElementType type;
        final String text;

        Token(IElementType type, String text) {
            this.type = type;
            this.text = text;
        }
    }
}
