package com.nsoar.ide;

import com.intellij.psi.tree.IElementType;
import com.nsoar.ide.lexer.NsoarLexer;
import com.nsoar.ide.lexer.NsoarTokenTypes;
import org.junit.jupiter.api.Test;

import java.util.ArrayList;
import java.util.List;

import static org.junit.jupiter.api.Assertions.assertEquals;

/**
 * 标识符语义细分测试。
 * <p>
 * 早期实现把所有名字都映射到 {@code DefaultLanguageHighlighterColors.IDENTIFIER}，
 * 而多数主题里它就是正文色，于是函数调用、方法调用、字段访问看起来「没有高亮」。
 * 现在由词法器按上下文细分为声明名 / 类型名 / 函数调用 / 方法调用 / 字段 / 包名。
 */
class NsoarIdentifierSemanticsTest {

    @Test
    void functionCallIsClassified() {
        assertEquals(NsoarTokenTypes.FUNCTION_CALL, firstOf("inferIdent(name)", 0));
    }

    @Test
    void methodCallAfterDotIsClassified() {
        // self.inferIdent(...) —— 点号之后的调用是方法调用
        List<Token> ts = significant("self.inferIdent(name)");
        assertEquals(NsoarTokenTypes.IDENTIFIER, ts.get(0).type);   // self
        assertEquals(NsoarTokenTypes.METHOD_CALL, ts.get(2).type);  // inferIdent
    }

    @Test
    void fieldAccessAfterDotIsClassified() {
        List<Token> ts = significant("self.x + 1");
        assertEquals(NsoarTokenTypes.FIELD_ACCESS, ts.get(2).type);
    }

    @Test
    void packageQualifierIsClassified() {
        // parser.Node.Ident —— parser 是包名，Node 是类型名，Ident 是方法调用
        List<Token> ts = significant("parser.Node.Ident(name)");
        assertEquals(NsoarTokenTypes.PACKAGE_NAME, ts.get(0).type);
        assertEquals(NsoarTokenTypes.TYPE_NAME, ts.get(2).type);
        assertEquals(NsoarTokenTypes.METHOD_CALL, ts.get(4).type);
    }

    @Test
    void declarationNamesAreClassified() {
        assertEquals(NsoarTokenTypes.DECLARATION_NAME, firstOf("fn New(typ Type)", 1));
        assertEquals(NsoarTokenTypes.DECLARATION_NAME, firstOf("struct Token", 1));
        assertEquals(NsoarTokenTypes.DECLARATION_NAME, firstOf("val count := 1", 1));
        assertEquals(NsoarTokenTypes.DECLARATION_NAME, firstOf("package main", 1));
    }

    @Test
    void receiverSelfIsNotDeclarationName() {
        // fn self inferExpr —— self 是接收者，不应着色成声明名
        List<Token> ts = significant("fn self inferExpr(e parser.Node)");
        assertEquals(NsoarTokenTypes.IDENTIFIER, ts.get(1).type);
        assertEquals(NsoarTokenTypes.FUNCTION_CALL, ts.get(2).type);
    }

    @Test
    void typeNamesInSignatureAreClassified() {
        List<Token> ts = significant("fn f(e parser.Node) : []core.DataType");
        // parser -> 包名, Node -> 类型名, core -> 包名, DataType -> 类型名
        assertEquals(NsoarTokenTypes.PACKAGE_NAME, ts.get(4).type);
        assertEquals(NsoarTokenTypes.TYPE_NAME, ts.get(6).type);
        assertEquals(NsoarTokenTypes.PACKAGE_NAME, ts.get(11).type);
        assertEquals(NsoarTokenTypes.TYPE_NAME, ts.get(13).type);
    }

    @Test
    void everyIdentifierHasAVisibleTokenType() {
        // 不允许任何标识符落回「无颜色」：普通变量名仍是 IDENTIFIER（有兜底色）
        List<Token> ts = significant("val mut out []core.DataType = []");
        for (Token t : ts) {
            if (t.type == NsoarTokenTypes.IDENTIFIER) {
                assertEquals("out", t.text, "只有普通变量名应是 IDENTIFIER");
            }
        }
    }

    // ------------------------------------------------------------------ 工具

    private static IElementType firstOf(String source, int index) {
        return significant(source).get(index).type;
    }

    private static List<Token> significant(String text) {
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
        return result;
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
