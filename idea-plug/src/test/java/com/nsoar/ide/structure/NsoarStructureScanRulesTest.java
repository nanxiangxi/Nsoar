package com.nsoar.ide.structure;

import com.intellij.psi.tree.IElementType;
import com.nsoar.ide.lexer.NsoarLexer;
import com.nsoar.ide.lexer.NsoarTokenTypes;
import org.junit.jupiter.api.Test;

import java.util.ArrayList;
import java.util.List;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertTrue;

/**
 * 结构视图声明扫描的纯逻辑测试（不依赖 IDE 运行时）：
 * 直接复用扫描器的规则，在词法器 token 流上验证识别结果。
 */
class NsoarStructureScanRulesTest {

    @Test
    void findsTopLevelDeclarations() {
        String source = "package main\n"
                + "\n"
                + "import (\n"
                + "    \"fmt\"\n"
                + "    \"strlib\"\n"
                + ")\n"
                + "\n"
                + "val MaxRetries int = 3\n"
                + "val mut counter := 0\n"
                + "type Callback fn(int) : int\n"
                + "\n"
                + "enum Color { Red, Green }\n"
                + "\n"
                + "struct Point\n"
                + "{\n"
                + "    x int\n"
                + "}\n"
                + "\n"
                + "interface Display\n"
                + "{\n"
                + "    fn toString(self) : string\n"
                + "}\n"
                + "\n"
                + "impl Point\n"
                + "{\n"
                + "    fn New(x int) : Point { r> Point { x: x } }\n"
                + "    fn self sum() : int { r> self.x }\n"
                + "    fn self mut shift(dx int) { self.x = self.x + dx }\n"
                + "}\n"
                + "\n"
                + "fn main()\n"
                + "{\n"
                + "    val local := 1\n"
                + "}\n";

        List<String> names = scanDeclarationNames(source);

        assertTrue(names.contains("package:main"), names.toString());
        assertTrue(names.contains("fn:main"), names.toString());
        assertTrue(names.contains("struct:Point"), names.toString());
        assertTrue(names.contains("enum:Color"), names.toString());
        assertTrue(names.contains("interface:Display"), names.toString());
        assertTrue(names.contains("type:Callback"), names.toString());
        assertTrue(names.contains("val:MaxRetries"), names.toString());
        assertTrue(names.contains("val:counter"), names.toString());
        assertTrue(names.contains("impl:Point"), names.toString());
        assertTrue(names.contains("method:sum"), names.toString());
        assertTrue(names.contains("mut_method:shift"), names.toString());
        assertTrue(names.contains("associated:New"), names.toString());
        // 函数体内的局部 val 不应出现在顶层
        assertTrue(!names.contains("val:local"), names.toString());
    }

    @Test
    void findsExternAndThreadLocal() {
        String source = "thread_local mut gArena ptr\n"
                + "extern fn strlen(s ptr) : int64\n"
                + "intrinsic fn __print(msg string)\n";

        List<String> names = scanDeclarationNames(source);
        assertTrue(names.contains("thread_local:gArena"), names.toString());
        assertTrue(names.contains("fn:strlen"), names.toString());
        assertTrue(names.contains("fn:__print"), names.toString());
    }

    // ------------------------------------------------------------------ 轻量扫描（与 scanner 规则一致）

    private static List<String> scanDeclarationNames(String source) {
        List<Token> tokens = tokens(source);
        List<String> result = new ArrayList<>();
        int depth = 0;
        boolean inImpl = false;

        for (int i = 0; i < tokens.size(); i++) {
            Token token = tokens.get(i);
            if (token.type == NsoarTokenTypes.LBRACE) {
                depth++;
                continue;
            }
            if (token.type == NsoarTokenTypes.RBRACE) {
                if (depth > 0) {
                    depth--;
                }
                if (depth == 0) {
                    inImpl = false;
                }
                continue;
            }
            if (depth > 0) {
                if (inImpl && token.type == NsoarTokenTypes.KEYWORD && "fn".equals(token.text)) {
                    result.add(describeFunction(tokens, i, true));
                }
                continue;
            }
            if (token.type != NsoarTokenTypes.KEYWORD) {
                continue;
            }
            switch (token.text) {
                case "package":
                    result.add("package:" + at(tokens, i + 1));
                    break;
                case "struct":
                case "enum":
                case "interface":
                case "type":
                    result.add(token.text + ":" + at(tokens, i + 1));
                    break;
                case "impl":
                    inImpl = true;
                    result.add("impl:" + at(tokens, i + 1));
                    break;
                case "val": {
                    int k = i + 1;
                    if ("mut".equals(at(tokens, k))) {
                        k++;
                    }
                    result.add("val:" + at(tokens, k));
                    break;
                }
                case "thread_local":
                case "thread_local_as": {
                    int k = i + 1;
                    if (k < tokens.size() && tokens.get(k).type == NsoarTokenTypes.STRING_LITERAL) {
                        k++;
                    }
                    if ("mut".equals(at(tokens, k))) {
                        k++;
                    }
                    result.add("thread_local:" + at(tokens, k));
                    break;
                }
                case "extern":
                case "intrinsic": {
                    if ("fn".equals(at(tokens, i + 1))) {
                        result.add(describeFunction(tokens, i + 1, false));
                    }
                    break;
                }
                case "fn":
                    result.add(describeFunction(tokens, i, false));
                    break;
                default:
                    break;
            }
        }
        return result;
    }

    private static String describeFunction(List<Token> tokens, int fnIndex, boolean inImpl) {
        int i = fnIndex + 1;
        boolean receiver = "self".equals(at(tokens, i));
        boolean mut = false;
        if (receiver) {
            i++;
            if ("mut".equals(at(tokens, i))) {
                mut = true;
                i++;
            }
        }
        String name = at(tokens, i);
        if (receiver) {
            return (mut ? "mut_method:" : "method:") + name;
        }
        return (inImpl ? "associated:" : "fn:") + name;
    }

    private static String at(List<Token> tokens, int index) {
        return index >= 0 && index < tokens.size() ? tokens.get(index).text : "";
    }

    private static List<Token> tokens(String source) {
        List<Token> tokens = new ArrayList<>();
        NsoarLexer lexer = new NsoarLexer();
        lexer.start(source);
        while (lexer.getTokenType() != null) {
            IElementType type = lexer.getTokenType();
            if (type != NsoarTokenTypes.WHITESPACE
                    && type != NsoarTokenTypes.LINE_COMMENT
                    && type != NsoarTokenTypes.BLOCK_COMMENT) {
                tokens.add(new Token(type, lexer.getTokenText()));
            }
            lexer.advance();
        }
        return tokens;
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
