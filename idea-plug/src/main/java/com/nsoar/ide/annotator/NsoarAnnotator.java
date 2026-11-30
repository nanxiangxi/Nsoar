package com.nsoar.ide.annotator;

import com.intellij.lang.annotation.AnnotationHolder;
import com.intellij.lang.annotation.Annotator;
import com.intellij.lang.annotation.HighlightSeverity;
import com.intellij.openapi.util.TextRange;
import com.intellij.psi.PsiElement;
import com.intellij.psi.PsiFile;
import com.intellij.psi.tree.IElementType;
import com.nsoar.ide.lexer.NsoarLexer;
import com.nsoar.ide.lexer.NsoarTokenTypes;
import com.nsoar.ide.module.NsoarManifestRules;
import org.jetbrains.annotations.NotNull;

import java.util.ArrayDeque;
import java.util.Deque;

/**
 * Nsoar 源文件（{@code .nsr}）的轻量语法检查。
 * <p>
 * 只报告「确定违反规范」的写法，避免误报：
 * <ul>
 *   <li>非法字符、未闭合字符串 / 块注释</li>
 *   <li>分号（语句以换行分隔）</li>
 *   <li>误用 {@code return} / {@code var} / {@code let}</li>
 *   <li>{@code val x: T} 冒号类型标注</li>
 *   <li>括号不配对</li>
 *   <li>文件头 {@code //build:} 条件表达式非法</li>
 * </ul>
 * 直接驱动词法器扫描文本，不依赖 AST 是否保留空白 / 注释节点。
 */
public final class NsoarAnnotator implements Annotator {

    @Override
    public void annotate(@NotNull PsiElement element, @NotNull AnnotationHolder holder) {
        if (!(element instanceof PsiFile)) {
            return;
        }
        PsiFile file = (PsiFile) element;
        CharSequence text = file.getViewProvider().getContents();
        if (text.length() == 0) {
            return;
        }
        scan(file, text, holder);
    }

    private static void scan(PsiFile file, CharSequence text, AnnotationHolder holder) {
        NsoarLexer lexer = new NsoarLexer();
        lexer.start(text);
        Deque<Open> stack = new ArrayDeque<>();
        ValDeclState valState = new ValDeclState();

        while (lexer.getTokenType() != null) {
            IElementType type = lexer.getTokenType();
            String tokenText = lexer.getTokenText();
            TextRange range = new TextRange(lexer.getTokenStart(), lexer.getTokenEnd());

            // `val x: T` 判定依赖语句级状态，必须在逐 token 分支之前更新。
            if (type == NsoarTokenTypes.COLON && valState.isTypeAnnotationColon()) {
                holder.newAnnotation(HighlightSeverity.WARNING,
                                "val 类型标注必须使用空格形式（如 'val x int = 1'），禁止冒号")
                        .range(range).create();
            }
            valState.accept(type, tokenText);

            if (type == NsoarTokenTypes.BAD_CHARACTER) {
                holder.newAnnotation(HighlightSeverity.ERROR, "无法识别的字符 '" + tokenText + "'")
                        .range(range).create();
            } else if (type == NsoarTokenTypes.STRING_LITERAL) {
                if (!isClosedString(tokenText)) {
                    holder.newAnnotation(HighlightSeverity.ERROR, "字符串未闭合")
                            .range(range).create();
                }
            } else if (type == NsoarTokenTypes.CHAR_LITERAL) {
                String problem = checkCharLiteral(tokenText);
                if (problem != null) {
                    holder.newAnnotation(HighlightSeverity.ERROR, problem)
                            .range(range).create();
                }
            } else if (type == NsoarTokenTypes.BLOCK_COMMENT) {
                if (tokenText.length() < 4 || !tokenText.endsWith("*/")) {
                    holder.newAnnotation(HighlightSeverity.ERROR, "块注释未闭合（缺少 '*/'）")
                            .range(range).create();
                }
            } else if (type == NsoarTokenTypes.SEMICOLON) {
                holder.newAnnotation(HighlightSeverity.WARNING, "Nsoar 语句以换行分隔，不能使用分号 ';'")
                        .range(range).create();
            } else if (type == NsoarTokenTypes.IDENTIFIER) {
                checkIdentifier(holder, tokenText, range);
            } else if (type == NsoarTokenTypes.LPAREN
                    || type == NsoarTokenTypes.LBRACE
                    || type == NsoarTokenTypes.LBRACKET) {
                stack.push(new Open(type, range, tokenText));
            } else if (type == NsoarTokenTypes.RPAREN
                    || type == NsoarTokenTypes.RBRACE
                    || type == NsoarTokenTypes.RBRACKET) {
                Open open = stack.poll();
                if (open == null || !matches(open.type, type)) {
                    holder.newAnnotation(HighlightSeverity.ERROR, "多余的 '" + tokenText + "'")
                            .range(range).create();
                }
            }
            lexer.advance();
        }

        while (!stack.isEmpty()) {
            Open open = stack.pop();
            holder.newAnnotation(HighlightSeverity.ERROR,
                            "'" + open.text + "' 缺少配对的 '" + matchingClose(open.type) + "'")
                    .range(open.range).create();
        }

        checkBuildTags(text.toString(), holder);
    }

    /**
     * {@code val} 声明语句的状态机。
     * <p>
     * 编译器 {@code parseValStmt} 的形态是
     * {@code val [mut] name (, name)* [类型] [= 值 | := 值]}，
     * 其中类型只能用**空格**形式。因此「冒号是类型标注」的充要条件是：
     * <ol>
     *   <li>本语句以 {@code val} 开头；</li>
     *   <li>已经解析到至少一个名字，且名字列表尚未被其他记号终止；</li>
     *   <li>当前不在任何 {@code () [] {}} 内部。</li>
     * </ol>
     * 第 3 条排除了结构体字面量 {@code Token { typ: typ, literal: literal }}：
     * 那里的冒号在花括号内，是字段分隔符而不是类型标注。
     */
    private static final class ValDeclState {

        /** 语句起始（行首、{@code ;} 之后、{@code {}} 之后）。 */
        private boolean statementStart = true;
        /** 本语句以 val 开头。 */
        private boolean valStatement;
        /** 下一个标识符是名字列表中的名字。 */
        private boolean expectName;
        /** 名字列表里已解析到名字（说明可以跟冒号了）。 */
        private boolean nameParsed;
        /** 名字列表仍然开放（未被类型/赋值等记号终止）。 */
        private boolean nameListOpen;
        /** 语句内的括号深度。 */
        private int bracketDepth;

        void accept(IElementType type, String text) {
            if (type == NsoarTokenTypes.WHITESPACE) {
                // 换行并入 WHITESPACE token；语句以换行分隔，遇到换行即结束本语句。
                if (text.indexOf('\n') >= 0 || text.indexOf('\r') >= 0) {
                    resetStatement();
                }
                return;
            }
            if (type == NsoarTokenTypes.LINE_COMMENT) {
                return;
            }
            if (type == NsoarTokenTypes.SEMICOLON) {
                resetStatement();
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

            if (type == NsoarTokenTypes.LBRACE
                    || type == NsoarTokenTypes.LPAREN
                    || type == NsoarTokenTypes.LBRACKET) {
                bracketDepth++;
                nameListOpen = false;
                expectName = false;
                return;
            }
            if (type == NsoarTokenTypes.RBRACE) {
                resetStatement();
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
            // val mut name / val name
            if (expectName) {
                if (isNameToken(type)) {
                    expectName = false;
                    nameParsed = true;
                } else if (type == NsoarTokenTypes.KEYWORD && "mut".equals(text)) {
                    // val mut 之后仍是名字位置
                    expectName = true;
                } else {
                    nameListOpen = false;
                }
                return;
            }
            // val a, b
            if (type == NsoarTokenTypes.COMMA && nameParsed) {
                expectName = true;
                return;
            }
            if (type == NsoarTokenTypes.COLON) {
                // 冒号本身不终止名字列表（由 isTypeAnnotationColon 判定并报告）
                return;
            }
            // 类型标注、= / := 等：名字列表结束
            nameListOpen = false;
        }

        /** 名字类 token：普通标识符及其语义细分形式。 */
        private static boolean isNameToken(IElementType type) {
            return type == NsoarTokenTypes.IDENTIFIER
                    || type == NsoarTokenTypes.DECLARATION_NAME
                    || type == NsoarTokenTypes.TYPE_NAME
                    || type == NsoarTokenTypes.FUNCTION_CALL
                    || type == NsoarTokenTypes.METHOD_CALL
                    || type == NsoarTokenTypes.FIELD_ACCESS
                    || type == NsoarTokenTypes.PACKAGE_NAME;
        }

        /** 当前这个冒号是否属于非法的 {@code val x: T} 类型标注。 */
        boolean isTypeAnnotationColon() {
            return valStatement && nameParsed && nameListOpen
                    && !expectName && bracketDepth == 0;
        }

        private void resetStatement() {
            statementStart = true;
            valStatement = false;
            expectName = false;
            nameParsed = false;
            nameListOpen = false;
            bracketDepth = 0;
        }
    }

    private static void checkIdentifier(AnnotationHolder holder, String tokenText, TextRange range) {
        if ("return".equals(tokenText)) {
            holder.newAnnotation(HighlightSeverity.WARNING,
                            "Nsoar 没有 'return' 关键字；返回值用 'r>'，提前结束用裸 'r>'")
                    .range(range).create();
        } else if ("var".equals(tokenText) || "let".equals(tokenText)) {
            holder.newAnnotation(HighlightSeverity.WARNING,
                            "Nsoar 没有 '" + tokenText + "'；用 'val' 声明值，可变绑定写 'val mut'")
                    .range(range).create();
        }
        // D358：旧类型别名已移除，提示改用唯一写法。
        String suggestion = NsoarTokenTypes.legacyTypeSuggestion(tokenText);
        if (suggestion != null) {
            holder.newAnnotation(HighlightSeverity.WARNING,
                            "类型 '" + tokenText + "' 已移除（D358）：请改用 '" + suggestion + "'")
                    .range(range).create();
        }
    }

    /** 文件头 {@code //build:} 条件表达式校验（package 之前）。 */
    private static void checkBuildTags(String text, AnnotationHolder holder) {
        int offset = 0;
        for (String raw : text.split("\n", -1)) {
            String line = raw.trim();
            if (line.startsWith("package ") || line.equals("package") || line.startsWith("package\t")) {
                break;
            }
            if (line.startsWith("//build:")) {
                String expr = line.substring("//build:".length()).trim();
                String error = NsoarManifestRules.validateBuildExpr(expr);
                if (error != null) {
                    holder.newAnnotation(HighlightSeverity.ERROR, error)
                            .range(new TextRange(offset, offset + raw.length()))
                            .create();
                }
            }
            offset += raw.length() + 1;
        }
    }

    private static boolean isClosedString(String text) {
        if (text.length() < 2 || text.charAt(0) != '"') {
            return false;
        }
        int last = text.length() - 1;
        int backslashes = 0;
        for (int i = last - 1; i >= 1 && text.charAt(i) == '\\'; i--) {
            backslashes++;
        }
        return backslashes % 2 == 0 && text.charAt(last) == '"';
    }

    /**
     * 字符字面量校验，规则来自编译器 {@code readCharLit}：
     * 必须闭合、恰好一个码点、转义合法、码点在 0..255。
     *
     * @return 错误信息；合法返回 null
     */
    private static String checkCharLiteral(String text) {
        if (text.length() < 2 || text.charAt(0) != '\'') {
            return "字符字面量未闭合";
        }
        if (text.charAt(text.length() - 1) != '\'' || text.length() == 1) {
            return "字符字面量未闭合（缺少结束的单引号 '）";
        }
        String inner = text.substring(1, text.length() - 1);
        if (inner.isEmpty()) {
            return "字符字面量必须恰好包含一个字符";
        }
        if (inner.length() > 1 && inner.charAt(0) != '\\') {
            return "字符字面量必须恰好包含一个字符（'ab' 不是字符串的简写）";
        }
        if (inner.charAt(0) == '\\') {
            if (inner.length() < 2) {
                return "未知的字符转义";
            }
            char esc = inner.charAt(1);
            if ("ntr0\\'\"".indexOf(esc) < 0) {
                return "未知的字符转义 '\\" + esc + "'（支持 \\n \\t \\r \\0 \\\\ \\' \\\"）";
            }
            if (inner.length() > 2) {
                return "字符字面量必须恰好包含一个字符";
            }
            return null;
        }
        // 非转义：char 是 uint8，码点必须在 0..255
        int codePoint = inner.codePointAt(0);
        if (inner.codePointCount(0, inner.length()) != 1) {
            return "字符字面量必须恰好包含一个字符";
        }
        if (codePoint < 0 || codePoint > 255) {
            return "字符字面量超出 char 范围（0..255）：U+" + Integer.toHexString(codePoint).toUpperCase();
        }
        return null;
    }

    private static boolean matches(IElementType open, IElementType close) {
        return (open == NsoarTokenTypes.LPAREN && close == NsoarTokenTypes.RPAREN)
                || (open == NsoarTokenTypes.LBRACE && close == NsoarTokenTypes.RBRACE)
                || (open == NsoarTokenTypes.LBRACKET && close == NsoarTokenTypes.RBRACKET);
    }

    private static String matchingClose(IElementType open) {
        if (open == NsoarTokenTypes.LPAREN) {
            return ")";
        }
        if (open == NsoarTokenTypes.LBRACE) {
            return "}";
        }
        return "]";
    }

    private static final class Open {
        final IElementType type;
        final TextRange range;
        final String text;

        Open(IElementType type, TextRange range, String text) {
            this.type = type;
            this.range = range;
            this.text = text;
        }
    }
}
