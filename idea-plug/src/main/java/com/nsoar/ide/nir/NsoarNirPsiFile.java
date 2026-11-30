package com.nsoar.ide.nir;

import com.intellij.extapi.psi.PsiFileBase;
import com.intellij.openapi.fileTypes.FileType;
import com.intellij.psi.FileViewProvider;
import org.jetbrains.annotations.NotNull;

import javax.swing.Icon;

/**
 * NIR 文件的 PSI 根节点。
 */
public final class NsoarNirPsiFile extends PsiFileBase {

    public NsoarNirPsiFile(@NotNull FileViewProvider viewProvider) {
        super(viewProvider, NsoarNirLanguage.INSTANCE);
    }

    @NotNull
    @Override
    public FileType getFileType() {
        return NsoarNirFileType.INSTANCE;
    }

    @Override
    public Icon getIcon(int flags) {
        return NsoarNirFileType.INSTANCE.getIcon();
    }
}
