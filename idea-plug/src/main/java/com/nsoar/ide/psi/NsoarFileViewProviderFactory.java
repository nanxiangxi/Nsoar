package com.nsoar.ide.psi;

import com.intellij.lang.Language;
import com.intellij.openapi.fileTypes.FileType;
import com.intellij.openapi.project.Project;
import com.intellij.openapi.vfs.VirtualFile;
import com.intellij.psi.FileViewProvider;
import com.intellij.psi.FileViewProviderFactory;
import com.intellij.psi.PsiManager;
import com.intellij.psi.SingleRootFileViewProvider;
import com.nsoar.ide.lang.NsoarFileType;
import com.nsoar.ide.lang.NsoarLanguage;
import org.jetbrains.annotations.NotNull;

/**
 * 为 {@code .nsr} 文件创建 PSI 视图。
 */
public final class NsoarFileViewProviderFactory implements FileViewProviderFactory {

    @NotNull
    @Override
    public FileViewProvider createFileViewProvider(@NotNull VirtualFile file,
                                                   @NotNull Language language,
                                                   @NotNull PsiManager manager,
                                                   boolean eventSystemEnabled) {
        FileType fileType = file.getFileType();
        if (!(fileType instanceof NsoarFileType)) {
            fileType = NsoarFileType.INSTANCE;
        }
        return new SingleRootFileViewProvider(manager, file, eventSystemEnabled, fileType);
    }
}
