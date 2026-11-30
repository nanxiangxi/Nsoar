package com.nsoar.ide.module;

import com.intellij.lang.Language;
import com.intellij.openapi.fileTypes.FileType;
import com.intellij.openapi.project.Project;
import com.intellij.openapi.vfs.VirtualFile;
import com.intellij.psi.FileViewProvider;
import com.intellij.psi.FileViewProviderFactory;
import com.intellij.psi.PsiManager;
import com.intellij.psi.SingleRootFileViewProvider;
import org.jetbrains.annotations.NotNull;

/**
 * 为 {@code nsoar.mod} / {@code nsoar.lock} 创建 PSI 视图。
 */
public final class NsoarManifestFileViewProviderFactory implements FileViewProviderFactory {

    @NotNull
    @Override
    public FileViewProvider createFileViewProvider(@NotNull VirtualFile file,
                                                   @NotNull Language language,
                                                   @NotNull PsiManager manager,
                                                   boolean eventSystemEnabled) {
        FileType fileType = file.getFileType();
        if (!(fileType instanceof NsoarManifestFileType)) {
            fileType = NsoarManifestFileType.INSTANCE;
        }
        return new SingleRootFileViewProvider(manager, file, eventSystemEnabled, fileType);
    }
}
