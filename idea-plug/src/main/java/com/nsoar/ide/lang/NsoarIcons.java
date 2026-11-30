package com.nsoar.ide.lang;

import com.intellij.openapi.util.IconLoader;

import javax.swing.Icon;

/**
 * 插件图标。
 */
public final class NsoarIcons {

    public static final Icon FILE = IconLoader.getIcon("/icons/nsoar.svg", NsoarIcons.class);

    /** 模块清单 / 锁文件图标。 */
    public static final Icon MANIFEST = IconLoader.getIcon("/icons/nsoar-manifest.svg", NsoarIcons.class);

    /** NIR 中间表示文件图标。 */
    public static final Icon NIR = IconLoader.getIcon("/icons/nsoar-nir.svg", NsoarIcons.class);

    private NsoarIcons() {
    }
}
