package com.nsoar.ide;

import com.intellij.lang.Commenter;
import org.jetbrains.annotations.Nullable;

/**
 * Nsoar 注释风格：{@code //} 行注释与 {@code /* *\/} 块注释（不支持嵌套）。
 */
public final class NsoarCommenter implements Commenter {

    @Nullable
    @Override
    public String getLineCommentPrefix() {
        return "//";
    }

    @Nullable
    @Override
    public String getBlockCommentPrefix() {
        return "/*";
    }

    @Nullable
    @Override
    public String getBlockCommentSuffix() {
        return "*/";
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
