package com.nsoar.ide;

import com.nsoar.ide.lexer.NsoarLexer;
import com.nsoar.ide.lexer.NsoarTokenTypes;
import com.nsoar.ide.lexer.NsoarTokenType;
import org.junit.jupiter.api.Test;

import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.Paths;
import java.util.ArrayList;
import java.util.List;
import java.util.stream.Stream;

import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertTrue;

/**
 * 用仓库里的真实 Nsoar 源码做词法回归：每个 token 都必须被分类，
 * 且不允许出现非法字符（除非源码本身就有）。
 * <p>
 * 通过 {@code -Dnsoar.samples=...} 指定样例目录；默认尝试 {@code ../examples}。
 */
class NsoarSampleCorpusTest {

    @Test
    void lexesRealSourcesWithoutIllegalTokens() throws IOException {
        Path root = resolveSampleRoot();
        if (root == null) {
            return;
        }

        List<String> problems = new ArrayList<>();
        int fileCount = 0;
        try (Stream<Path> paths = Files.walk(root)) {
            List<Path> files = paths
                    .filter(p -> p.toString().endsWith(".nsr"))
                    .limit(300)
                    .toList();
            for (Path file : files) {
                fileCount++;
                String text = Files.readString(file, StandardCharsets.UTF_8);
                NsoarLexer lexer = new NsoarLexer();
                lexer.start(text);
                int covered = 0;
                while (lexer.getTokenType() != null) {
                    assertNotNull(lexer.getTokenType());
                    if (lexer.getTokenType() == NsoarTokenTypes.BAD_CHARACTER) {
                        problems.add(file + ": 非法字符 '" + lexer.getTokenText() + "' @" + lexer.getTokenStart());
                    }
                    covered += lexer.getTokenText().length();
                    lexer.advance();
                }
                if (covered != text.length()) {
                    problems.add(file + ": token 未覆盖完整文件 (" + covered + "/" + text.length() + ")");
                }
            }
        }

        assertTrue(fileCount > 0, "未找到 .nsr 样例文件: " + root);
        assertTrue(problems.isEmpty(), String.join("\n", problems));
    }

    private static Path resolveSampleRoot() {
        String configured = System.getProperty("nsoar.samples");
        if (configured != null && !configured.isBlank()) {
            Path path = Paths.get(configured);
            return Files.isDirectory(path) ? path : null;
        }
        Path[] candidates = {
                Paths.get("..", "examples"),
                Paths.get("..", "..", "examples"),
        };
        for (Path candidate : candidates) {
            if (Files.isDirectory(candidate)) {
                return candidate.toAbsolutePath().normalize();
            }
        }
        return null;
    }
}
