package com.nsoar.ide.structure;

import com.intellij.ide.structureView.StructureViewTreeElement;
import com.intellij.ide.util.treeView.smartTree.TreeElement;
import com.intellij.navigation.ItemPresentation;
import com.intellij.psi.PsiFile;
import com.nsoar.ide.lang.NsoarIcons;
import org.jetbrains.annotations.NotNull;
import org.jetbrains.annotations.Nullable;

import javax.swing.Icon;
import java.util.List;

/**
 * 结构视图根节点：文件名 + 顶层声明。
 */
public final class NsoarFileTreeElement implements StructureViewTreeElement {

    private final PsiFile file;
    private final String fileName;

    public NsoarFileTreeElement(@NotNull PsiFile file) {
        this.file = file;
        this.fileName = file.getName();
    }

    @Override
    public Object getValue() {
        return file;
    }

    @NotNull
    @Override
    public ItemPresentation getPresentation() {
        return new ItemPresentation() {
            @Nullable
            @Override
            public String getPresentableText() {
                return fileName;
            }

            @Nullable
            @Override
            public String getLocationString() {
                return null;
            }

            @Nullable
            @Override
            public Icon getIcon(boolean unused) {
                return NsoarIcons.FILE;
            }
        };
    }

    @NotNull
    @Override
    public TreeElement[] getChildren() {
        List<NsoarStructureTreeElement> children = NsoarStructureScanner.scan(file);
        return children.isEmpty() ? TreeElement.EMPTY_ARRAY : children.toArray(TreeElement.EMPTY_ARRAY);
    }

    @Override
    public void navigate(boolean requestFocus) {
        if (file.isValid()) {
            file.navigate(requestFocus);
        }
    }

    @Override
    public boolean canNavigate() {
        return file.isValid();
    }

    @Override
    public boolean canNavigateToSource() {
        return canNavigate();
    }
}
