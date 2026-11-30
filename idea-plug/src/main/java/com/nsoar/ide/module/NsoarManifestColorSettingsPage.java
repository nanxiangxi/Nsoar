package com.nsoar.ide.module;

import com.intellij.openapi.editor.colors.TextAttributesKey;
import com.intellij.openapi.fileTypes.SyntaxHighlighter;
import com.intellij.openapi.options.colors.AttributesDescriptor;
import com.intellij.openapi.options.colors.ColorDescriptor;
import com.intellij.openapi.options.colors.ColorSettingsPage;
import com.nsoar.ide.lang.NsoarIcons;
import org.jetbrains.annotations.NotNull;
import org.jetbrains.annotations.Nullable;

import javax.swing.Icon;
import java.util.Map;

/**
 * 颜色设置页：Nsoar Manifest（nsoar.mod / nsoar.lock）。
 */
public final class NsoarManifestColorSettingsPage implements ColorSettingsPage {

    private static final AttributesDescriptor[] DESCRIPTORS = {
            new AttributesDescriptor("键名", NsoarManifestSyntaxHighlighter.KEY),
            new AttributesDescriptor("段名", NsoarManifestSyntaxHighlighter.SECTION),
            new AttributesDescriptor("字符串值", NsoarManifestSyntaxHighlighter.STRING),
            new AttributesDescriptor("裸值（[excludes]）", NsoarManifestSyntaxHighlighter.VALUE),
            new AttributesDescriptor("注释", NsoarManifestSyntaxHighlighter.COMMENT),
            new AttributesDescriptor("等号", NsoarManifestSyntaxHighlighter.OPERATOR),
            new AttributesDescriptor("方括号", NsoarManifestSyntaxHighlighter.BRACKET),
            new AttributesDescriptor("非法字符", NsoarManifestSyntaxHighlighter.BAD),
    };

    @Nullable
    @Override
    public Icon getIcon() {
        return NsoarIcons.MANIFEST;
    }

    @NotNull
    @Override
    public SyntaxHighlighter getHighlighter() {
        return new NsoarManifestSyntaxHighlighter();
    }

    @NotNull
    @Override
    public String getDemoText() {
        return "# nsoar.mod 示例\n"
                + "name = \"webapp\"\n"
                + "version = \"1.0.0\"\n"
                + "nsoar = \"1.0\"\n"
                + "\n"
                + "[dependencies]\n"
                + "\"github.com/user/pkg\" = \"^1.2.0\"\n"
                + "\"network/http\" = \"1.0\"\n"
                + "\n"
                + "[replacements]\n"
                + "\"old/module\" = \"new/module@v2.0.0\"\n"
                + "\n"
                + "[excludes]\n"
                + "\"testdata/**\"\n"
                + "\"*.tmp\"\n"
                + "\n"
                + "# nsoar.lock 示例\n"
                + "lock_version = 1\n"
                + "\n"
                + "[[packages]]\n"
                + "name = \"fmt\"\n"
                + "version = \"1.0.0\"\n"
                + "source = \"stdlib\"\n"
                + "checksum = \"sha256:0000000000000000000000000000000000000000000000000000000000000000\"\n";
    }

    @Nullable
    @Override
    public Map<String, TextAttributesKey> getAdditionalHighlightingTagToDescriptorMap() {
        return null;
    }

    @NotNull
    @Override
    public AttributesDescriptor[] getAttributeDescriptors() {
        return DESCRIPTORS;
    }

    @NotNull
    @Override
    public ColorDescriptor[] getColorDescriptors() {
        return ColorDescriptor.EMPTY_ARRAY;
    }

    @NotNull
    @Override
    public String getDisplayName() {
        return "Nsoar Manifest";
    }
}
