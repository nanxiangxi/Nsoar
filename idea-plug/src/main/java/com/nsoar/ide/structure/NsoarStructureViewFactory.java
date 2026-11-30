package com.nsoar.ide.structure;

import com.intellij.ide.structureView.StructureViewBuilder;
import com.intellij.ide.structureView.TreeBasedStructureViewBuilder;
import com.intellij.lang.PsiStructureViewFactory;
import com.intellij.openapi.editor.Editor;
import com.intellij.psi.PsiFile;
import com.nsoar.ide.psi.NsoarPsiFile;
import org.jetbrains.annotations.NotNull;
import org.jetbrains.annotations.Nullable;

/**
 * 为 Nsoar 文件提供结构视图（Structure 工具窗口）。
 */
public final class NsoarStructureViewFactory implements PsiStructureViewFactory {

    @Nullable
    @Override
    public StructureViewBuilder getStructureViewBuilder(@NotNull PsiFile psiFile) {
        if (!(psiFile instanceof NsoarPsiFile)) {
            return null;
        }
        return new TreeBasedStructureViewBuilder() {
            @NotNull
            @Override
            public com.intellij.ide.structureView.StructureViewModel createStructureViewModel(@Nullable Editor editor) {
                return new NsoarStructureViewModel(psiFile, editor);
            }
        };
    }
}
