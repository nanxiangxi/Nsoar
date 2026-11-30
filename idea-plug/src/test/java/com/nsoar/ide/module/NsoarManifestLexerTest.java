package com.nsoar.ide.module;

import com.intellij.psi.tree.IElementType;
import com.nsoar.ide.module.NsoarManifestLexer;
import com.nsoar.ide.module.NsoarManifestTokenTypes;
import org.junit.jupiter.api.Test;

import java.util.ArrayList;
import java.util.List;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertTrue;

/**
 * 清单词法器测试。
 */
class NsoarManifestLexerTest {

    private static List<Token> tokens(String text) {
        NsoarManifestLexer lexer = new NsoarManifestLexer();
        lexer.start(text);
        List<Token> result = new ArrayList<>();
        while (lexer.getTokenType() != null) {
            result.add(new Token(lexer.getTokenType(), lexer.getTokenText()));
            lexer.advance();
        }
        return result;
    }

    private static List<Token> significant(String text) {
        List<Token> result = new ArrayList<>();
        for (Token t : tokens(text)) {
            if (t.type != NsoarManifestTokenTypes.WHITESPACE
                    && t.type != NsoarManifestTokenTypes.NEWLINE) {
                result.add(t);
            }
        }
        return result;
    }

    @Test
    void coversWholeBuffer() {
        String text = "name = \"webapp\"\n# comment\n[dependencies]\n\"a/b\" = \"^1.2.0\"\n";
        int covered = 0;
        for (Token t : tokens(text)) {
            covered += t.text.length();
        }
        assertEquals(text.length(), covered);
    }

    @Test
    void tokenizesKeyValue() {
        List<Token> ts = significant("name = \"webapp\"");
        assertEquals(NsoarManifestTokenTypes.KEY, ts.get(0).type);
        assertEquals("name", ts.get(0).text);
        assertEquals(NsoarManifestTokenTypes.EQUALS, ts.get(1).type);
        assertEquals(NsoarManifestTokenTypes.STRING, ts.get(2).type);
        assertEquals("\"webapp\"", ts.get(2).text);
    }

    @Test
    void recognizesKnownSections() {
        List<Token> ts = significant("[dependencies]\n[unknown]");
        assertEquals(NsoarManifestTokenTypes.SECTION_NAME, ts.get(0).type);
        assertEquals("[dependencies]", ts.get(0).text);
        assertEquals(NsoarManifestTokenTypes.BRACKET, ts.get(1).type);
        assertEquals("[unknown]", ts.get(1).text);
    }

    @Test
    void recognizesTableHeader() {
        List<Token> ts = significant("[[packages]]");
        assertEquals(NsoarManifestTokenTypes.SECTION_NAME, ts.get(0).type);
        assertEquals("[[packages]]", ts.get(0).text);
    }

    @Test
    void hashAndSlashSlashAreComments() {
        List<Token> ts = significant("# one\n// two\nname = \"x\"");
        assertEquals(NsoarManifestTokenTypes.COMMENT, ts.get(0).type);
        assertEquals("# one", ts.get(0).text);
        assertEquals(NsoarManifestTokenTypes.COMMENT, ts.get(1).type);
        assertEquals("// two", ts.get(1).text);
        assertEquals(NsoarManifestTokenTypes.KEY, ts.get(2).type);
    }

    @Test
    void commentInsideQuotesIsNotComment() {
        List<Token> ts = significant("\"a#b\" = \"c//d\"");
        // 第一行没有等号前的键名？这里是键名带引号，应作为 KEY
        assertEquals(NsoarManifestTokenTypes.KEY, ts.get(0).type);
        assertEquals("\"a#b\"", ts.get(0).text);
        assertEquals(NsoarManifestTokenTypes.STRING, ts.get(2).type);
        assertEquals("\"c//d\"", ts.get(2).text);
    }

    @Test
    void excludesSectionBarePatternIsValue() {
        List<Token> ts = significant("[excludes]\n\"testdata/**\"\n*.tmp");
        assertEquals(NsoarManifestTokenTypes.SECTION_NAME, ts.get(0).type);
        assertEquals(NsoarManifestTokenTypes.VALUE, ts.get(1).type);
        assertEquals("\"testdata/**\"", ts.get(1).text);
        assertEquals(NsoarManifestTokenTypes.VALUE, ts.get(2).type);
        assertEquals("*.tmp", ts.get(2).text);
    }

    @Test
    void dependencyKeyKeepsQuotes() {
        List<Token> ts = significant("\"github.com/user/pkg\" = \"^1.2.0\"");
        assertEquals(NsoarManifestTokenTypes.KEY, ts.get(0).type);
        assertEquals("\"github.com/user/pkg\"", ts.get(0).text);
        assertEquals(NsoarManifestTokenTypes.STRING, ts.get(2).type);
        assertEquals("\"^1.2.0\"", ts.get(2).text);
    }

    @Test
    void unterminatedStringStopsAtLineEnd() {
        List<Token> ts = significant("name = \"unterminated\nversion = \"1.0.0\"");
        assertEquals(NsoarManifestTokenTypes.STRING, ts.get(2).type);
        assertEquals("\"unterminated", ts.get(2).text);
        assertTrue(ts.size() >= 5);
    }

    @Test
    void lexerCanRestart() {
        NsoarManifestLexer lexer = new NsoarManifestLexer();
        lexer.start("name = \"a\"");
        assertTrue(lexer.getTokenType() != null);
        lexer.start("[packages]", 1, 9, 0);
        assertEquals("packages", lexer.getTokenText());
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
