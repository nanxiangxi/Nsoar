package com.nsoar.ide.module;

import com.intellij.lang.Language;

/**
 * {@code nsoar.mod} / {@code nsoar.lock} 的语言标识。
 */
public final class NsoarManifestLanguage extends Language {

    public static final NsoarManifestLanguage INSTANCE = new NsoarManifestLanguage();

    private NsoarManifestLanguage() {
        super("Nsoar Manifest");
    }
}
