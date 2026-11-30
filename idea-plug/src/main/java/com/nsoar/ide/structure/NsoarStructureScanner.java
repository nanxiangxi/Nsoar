package com.nsoar.ide.structure;

import com.intellij.psi.PsiElement;
import com.intellij.psi.PsiFile;
import com.intellij.psi.tree.IElementType;
import com.nsoar.ide.lexer.NsoarLexer;
import com.nsoar.ide.lexer.NsoarTokenTypes;
import org.jetbrains.annotations.NotNull;

import java.util.ArrayList;
import java.util.List;

/**
 * 从 Nsoar 源码中扫描顶层声明，构造结构视图节点。
 * <p>
 * 识别的顶层形态（与语言文档一致）：
 * <pre>
 * package NAME
 * import "path"
 * fn [self [mut]] NAME(...)
 * struct NAME / enum NAME / interface NAME / type NAME
 * impl[&lt;T&gt;] TYPE
 * val [mut] NAME
 * thread_local / thread_local_as NAME
 * extern fn NAME / intrinsic fn NAME
 * </pre>
 * {@code impl} 块内的方法作为 impl 节点的子项。扫描直接驱动词法器，
 * 不依赖结构化 AST。
 */
public final class NsoarStructureScanner {

    private NsoarStructureScanner() {
    }

    public static List<NsoarStructureTreeElement> scan(@NotNull PsiFile file) {
        CharSequence text = file.getViewProvider().getContents();
        if (text.length() == 0) {
            return List.of();
        }

        List<Token> tokens = significantTokens(text);
        List<NsoarStructureTreeElement> result = new ArrayList<>();
        int depth = 0;
        List<NsoarStructureTreeElement> implChildren = null;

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
                    implChildren = null;
                }
                continue;
            }

            if (depth > 0) {
                if (implChildren != null && token.type == NsoarTokenTypes.KEYWORD
                        && "fn".equals(token.text)) {
                    NsoarStructureTreeElement method = parseFunction(file, tokens, i, true);
                    if (method != null) {
                        implChildren.add(method);
                    }
                }
                continue;
            }

            if (token.type != NsoarTokenTypes.KEYWORD) {
                continue;
            }

            switch (token.text) {
                case "package": {
                    Token name = next(tokens, i);
                    if (name != null) {
                        result.add(leaf(file, name.text, NsoarStructureTreeElement.Kind.PACKAGE, name));
                    }
                    break;
                }
                case "import": {
                    Token path = next(tokens, i);
                    if (path != null && path.type == NsoarTokenTypes.STRING_LITERAL) {
                        result.add(leaf(file, unquote(path.text),
                                NsoarStructureTreeElement.Kind.IMPORT, path));
                    }
                    break;
                }
                case "fn": {
                    NsoarStructureTreeElement fn = parseFunction(file, tokens, i, false);
                    if (fn != null) {
                        result.add(fn);
                    }
                    break;
                }
                case "extern":
                case "intrinsic": {
                    Token fnToken = next(tokens, i);
                    if (fnToken != null && "fn".equals(fnToken.text)) {
                        NsoarStructureTreeElement fn = parseFunction(file, tokens, i + 1, false);
                        if (fn != null) {
                            result.add(fn);
                        }
                    }
                    break;
                }
                case "struct":
                case "enum":
                case "interface":
                case "type": {
                    Token name = next(tokens, i);
                    if (name != null && name.type == NsoarTokenTypes.IDENTIFIER) {
                        result.add(leaf(file, name.text, kindOf(token.text), name));
                    }
                    break;
                }
                case "impl": {
                    NsoarStructureTreeElement impl = parseImpl(file, tokens, i);
                    if (impl != null) {
                        result.add(impl);
                        implChildren = impl.getMutableChildren();
                    }
                    break;
                }
                case "val": {
                    Token name = next(tokens, i);
                    if (name != null && "mut".equals(name.text)) {
                        name = next(tokens, indexOf(tokens, name));
                    }
                    if (name != null && name.type == NsoarTokenTypes.IDENTIFIER) {
                        result.add(leaf(file, name.text, NsoarStructureTreeElement.Kind.VALUE, name));
                    }
                    break;
                }
                case "thread_local":
                case "thread_local_as": {
                    int nameIndex = i + 1;
                    Token maybeString = tokenAt(tokens, nameIndex);
                    if (maybeString != null && maybeString.type == NsoarTokenTypes.STRING_LITERAL) {
                        nameIndex++;
                    }
                    Token maybeMut = tokenAt(tokens, nameIndex);
                    if (maybeMut != null && "mut".equals(maybeMut.text)) {
                        nameIndex++;
                    }
                    Token name = tokenAt(tokens, nameIndex);
                    if (name != null && name.type == NsoarTokenTypes.IDENTIFIER) {
                        result.add(leaf(file, name.text,
                                NsoarStructureTreeElement.Kind.THREAD_LOCAL, name));
                    }
                    break;
                }
                default:
                    break;
            }
        }
        return result;
    }

    private static NsoarStructureTreeElement.Kind kindOf(String keyword) {
        switch (keyword) {
            case "struct":
                return NsoarStructureTreeElement.Kind.STRUCT;
            case "enum":
                return NsoarStructureTreeElement.Kind.ENUM;
            case "interface":
                return NsoarStructureTreeElement.Kind.INTERFACE;
            default:
                return NsoarStructureTreeElement.Kind.TYPE_ALIAS;
        }
    }

    private static NsoarStructureTreeElement parseFunction(PsiFile file, List<Token> tokens,
                                                           int fnIndex, boolean inImpl) {
        Token fnToken = tokenAt(tokens, fnIndex);
        if (fnToken == null) {
            return null;
        }
        int i = fnIndex + 1;
        boolean hasReceiver = false;
        boolean receiverMut = false;

        Token first = tokenAt(tokens, i);
        if (first == null) {
            return null;
        }
        if ("self".equals(first.text)) {
            hasReceiver = true;
            i++;
            Token maybeMut = tokenAt(tokens, i);
            if (maybeMut != null && "mut".equals(maybeMut.text)) {
                receiverMut = true;
                i++;
            }
        }
        Token name = tokenAt(tokens, i);
        if (name == null || name.type != NsoarTokenTypes.IDENTIFIER) {
            return null;
        }

        NsoarStructureTreeElement.Kind kind;
        if (hasReceiver) {
            kind = receiverMut
                    ? NsoarStructureTreeElement.Kind.MUT_METHOD
                    : NsoarStructureTreeElement.Kind.METHOD;
        } else if (inImpl) {
            kind = NsoarStructureTreeElement.Kind.ASSOCIATED_FUNCTION;
        } else {
            kind = NsoarStructureTreeElement.Kind.FUNCTION;
        }
        return leaf(file, name.text, kind, name);
    }

    private static NsoarStructureTreeElement parseImpl(PsiFile file, List<Token> tokens, int implIndex) {
        int i = implIndex + 1;
        Token token = tokenAt(tokens, i);
        if (token == null) {
            return null;
        }
        // impl<T> Type<T> / impl Type
        if ("<".equals(token.text)) {
            int depth = 0;
            while (i < tokens.size()) {
                Token t = tokens.get(i);
                if ("<".equals(t.text)) {
                    depth++;
                } else if (">".equals(t.text)) {
                    depth--;
                    if (depth == 0) {
                        i++;
                        break;
                    }
                }
                i++;
            }
            token = tokenAt(tokens, i);
            if (token == null) {
                return null;
            }
        }
        return leaf(file, token.text, NsoarStructureTreeElement.Kind.IMPL, token);
    }

    private static NsoarStructureTreeElement leaf(PsiFile file, String name,
                                                  NsoarStructureTreeElement.Kind kind,
                                                  Token token) {
        PsiElement element = file.findElementAt(token.offset);
        return NsoarStructureTreeElement.leaf(name, kind, element, token.offset);
    }

    // ------------------------------------------------------------------ token 工具

    private static final class Token {
        final IElementType type;
        final String text;
        final int offset;

        Token(IElementType type, String text, int offset) {
            this.type = type;
            this.text = text;
            this.offset = offset;
        }
    }

    private static List<Token> significantTokens(CharSequence text) {
        List<Token> tokens = new ArrayList<>();
        NsoarLexer lexer = new NsoarLexer();
        lexer.start(text);
        while (lexer.getTokenType() != null) {
            IElementType type = lexer.getTokenType();
            if (type != NsoarTokenTypes.WHITESPACE
                    && type != NsoarTokenTypes.LINE_COMMENT
                    && type != NsoarTokenTypes.BLOCK_COMMENT) {
                tokens.add(new Token(type, lexer.getTokenText(), lexer.getTokenStart()));
            }
            lexer.advance();
        }
        return tokens;
    }

    private static Token next(List<Token> tokens, int index) {
        return tokenAt(tokens, index + 1);
    }

    private static Token tokenAt(List<Token> tokens, int index) {
        if (index < 0 || index >= tokens.size()) {
            return null;
        }
        return tokens.get(index);
    }

    private static int indexOf(List<Token> tokens, Token token) {
        for (int i = 0; i < tokens.size(); i++) {
            if (tokens.get(i) == token) {
                return i;
            }
        }
        return -1;
    }

    private static String unquote(String text) {
        if (text.length() >= 2 && text.charAt(0) == '"' && text.charAt(text.length() - 1) == '"') {
            return text.substring(1, text.length() - 1);
        }
        return text;
    }
}
