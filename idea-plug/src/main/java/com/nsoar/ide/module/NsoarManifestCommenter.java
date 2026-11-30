package com.nsoar.ide.module;

import com.intellij.lang.Commenter;
import org.jetbrains.annotations.Nullable;

/**
 * 清单注释风格：{@code #} 与 {@code //} 都支持，行注释即可。
 */
public final class NsoarManifestCommenter implements Commenter {

    @Nullable
    @Override
    public String getLineCommentPrefix() {
        return "#";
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
