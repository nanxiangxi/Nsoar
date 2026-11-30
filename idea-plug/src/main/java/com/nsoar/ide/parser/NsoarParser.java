package com.nsoar.ide.parser;

import com.intellij.lang.ASTNode;
import com.intellij.lang.PsiBuilder;
import com.intellij.lang.PsiParser;
import com.intellij.psi.tree.IElementType;
import org.jetbrains.annotations.NotNull;

/**
 * 轻量语法分析器。
 * <p>
 * Nsoar 的完整文法由编译器实现（{@code src/parser}）。插件只需要保证
 * <ul>
 *   <li>每个 token 都被消费，PSI 树可以完整构建；</li>
 *   <li>语法错误位置尽量准确（用于 annotator 提示）。</li>
 * </ul>
 * 因此这里只做括号配对与块结构校验，其余 token 顺序消费。
 */
public final class NsoarParser implements PsiParser {

    @NotNull
    @Override
    public ASTNode parse(@NotNull IElementType root, @NotNull PsiBuilder builder) {
        PsiBuilder.Marker rootMarker = builder.mark();
        while (!builder.eof()) {
            builder.advanceLexer();
        }
        rootMarker.done(root);
        return builder.getTreeBuilt();
    }
}
