package com.nsoar.ide.annotator;

import com.intellij.psi.tree.IElementType;
import com.nsoar.ide.lexer.NsoarLexer;
import com.nsoar.ide.lexer.NsoarTokenTypes;
import org.junit.jupiter.api.Test;

import java.util.ArrayList;
import java.util.List;

import static org.junit.jupiter.api.Assertions.assertEquals;

/**
 * {@code val x: T} 冒号标注判定的回归测试。
 * <p>
 * 核心用例来自真实源码 {@code src-nsoar/token/token.nsr}：结构体字面量
 * {@code Token { typ: typ, literal: literal, ... }} 里第二个字段前是逗号，
 * 早期实现按「标识符 , 标识符 :」误判成 {@code val a, b: T} 而误报。
 */
class NsoarValColonRulesTest {

    @Test
    void structLiteralFieldColonIsNotFlagged() {
        String source = "fn New(typ Type, literal string, pos Pos, newlineAfter bool) : Token {\n"
                + "    r> Token { typ: typ, literal: literal, pos: pos, newlineAfter: newlineAfter }\n"
                + "}\n";
        assertEquals(List.of(), colonHits(source));
    }

    @Test
    void realTokenSourceHasNoFalsePositive() {
        String source = "package token\n"
                + "\n"
                + "struct Token {\n"
                + "    typ Type\n"
                + "    literal string\n"
                + "    pos Pos\n"
                + "    newlineAfter bool   // 该 token 之后是否有换行\n"
                + "}\n"
                + "\n"
                + "fn New(typ Type, literal string, pos Pos, newlineAfter bool) : Token {\n"
                + "    r> Token { typ: typ, literal: literal, pos: pos, newlineAfter: newlineAfter }\n"
                + "}\n";
        assertEquals(List.of(), colonHits(source));
    }

    @Test
    void singleValColonIsFlagged() {
        // 行号：1 fn main() / 2 { / 3 val x int = 1 / 4 val y: int = 2
        assertEquals(List.of(4), colonHits("fn main()\n{\n    val x int = 1\n    val y: int = 2\n}\n"));
    }

    @Test
    void valMutColonIsFlagged() {
        // 行号：1 fn f() / 2 { / 3 val mut y: string = "a"
        assertEquals(List.of(3), colonHits("fn f()\n{\n    val mut y: string = \"a\"\n}\n"));
    }

    @Test
    void multiNameValColonIsFlagged() {
        // 行号：1 fn f() / 2 { / 3 val a, b: int = pair()
        assertEquals(List.of(3), colonHits("fn f()\n{\n    val a, b: int = pair()\n}\n"));
    }

    @Test
    void mapLiteralColonIsNotFlagged() {
        assertEquals(List.of(), colonHits("val m := {\"a\": 1, \"b\": 2}\n"));
    }

    @Test
    void matchArmColonInSwitchCaseIsNotFlagged() {
        String source = "switch code\n"
                + "{\n"
                + "    case 200:\n"
                + "    {\n"
                + "        fmt.Println(\"ok\")\n"
                + "    }\n"
                + "}\n";
        assertEquals(List.of(), colonHits(source));
    }

    @Test
    void nestedStructLiteralIsNotFlagged() {
        String source = "val h Holder = Holder{ ch: chan.new(2) }\n";
        assertEquals(List.of(), colonHits(source));
    }

    // ------------------------------------------------------------------ 复刻判定逻辑

    /** 返回被判为「val 冒号类型标注」的冒号所在行号。 */
    private static List<Integer> colonHits(String source) {
        NsoarLexer lexer = new NsoarLexer();
        lexer.start(source);
        State state = new State();
        List<Integer> hits = new ArrayList<>();
        int line = 1;
        while (lexer.getTokenType() != null) {
            IElementType type = lexer.getTokenType();
            String text = lexer.getTokenText();
            if (type == NsoarTokenTypes.COLON && state.isTypeAnnotationColon()) {
                hits.add(line);
            }
            state.accept(type, text);
            for (int i = 0; i < text.length(); i++) {
                if (text.charAt(i) == '\n') {
                    line++;
                }
            }
            lexer.advance();
        }
        return hits;
    }

    private static final class State {
        boolean statementStart = true;
        boolean valStatement;
        boolean expectName;
        boolean nameParsed;
        boolean nameListOpen;
        int bracketDepth;

        void accept(IElementType type, String text) {
            if (type == NsoarTokenTypes.WHITESPACE) {
                if (text.indexOf('\n') >= 0 || text.indexOf('\r') >= 0) {
                    reset();
                }
                return;
            }
            if (type == NsoarTokenTypes.LINE_COMMENT) {
                return;
            }
            if (type == NsoarTokenTypes.SEMICOLON) {
                reset();
                return;
            }
            if (statementStart) {
                statementStart = false;
                valStatement = type == NsoarTokenTypes.KEYWORD && "val".equals(text);
                expectName = valStatement;
                nameParsed = false;
                nameListOpen = valStatement;
                bracketDepth = 0;
                if (type == NsoarTokenTypes.LBRACE) {
                    bracketDepth++;
                }
                return;
            }
            if (type == NsoarTokenTypes.LBRACE || type == NsoarTokenTypes.LPAREN
                    || type == NsoarTokenTypes.LBRACKET) {
                bracketDepth++;
                nameListOpen = false;
                expectName = false;
                return;
            }
            if (type == NsoarTokenTypes.RBRACE) {
                reset();
                return;
            }
            if (type == NsoarTokenTypes.RPAREN || type == NsoarTokenTypes.RBRACKET) {
                if (bracketDepth > 0) {
                    bracketDepth--;
                }
                nameListOpen = false;
                expectName = false;
                return;
            }
            if (!nameListOpen) {
                return;
            }
            if (expectName) {
                if (isNameToken(type)) {
                    expectName = false;
                    nameParsed = true;
                } else if (!(type == NsoarTokenTypes.KEYWORD && "mut".equals(text))) {
                    nameListOpen = false;
                }
                return;
            }
            if (type == NsoarTokenTypes.COMMA && nameParsed) {
                expectName = true;
                return;
            }
            if (type == NsoarTokenTypes.COLON) {
                return;
            }
            nameListOpen = false;
        }

        private static boolean isNameToken(IElementType type) {
            return type == NsoarTokenTypes.IDENTIFIER
                    || type == NsoarTokenTypes.DECLARATION_NAME
                    || type == NsoarTokenTypes.TYPE_NAME
                    || type == NsoarTokenTypes.FUNCTION_CALL
                    || type == NsoarTokenTypes.METHOD_CALL
                    || type == NsoarTokenTypes.FIELD_ACCESS
                    || type == NsoarTokenTypes.PACKAGE_NAME;
        }

        boolean isTypeAnnotationColon() {
            return valStatement && nameParsed && nameListOpen && !expectName && bracketDepth == 0;
        }

        void reset() {
            statementStart = true;
            valStatement = false;
            expectName = false;
            nameParsed = false;
            nameListOpen = false;
            bracketDepth = 0;
        }
    }
}
