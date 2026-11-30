package com.nsoar.ide.annotator;

import com.intellij.psi.tree.IElementType;
import com.nsoar.ide.lexer.NsoarLexer;
import com.nsoar.ide.lexer.NsoarTokenTypes;
import org.junit.jupiter.api.Test;

import java.util.ArrayList;
import java.util.List;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertTrue;

/**
 * 语法检查规则的纯逻辑测试：在词法 token 流上复现 annotator 的判定条件，
 * 不依赖 IDE 运行时。
 */
class NsoarAnnotatorRulesTest {

    @Test
    void detectsValColonAnnotation() {
        assertTrue(hasColonProblem("val x: int = 1"));
        assertTrue(hasColonProblem("val mut x: int = 1"));
    }

    @Test
    void structLiteralColonIsNotFlagged() {
        // Point { x: 1 } 是结构体字面量，不是类型标注
        assertTrue(!hasColonProblem("val p := Point { x: 1 }"));
    }

    @Test
    void detectsSemicolon() {
        assertTrue(significant("val x := 1;").stream()
                .anyMatch(t -> t.type == NsoarTokenTypes.SEMICOLON));
    }

    @Test
    void returnVarLetAreIdentifiersNotKeywords() {
        for (String word : List.of("return", "var", "let", "self", "Chan", "Task", "Option")) {
            List<Token> ts = significant(word);
            assertEquals(NsoarTokenTypes.IDENTIFIER, ts.get(0).type, word + " 应为标识符");
        }
    }

    @Test
    void isizeUsizeAreTypeKeywords() {
        assertEquals(NsoarTokenTypes.TYPE_KEYWORD, significant("isize").get(0).type);
        assertEquals(NsoarTokenTypes.TYPE_KEYWORD, significant("usize").get(0).type);
    }

    @Test
    void buildTagExpressionValidation() {
        assertTrue(com.nsoar.ide.module.NsoarManifestRules.validateBuildExpr("linux && amd64") == null);
        assertTrue(com.nsoar.ide.module.NsoarManifestRules.validateBuildExpr("Linux") != null);
    }

    // ------------------------------------------------------------------ 复现 annotator 判定

    private static boolean isNameToken(IElementType type) {
        return type == NsoarTokenTypes.IDENTIFIER
                || type == NsoarTokenTypes.DECLARATION_NAME
                || type == NsoarTokenTypes.TYPE_NAME
                || type == NsoarTokenTypes.FUNCTION_CALL
                || type == NsoarTokenTypes.METHOD_CALL
                || type == NsoarTokenTypes.FIELD_ACCESS
                || type == NsoarTokenTypes.PACKAGE_NAME;
    }

    private static boolean hasColonProblem(String source) {
        List<Token> ts = significant(source);
        for (int i = 1; i < ts.size(); i++) {
            Token t = ts.get(i);
            if (t.type != NsoarTokenTypes.COLON) {
                continue;
            }
            Token prev = ts.get(i - 1);
            Token prevPrev = i >= 2 ? ts.get(i - 2) : null;
            if (!isNameToken(prev.type)) {
                continue;
            }
            boolean afterValName = prevPrev != null
                    && prevPrev.type == NsoarTokenTypes.KEYWORD
                    && ("val".equals(prevPrev.text) || "mut".equals(prevPrev.text));
            boolean afterComma = prevPrev != null && prevPrev.type == NsoarTokenTypes.COMMA;
            if (afterValName || afterComma) {
                return true;
            }
        }
        return false;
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
