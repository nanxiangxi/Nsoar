package com.nsoar.ide.nir;

import com.intellij.lang.Language;

/**
 * NIR 文本语言标识。
 */
public final class NsoarNirLanguage extends Language {

    public static final NsoarNirLanguage INSTANCE = new NsoarNirLanguage();

    private NsoarNirLanguage() {
        super("Nsoar NIR");
    }
}
