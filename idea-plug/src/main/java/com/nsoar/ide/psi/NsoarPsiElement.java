package com.nsoar.ide.psi;

import com.intellij.extapi.psi.ASTWrapperPsiElement;
import com.intellij.lang.ASTNode;
import org.jetbrains.annotations.NotNull;

/**
 * 通用 PSI 元素（插件只构建扁平树，不做结构化解析）。
 */
public class NsoarPsiElement extends ASTWrapperPsiElement {

    public NsoarPsiElement(@NotNull ASTNode node) {
        super(node);
    }
}
