package com.nsoar.ide.lang;

import com.intellij.openapi.fileTypes.LanguageFileType;
import org.jetbrains.annotations.NotNull;
import org.jetbrains.annotations.Nullable;

import javax.swing.Icon;

/**
 * {@code .nsr} 文件类型。图标与 Nsoar 语言绑定。
 */
public final class NsoarFileType extends LanguageFileType {

    public static final NsoarFileType INSTANCE = new NsoarFileType();

    private NsoarFileType() {
        super(NsoarLanguage.INSTANCE);
    }

    @NotNull
    @Override
    public String getName() {
        return "Nsoar";
    }

    @NotNull
    @Override
    public String getDescription() {
        return "Nsoar 源文件";
    }

    @NotNull
    @Override
    public String getDefaultExtension() {
        return "nsr";
    }

    @Nullable
    @Override
    public Icon getIcon() {
        return NsoarIcons.FILE;
    }
}
