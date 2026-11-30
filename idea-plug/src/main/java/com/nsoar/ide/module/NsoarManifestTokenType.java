package com.nsoar.ide.module;

import com.intellij.psi.tree.IElementType;
import org.jetbrains.annotations.NotNull;

/**
 * 清单词法单元类型。
 */
public final class NsoarManifestTokenType extends IElementType {

    public NsoarManifestTokenType(@NotNull String debugName) {
        super(debugName, NsoarManifestLanguage.INSTANCE);
    }

    @Override
    public String toString() {
        return "NsoarManifestTokenType." + super.toString();
    }
}
