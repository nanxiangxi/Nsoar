package com.nsoar.ide.module;

import com.intellij.ide.structureView.StructureViewBuilder;
import com.intellij.ide.structureView.StructureViewModel;
import com.intellij.ide.structureView.StructureViewModelBase;
import com.intellij.ide.structureView.TreeBasedStructureViewBuilder;
import com.intellij.lang.PsiStructureViewFactory;
import com.intellij.openapi.editor.Editor;
import com.intellij.psi.PsiFile;
import org.jetbrains.annotations.NotNull;
import org.jetbrains.annotations.Nullable;

/**
 * {@code nsoar.mod} / {@code nsoar.lock} 结构视图。
 */
public final class NsoarManifestStructureViewFactory implements PsiStructureViewFactory {

    @Nullable
    @Override
    public StructureViewBuilder getStructureViewBuilder(@NotNull PsiFile psiFile) {
        if (!(psiFile instanceof NsoarManifestPsiFile)) {
            return null;
        }
        return new TreeBasedStructureViewBuilder() {
            @NotNull
            @Override
            public StructureViewModel createStructureViewModel(@Nullable Editor editor) {
                return new StructureViewModelBase(psiFile, editor, root(psiFile));
            }
        };
    }

    private static NsoarManifestStructureTreeElement root(PsiFile file) {
        NsoarManifestStructureTreeElement root = NsoarManifestStructureTreeElement.root(file);
        root.fill(file.getViewProvider().getContents().toString(), file.getName());
        return root;
    }
}
