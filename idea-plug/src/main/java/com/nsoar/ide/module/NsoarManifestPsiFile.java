package com.nsoar.ide.module;

import com.intellij.extapi.psi.PsiFileBase;
import com.intellij.openapi.fileTypes.FileType;
import com.intellij.psi.FileViewProvider;
import org.jetbrains.annotations.NotNull;

import javax.swing.Icon;

/**
 * {@code nsoar.mod} / {@code nsoar.lock} 的 PSI 根节点。
 */
public final class NsoarManifestPsiFile extends PsiFileBase {

    public NsoarManifestPsiFile(@NotNull FileViewProvider viewProvider) {
        super(viewProvider, NsoarManifestLanguage.INSTANCE);
    }

    @NotNull
    @Override
    public FileType getFileType() {
        return NsoarManifestFileType.INSTANCE;
    }

    @Override
    public Icon getIcon(int flags) {
        return NsoarManifestFileType.INSTANCE.getIcon();
    }

    @Override
    public String toString() {
        return "NsoarManifestFile:" + getName();
    }
}
