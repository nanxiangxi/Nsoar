package com.nsoar.ide.module;

import com.intellij.lang.annotation.AnnotationHolder;
import com.intellij.lang.annotation.Annotator;
import com.intellij.lang.annotation.HighlightSeverity;
import com.intellij.openapi.util.TextRange;
import com.intellij.psi.PsiElement;
import com.intellij.psi.PsiFile;
import org.jetbrains.annotations.NotNull;

/**
 * {@code nsoar.mod} / {@code nsoar.lock} 格式检查，规则与编译器清单解析一致。
 */
public final class NsoarManifestAnnotator implements Annotator {

    @Override
    public void annotate(@NotNull PsiElement element, @NotNull AnnotationHolder holder) {
        if (!(element instanceof PsiFile)) {
            return;
        }
        PsiFile file = (PsiFile) element;
        String name = file.getName();
        if (!"nsoar.mod".equals(name) && !"nsoar.lock".equals(name)) {
            return;
        }
        CharSequence text = file.getViewProvider().getContents();
        for (NsoarManifestRules.Problem problem : NsoarManifestRules.validate(text.toString(), name)) {
            int start = Math.max(0, Math.min(problem.startOffset, text.length()));
            int end = Math.max(start, Math.min(problem.endOffset, text.length()));
            HighlightSeverity severity = problem.message.contains("缺少必需字段")
                    ? HighlightSeverity.ERROR
                    : HighlightSeverity.WARNING;
            if (start == end) {
                holder.newAnnotation(severity, problem.message).fileLevel().create();
            } else {
                holder.newAnnotation(severity, problem.message)
                        .range(TextRange.create(start, end))
                        .create();
            }
        }
    }
}
