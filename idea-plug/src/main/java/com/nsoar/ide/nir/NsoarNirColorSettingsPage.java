package com.nsoar.ide.nir;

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
 * 颜色设置页：Nsoar NIR。
 */
public final class NsoarNirColorSettingsPage implements ColorSettingsPage {

    private static final AttributesDescriptor[] DESCRIPTORS = {
            new AttributesDescriptor("指令助记符", NsoarNirSyntaxHighlighter.OPCODE),
            new AttributesDescriptor("类型", NsoarNirSyntaxHighlighter.TYPE),
            new AttributesDescriptor("虚拟寄存器", NsoarNirSyntaxHighlighter.REGISTER),
            new AttributesDescriptor("全局符号", NsoarNirSyntaxHighlighter.GLOBAL),
            new AttributesDescriptor("基本块标签", NsoarNirSyntaxHighlighter.LABEL),
            new AttributesDescriptor("数字", NsoarNirSyntaxHighlighter.NUMBER),
            new AttributesDescriptor("常量", NsoarNirSyntaxHighlighter.CONSTANT),
            new AttributesDescriptor("字符串", NsoarNirSyntaxHighlighter.STRING),
            new AttributesDescriptor("注释", NsoarNirSyntaxHighlighter.COMMENT),
            new AttributesDescriptor("标点", NsoarNirSyntaxHighlighter.PUNCTUATION),
            new AttributesDescriptor("标识符", NsoarNirSyntaxHighlighter.IDENTIFIER),
            new AttributesDescriptor("非法字符", NsoarNirSyntaxHighlighter.BAD),
    };

    @Nullable
    @Override
    public Icon getIcon() {
        return NsoarIcons.NIR;
    }

    @NotNull
    @Override
    public SyntaxHighlighter getHighlighter() {
        return new NsoarNirSyntaxHighlighter();
    }

    @NotNull
    @Override
    public String getDemoText() {
        return "; NIR 模块: demo\n"
                + "; 用户函数: 1, 全局变量: 1, 字符串: 1\n"
                + "\n"
                + "; === String Constants ===\n"
                + "; @.str.0 = \"hello\"\n"
                + "\n"
                + "; === Global Variables ===\n"
                + "@counter = global i64\n"
                + "\n"
                + "export define i64 @add(%a: i64, %b: i64) {\n"
                + "  bb0: ; entry\n"
                + "    %v1 = add %a, %b\n"
                + "    br label %bb1\n"
                + "  bb1:\n"
                + "    %v2 = icmp eq %v1, 0\n"
                + "    %v3 = call i64 @nsoar_int_to_string(i64 %v1)\n"
                + "    ret i64 %v1\n"
                + "}\n";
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
        return "Nsoar NIR";
    }
}
