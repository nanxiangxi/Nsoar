package com.nsoar.ide.lang;

import com.intellij.lang.Language;

/**
 * Nsoar 语言（文件扩展名 {@code .nsr}）。
 */
public final class NsoarLanguage extends Language {

    public static final NsoarLanguage INSTANCE = new NsoarLanguage();

    private NsoarLanguage() {
        super("Nsoar");
    }
}
