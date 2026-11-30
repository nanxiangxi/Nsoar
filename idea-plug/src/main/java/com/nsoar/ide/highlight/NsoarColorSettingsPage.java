package com.nsoar.ide.highlight;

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
 * 设置 → 编辑器 → 颜色方案 → Nsoar 页面。
 */
public final class NsoarColorSettingsPage implements ColorSettingsPage {

    private static final AttributesDescriptor[] DESCRIPTORS = {
            new AttributesDescriptor("关键字", NsoarSyntaxHighlighter.KEYWORD),
            new AttributesDescriptor("内置类型", NsoarSyntaxHighlighter.TYPE_KEYWORD),
            new AttributesDescriptor("布尔与 nil 字面量", NsoarSyntaxHighlighter.CONSTANT),
            new AttributesDescriptor("声明名（fn / struct / val …）", NsoarSyntaxHighlighter.DECLARATION),
            new AttributesDescriptor("类型名", NsoarSyntaxHighlighter.TYPE_NAME),
            new AttributesDescriptor("函数调用", NsoarSyntaxHighlighter.FUNCTION_CALL),
            new AttributesDescriptor("方法调用", NsoarSyntaxHighlighter.METHOD_CALL),
            new AttributesDescriptor("字段访问", NsoarSyntaxHighlighter.FIELD),
            new AttributesDescriptor("包名", NsoarSyntaxHighlighter.PACKAGE),
            new AttributesDescriptor("普通标识符（变量等）", NsoarSyntaxHighlighter.IDENTIFIER),
            new AttributesDescriptor("数字", NsoarSyntaxHighlighter.NUMBER),
            new AttributesDescriptor("字符串", NsoarSyntaxHighlighter.STRING),
            new AttributesDescriptor("字符字面量", NsoarSyntaxHighlighter.CHAR_LITERAL),
            new AttributesDescriptor("行注释", NsoarSyntaxHighlighter.LINE_COMMENT),
            new AttributesDescriptor("块注释", NsoarSyntaxHighlighter.BLOCK_COMMENT),
            new AttributesDescriptor("操作符", NsoarSyntaxHighlighter.OPERATION_SIGN),
            new AttributesDescriptor("错误处理操作符 //!>", NsoarSyntaxHighlighter.BANG_ARROW),
            new AttributesDescriptor("花括号", NsoarSyntaxHighlighter.BRACES),
            new AttributesDescriptor("方括号", NsoarSyntaxHighlighter.BRACKETS),
            new AttributesDescriptor("圆括号", NsoarSyntaxHighlighter.PARENTHESES),
            new AttributesDescriptor("逗号", NsoarSyntaxHighlighter.COMMA),
            new AttributesDescriptor("点号", NsoarSyntaxHighlighter.DOT),
            new AttributesDescriptor("冒号与双冒号", NsoarSyntaxHighlighter.COLON),
            new AttributesDescriptor("分号", NsoarSyntaxHighlighter.SEMICOLON),
            new AttributesDescriptor("非法字符", NsoarSyntaxHighlighter.BAD_CHARACTER),
    };

    @Nullable
    @Override
    public Icon getIcon() {
        return NsoarIcons.FILE;
    }

    @NotNull
    @Override
    public SyntaxHighlighter getHighlighter() {
        return new NsoarSyntaxHighlighter();
    }

    @NotNull
    @Override
    public String getDemoText() {
        return "// 示例：Nsoar 语法高亮\n"
                + "package main\n"
                + "\n"
                + "import (\n"
                + "    \"fmt\"\n"
                + "    \"strlib\"\n"
                + ")\n"
                + "\n"
                + "/* 块注释\n"
                + "   不支持嵌套 */\n"
                + "\n"
                + "val MaxRetries int = 3\n"
                + "val Pi float64 = 3.14159\n"
                + "val Hex := 0xFF\n"
                + "val Bin := 0b1010\n"
                + "val Enabled bool = true\n"
                + "val Nothing ptr<int>\n"
                + "\n"
                + "enum Color { Red, Green, Blue }\n"
                + "\n"
                + "struct Point\n"
                + "{\n"
                + "    x int\n"
                + "    y int\n"
                + "}\n"
                + "\n"
                + "impl Point\n"
                + "{\n"
                + "    fn New(x int, y int) : Point\n"
                + "    {\n"
                + "        r> Point { x: x, y: y }\n"
                + "    }\n"
                + "\n"
                + "    fn self sum() : int\n"
                + "    {\n"
                + "        r> self.x + self.y\n"
                + "    }\n"
                + "}\n"
                + "\n"
                + "fn fetch(name string) : int !DBError\n"
                + "{\n"
                + "    if name == \"\"\n"
                + "    {\n"
                + "        r> DBError::EmptyName\n"
                + "    }\n"
                + "    val value := risky(name) !> {\n"
                + "        r> 0\n"
                + "    }\n"
                + "    r> value\n"
                + "}\n"
                + "\n"
                + "fn main()\n"
                + "{\n"
                + "    val mut total := 0\n"
                + "    for val mut i := 0, i < 10, i = i + 1\n"
                + "    {\n"
                + "        total = total + i\n"
                + "    }\n"
                + "    val name := match Color.Red\n"
                + "    {\n"
                + "        Color.Red => \"red\"\n"
                + "        _ => \"other\"\n"
                + "    }\n"
                + "    scope\n"
                + "    {\n"
                + "        val t := spawn work()\n"
                + "        t.wait()!\n"
                + "    }\n"
                + "    fmt.Println(fmt.ToString(total))\n"
                + "    fmt.Println(name)\n"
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
        return "Nsoar";
    }
}
