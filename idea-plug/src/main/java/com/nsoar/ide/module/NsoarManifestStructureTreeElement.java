package com.nsoar.ide.module;

import com.intellij.ide.structureView.StructureViewTreeElement;
import com.intellij.ide.util.treeView.smartTree.TreeElement;
import com.intellij.navigation.ItemPresentation;
import com.intellij.psi.PsiFile;
import com.nsoar.ide.lang.NsoarIcons;
import org.jetbrains.annotations.NotNull;
import org.jetbrains.annotations.Nullable;

import javax.swing.Icon;
import java.util.ArrayList;
import java.util.List;

/**
 * {@code nsoar.mod} / {@code nsoar.lock} 结构视图：
 * 顶层字段 → 段 → 段内条目 → {@code [[packages]]} 包。
 */
public final class NsoarManifestStructureTreeElement implements StructureViewTreeElement {

    private final String name;
    private final String label;
    private final Icon icon;
    private final List<NsoarManifestStructureTreeElement> children = new ArrayList<>();

    public NsoarManifestStructureTreeElement(@NotNull String name, @Nullable String label, @Nullable Icon icon) {
        this.name = name;
        this.label = label;
        this.icon = icon;
    }

    public void addChild(NsoarManifestStructureTreeElement child) {
        children.add(child);
    }

    public static NsoarManifestStructureTreeElement root(@NotNull PsiFile file) {
        return new NsoarManifestStructureTreeElement(file.getName(), null, NsoarIcons.MANIFEST);
    }

    /** 解析清单文本并填充子节点。 */
    public void fill(@NotNull String text, @NotNull String fileName) {
        boolean lock = NsoarManifestRules.isLockFile(fileName);
        NsoarManifestStructureTreeElement section = null;
        NsoarManifestStructureTreeElement packageEntry = null;

        for (String raw : text.split("\n", -1)) {
            String line = NsoarManifestRules.stripComment(raw).trim();
            if (line.isEmpty()) {
                continue;
            }
            if (line.startsWith("[[")) {
                String name = line.replace("[", "").replace("]", "").trim();
                packageEntry = new NsoarManifestStructureTreeElement(
                        name.isEmpty() ? "packages" : name, "packages", NsoarIcons.MANIFEST);
                addChild(packageEntry);
                section = null;
                continue;
            }
            if (line.startsWith("[")) {
                String name = line.replace("[", "").replace("]", "").trim();
                section = new NsoarManifestStructureTreeElement(name, "section", NsoarIcons.MANIFEST);
                addChild(section);
                packageEntry = null;
                continue;
            }
            NsoarManifestRules.KeyValue kv = NsoarManifestRules.splitKeyValue(line);
            if (kv == null) {
                continue;
            }
            NsoarManifestStructureTreeElement entry =
                    new NsoarManifestStructureTreeElement(kv.key, kv.value, NsoarIcons.MANIFEST);
            if (packageEntry != null) {
                packageEntry.addChild(entry);
            } else if (section != null) {
                section.addChild(entry);
            } else {
                addChild(entry);
            }
        }
    }

    @Override
    public Object getValue() {
        return this;
    }

    @NotNull
    @Override
    public ItemPresentation getPresentation() {
        return new ItemPresentation() {
            @Nullable
            @Override
            public String getPresentableText() {
                return name;
            }

            @Nullable
            @Override
            public String getLocationString() {
                return label;
            }

            @Nullable
            @Override
            public Icon getIcon(boolean unused) {
                return icon;
            }
        };
    }

    @NotNull
    @Override
    public TreeElement[] getChildren() {
        return children.isEmpty() ? TreeElement.EMPTY_ARRAY : children.toArray(TreeElement.EMPTY_ARRAY);
    }

    @Override
    public void navigate(boolean requestFocus) {
        // 清单结构按文本行解析，不绑定 PSI 位置
    }

    @Override
    public boolean canNavigate() {
        return false;
    }

    @Override
    public boolean canNavigateToSource() {
        return false;
    }
}
