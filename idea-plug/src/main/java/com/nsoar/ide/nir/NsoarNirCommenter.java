package com.nsoar.ide.nir;

import com.intellij.lang.Commenter;
import org.jetbrains.annotations.Nullable;

/**
 * NIR 注释：{@code ;} 行注释（与 printer.go 一致）。
 */
public final class NsoarNirCommenter implements Commenter {

    @Nullable
    @Override
    public String getLineCommentPrefix() {
        return ";";
    }

    @Nullable
    @Override
    public String getBlockCommentPrefix() {
        return null;
    }

    @Nullable
    @Override
    public String getBlockCommentSuffix() {
        return null;
    }

    @Nullable
    @Override
    public String getCommentedBlockCommentPrefix() {
        return null;
    }

    @Nullable
    @Override
    public String getCommentedBlockCommentSuffix() {
        return null;
    }
}
