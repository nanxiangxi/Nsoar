package com.nsoar.ide.module;

import com.intellij.lang.Language;
import com.intellij.openapi.fileTypes.LanguageFileType;
import org.jetbrains.annotations.NotNull;
import org.jetbrains.annotations.Nullable;

import javax.swing.Icon;

/**
 * 模块清单与锁文件的文件类型。
 * <p>
 * {@code nsoar.mod} 与 {@code nsoar.lock} 共用一种文件类型，按文件名区分：
 * 两者都是「引号感知的 key = "value"」清单格式，与编译器
 * {@code src/module/modfile.go}、{@code lockfile.go} 的解析规则一致。
 */
public final class NsoarManifestFileType extends LanguageFileType {

    public static final NsoarManifestFileType INSTANCE = new NsoarManifestFileType();

    private NsoarManifestFileType() {
        super(NsoarManifestLanguage.INSTANCE);
    }

    @NotNull
    @Override
    public String getName() {
        return "Nsoar Manifest";
    }

    @NotNull
    @Override
    public String getDescription() {
        return "Nsoar 模块清单（nsoar.mod）与锁文件（nsoar.lock）";
    }

    @NotNull
    @Override
    public String getDefaultExtension() {
        return "mod";
    }

    @Nullable
    @Override
    public Icon getIcon() {
        return com.nsoar.ide.lang.NsoarIcons.MANIFEST;
    }

    /**
     * 语言实例（供 PSI 与语言扩展注册使用）。
     */
    @NotNull
    public static Language language() {
        return NsoarManifestLanguage.INSTANCE;
    }
}
