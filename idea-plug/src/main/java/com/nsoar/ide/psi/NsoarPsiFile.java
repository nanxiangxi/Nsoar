package com.nsoar.ide.psi;

import com.intellij.extapi.psi.PsiFileBase;
import com.intellij.openapi.fileTypes.FileType;
import com.intellij.psi.FileViewProvider;
import com.nsoar.ide.lang.NsoarFileType;
import com.nsoar.ide.lang.NsoarLanguage;
import org.jetbrains.annotations.NotNull;

import javax.swing.Icon;

/**
 * {@code .nsr} 文件的 PSI 根节点。
 */
public final class NsoarPsiFile extends PsiFileBase {

    public NsoarPsiFile(@NotNull FileViewProvider viewProvider) {
        super(viewProvider, NsoarLanguage.INSTANCE);
    }

    @NotNull
    @Override
    public FileType getFileType() {
        return NsoarFileType.INSTANCE;
    }

    @Override
    public Icon getIcon(int flags) {
        return NsoarFileType.INSTANCE.getIcon();
    }

    @Override
    public String toString() {
        return "NsoarFile:" + getName();
    }
}
