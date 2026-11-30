package com.nsoar.ide.nir;

import com.intellij.lang.Language;
import com.intellij.openapi.fileTypes.LanguageFileType;
import org.jetbrains.annotations.NotNull;
import org.jetbrains.annotations.Nullable;

import javax.swing.Icon;

/**
 * Nsoar 中间表示（NIR）文本文件：{@code nir1.nir} / {@code nir2.nir} /
 * {@code nir3.nir} / {@code core.nir}，由 {@code nsoar build --log nir} 产出。
 */
public final class NsoarNirFileType extends LanguageFileType {

    public static final NsoarNirFileType INSTANCE = new NsoarNirFileType();

    private NsoarNirFileType() {
        super(NsoarNirLanguage.INSTANCE);
    }

    @NotNull
    @Override
    public String getName() {
        return "Nsoar NIR";
    }

    @NotNull
    @Override
    public String getDescription() {
        return "Nsoar 中间表示（--log nir 产物）";
    }

    @NotNull
    @Override
    public String getDefaultExtension() {
        return "nir";
    }

    @Nullable
    @Override
    public Icon getIcon() {
        return com.nsoar.ide.lang.NsoarIcons.NIR;
    }
}
