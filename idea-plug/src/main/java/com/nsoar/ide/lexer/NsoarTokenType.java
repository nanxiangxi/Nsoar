package com.nsoar.ide.lexer;

import com.intellij.psi.tree.IElementType;
import com.nsoar.ide.lang.NsoarLanguage;
import org.jetbrains.annotations.NotNull;

/**
 * Nsoar 词法单元类型。
 * <p>
 * 词法规则以编译器 {@code src/lexer/lexer.go} 为准：
 * <ul>
 *   <li>{@code //} 行注释、{@code /* *\/} 块注释（不支持嵌套）</li>
 *   <li>字符串只用双引号；没有字符字面量</li>
 *   <li>数字支持 {@code 0x} / {@code 0b} / {@code 0o} 前缀与十进制小数</li>
 *   <li>{@code r>} / {@code y>} 是关键字级语法糖（作为两个字符整体高亮）</li>
 * </ul>
 */
public final class NsoarTokenType extends IElementType {

    public NsoarTokenType(@NotNull String debugName) {
        super(debugName, NsoarLanguage.INSTANCE);
    }

    @Override
    public String toString() {
        return "NsoarTokenType." + super.toString();
    }
}
