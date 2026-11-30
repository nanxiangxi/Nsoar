package com.nsoar.ide.structure;

import com.intellij.icons.AllIcons;
import com.intellij.navigation.ItemPresentation;
import com.intellij.openapi.util.TextRange;
import com.intellij.pom.Navigatable;
import com.intellij.psi.PsiElement;
import com.nsoar.ide.lang.NsoarIcons;
import org.jetbrains.annotations.NotNull;
import org.jetbrains.annotations.Nullable;

import javax.swing.Icon;
import java.util.ArrayList;
import java.util.List;

/**
 * 结构视图节点：一个声明（名称 + 类型标签 + 定位偏移）。
 */
public final class NsoarStructureTreeElement implements com.intellij.ide.structureView.StructureViewTreeElement {

    public enum Kind {
        FILE("文件", NsoarIcons.FILE),
        PACKAGE("package", AllIcons.Nodes.Package),
        IMPORT("import", AllIcons.Nodes.Include),
        FUNCTION("fn", AllIcons.Nodes.Function),
        METHOD("method", AllIcons.Nodes.Method),
        MUT_METHOD("method mut", AllIcons.Nodes.Method),
        ASSOCIATED_FUNCTION("fn (impl)", AllIcons.Nodes.Function),
        STRUCT("struct", AllIcons.Nodes.Class),
        ENUM("enum", AllIcons.Nodes.Enum),
        INTERFACE("interface", AllIcons.Nodes.Interface),
        TYPE_ALIAS("type", AllIcons.Nodes.Type),
        IMPL("impl", AllIcons.Nodes.AbstractClass),
        VALUE("val", AllIcons.Nodes.Variable),
        THREAD_LOCAL("thread_local", AllIcons.Nodes.Variable);

        private final String label;
        private final Icon icon;

        Kind(String label, Icon icon) {
            this.label = label;
            this.icon = icon;
        }

        public String getLabel() {
            return label;
        }

        public Icon getIcon() {
            return icon;
        }
    }

    private final String name;
    private final Kind kind;
    private final PsiElement element;
    private final int startOffset;
    private final int endOffset;
    private final List<NsoarStructureTreeElement> children = new ArrayList<>();

    public NsoarStructureTreeElement(@NotNull String name,
                                     @NotNull Kind kind,
                                     @Nullable PsiElement element,
                                     int startOffset,
                                     int endOffset) {
        this.name = name;
        this.kind = kind;
        this.element = element;
        this.startOffset = startOffset;
        this.endOffset = endOffset;
    }

    public static NsoarStructureTreeElement leaf(@NotNull String name,
                                                 @NotNull Kind kind,
                                                 @Nullable PsiElement element,
                                                 int startOffset) {
        return new NsoarStructureTreeElement(name, kind, element, startOffset, startOffset);
    }

    /** 可变的子节点列表，供 {@link NsoarStructureScanner} 填充 impl 方法。 */
    public List<NsoarStructureTreeElement> getMutableChildren() {
        return children;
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
                return kind.getLabel();
            }

            @Nullable
            @Override
            public Icon getIcon(boolean unused) {
                return kind.getIcon();
            }
        };
    }

    @NotNull
    @Override
    public com.intellij.ide.util.treeView.smartTree.TreeElement[] getChildren() {
        return children.isEmpty()
                ? com.intellij.ide.util.treeView.smartTree.TreeElement.EMPTY_ARRAY
                : children.toArray(com.intellij.ide.util.treeView.smartTree.TreeElement.EMPTY_ARRAY);
    }

    public TextRange getTextRange() {
        return new TextRange(startOffset, endOffset);
    }

    @Override
    public void navigate(boolean requestFocus) {
        if (element instanceof Navigatable && element.isValid()) {
            ((Navigatable) element).navigate(requestFocus);
        }
    }

    @Override
    public boolean canNavigate() {
        return element instanceof Navigatable && element.isValid();
    }

    @Override
    public boolean canNavigateToSource() {
        return canNavigate();
    }

    @Override
    public String toString() {
        return name;
    }
}
