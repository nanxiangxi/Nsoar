package com.nsoar.ide.nir;

import com.intellij.psi.tree.IElementType;
import org.jetbrains.annotations.NotNull;

/**
 * NIR 词法单元类型。
 */
public final class NsoarNirTokenType extends IElementType {

    public NsoarNirTokenType(@NotNull String debugName) {
        super(debugName, NsoarNirLanguage.INSTANCE);
    }

    @Override
    public String toString() {
        return "NsoarNirTokenType." + super.toString();
    }
}
