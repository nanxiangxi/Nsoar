package com.nsoar.ide.module;

import java.util.ArrayList;
import java.util.List;
import java.util.Locale;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

/**
 * {@code nsoar.mod} / {@code nsoar.lock} 的格式校验与解析。
 * <p>
 * 规则逐条对应编译器 {@code src/module/modfile.go}、{@code lockfile.go}、
 * {@code version.go} 与 {@code filter.go}。这里只做**纯文本**校验，不依赖 IDE，
 * 便于单元测试。
 */
public final class NsoarManifestRules {

    private NsoarManifestRules() {
    }

    /** 校验结果：一行（1 起）上的一条问题。 */
    public static final class Problem {
        public final int line;
        public final int startOffset;
        public final int endOffset;
        public final String message;

        public Problem(int line, int startOffset, int endOffset, String message) {
            this.line = line;
            this.startOffset = startOffset;
            this.endOffset = endOffset;
            this.message = message;
        }
    }

    /** 是否为锁文件（按文件名判断）。 */
    public static boolean isLockFile(String fileName) {
        return fileName != null && fileName.equals("nsoar.lock");
    }

    // ------------------------------------------------------------------ 入口

    /**
     * 校验清单文本。
     *
     * @param fileName 文件名（决定按 mod 还是 lock 规则校验）
     */
    public static List<Problem> validate(String text, String fileName) {
        List<Problem> problems = new ArrayList<>();
        boolean lock = isLockFile(fileName);

        String section = "";
        int packagesIndex = -1;
        int packagesCount = 0;
        boolean sawName = false;
        int sawNameLine = 0;
        boolean sawLockVersion = false;
        List<PackageInfo> packages = new ArrayList<>();
        List<String> duplicatePackageNames = new ArrayList<>();
        java.util.Set<String> seenPackageNames = new java.util.HashSet<>();

        String[] lines = text.split("\n", -1);
        int offset = 0;
        for (int i = 0; i < lines.length; i++) {
            String raw = lines[i];
            int lineStart = offset;
            offset += raw.length() + 1;
            int lineNo = i + 1;

            String line = stripComment(raw).trim();
            if (line.isEmpty()) {
                continue;
            }

            // ---- 表头 [[packages]] ----
            if (line.startsWith("[[")) {
                if (!line.endsWith("]]")) {
                    problems.add(new Problem(lineNo, lineStart, lineStart + raw.length(),
                            "非法的表头 '" + line + "'（缺少 ']]'）"));
                    continue;
                }
                String name = line.substring(2, line.length() - 2).trim();
                if (lock) {
                    if (!"packages".equals(name)) {
                        problems.add(new Problem(lineNo, lineStart, lineStart + raw.length(),
                                "未知的表 [[" + name + "]]（只允许 [[packages]]）"));
                        section = "";
                        packagesIndex = -1;
                        continue;
                    }
                    packagesIndex = packagesCount++;
                    packages.add(new PackageInfo(lineNo, lineStart, raw.length()));
                    section = "packages";
                } else {
                    problems.add(new Problem(lineNo, lineStart, lineStart + raw.length(),
                            "nsoar.mod 不支持表头 [[" + name + "]]（[[packages]] 只用于 nsoar.lock）"));
                }
                continue;
            }

            // ---- 段头 [dependencies] 等 ----
            if (line.startsWith("[")) {
                if (!line.endsWith("]")) {
                    problems.add(new Problem(lineNo, lineStart, lineStart + raw.length(),
                            "非法的段标题 '" + line + "'（缺少 ']'）"));
                    continue;
                }
                String name = line.substring(1, line.length() - 1).trim();
                if (lock) {
                    problems.add(new Problem(lineNo, lineStart, lineStart + raw.length(),
                            "nsoar.lock 不支持段 [" + name + "]"));
                    section = "";
                    continue;
                }
                if (!"dependencies".equals(name) && !"replacements".equals(name)
                        && !"excludes".equals(name)) {
                    problems.add(new Problem(lineNo, lineStart, lineStart + raw.length(),
                            "未知的段 [" + name + "]（可用：dependencies、replacements、excludes）"));
                    section = "";
                    continue;
                }
                section = name;
                packagesIndex = -1;
                continue;
            }

            // ---- [excludes] 段：每行一个裸模式 ----
            if (!lock && "excludes".equals(section)) {
                if (line.contains("=")) {
                    problems.add(new Problem(lineNo, lineStart, lineStart + raw.length(),
                            "[excludes] 段每行一个模式，不支持 key = value"));
                    continue;
                }
                String pattern = unquote(line);
                if (pattern.isEmpty()) {
                    problems.add(new Problem(lineNo, lineStart, lineStart + raw.length(), "空的排除模式"));
                    continue;
                }
                String patternError = validateExcludePattern(pattern);
                if (patternError != null) {
                    problems.add(new Problem(lineNo, lineStart, lineStart + raw.length(), patternError));
                }
                continue;
            }

            // ---- key = value ----
            KeyValue kv = splitKeyValue(line);
            if (kv == null) {
                problems.add(new Problem(lineNo, lineStart, lineStart + raw.length(),
                        "无法解析的行 '" + line + "'（期望 key = \"value\"）"));
                continue;
            }
            if (kv.key.isEmpty()) {
                problems.add(new Problem(lineNo, lineStart, lineStart + raw.length(), "空的键名"));
                continue;
            }

            if (lock) {
                if (section.isEmpty()) {
                    if ("lock_version".equals(kv.key)) {
                        if (sawLockVersion) {
                            problems.add(new Problem(lineNo, lineStart, lineStart + raw.length(),
                                    "重复的字段 'lock_version'"));
                        }
                        sawLockVersion = true;
                        if (!isInteger(kv.value)) {
                            problems.add(new Problem(lineNo, lineStart, lineStart + raw.length(),
                                    "非法 lock_version '" + kv.value + "'"));
                        } else if (!"1".equals(kv.value.trim())) {
                            problems.add(new Problem(lineNo, lineStart, lineStart + raw.length(),
                                    "不支持的 lock_version " + kv.value.trim() + "（当前支持 1）"));
                        }
                    } else {
                        problems.add(new Problem(lineNo, lineStart, lineStart + raw.length(),
                                "未知的顶层字段 '" + kv.key + "'（只允许 lock_version）"));
                    }
                    continue;
                }
                if (packagesIndex < 0) {
                    problems.add(new Problem(lineNo, lineStart, lineStart + raw.length(),
                            "字段 '" + kv.key + "' 不在 [[packages]] 内"));
                    continue;
                }
                validatePackageField(problems, lineNo, lineStart, raw, kv);
                if (packagesIndex < packages.size()) {
                    PackageInfo info = packages.get(packagesIndex);
                    if ("name".equals(kv.key)) {
                        info.name = kv.value.trim();
                        info.nameLine = lineNo;
                        info.nameStart = lineStart;
                        info.nameLength = raw.length();
                        if (!info.name.isEmpty() && !seenPackageNames.add(info.name)) {
                            duplicatePackageNames.add(info.name);
                        }
                    } else if ("version".equals(kv.key)) {
                        info.hasVersion = !kv.value.trim().isEmpty();
                    }
                }
                continue;
            }

            // ---- nsoar.mod ----
            if (section.isEmpty()) {
                if ("name".equals(kv.key)) {
                    if (sawName) {
                        problems.add(new Problem(lineNo, lineStart, lineStart + raw.length(),
                                "重复的字段 'name'（首次出现在第 " + sawNameLine + " 行）"));
                    }
                    sawName = true;
                    sawNameLine = lineNo;
                    String err = validateModuleName(kv.value);
                    if (err != null) {
                        problems.add(new Problem(lineNo, lineStart, lineStart + raw.length(), err));
                    }
                } else if ("version".equals(kv.key)) {
                    if (parseVersion(kv.value) == null) {
                        problems.add(new Problem(lineNo, lineStart, lineStart + raw.length(),
                                "非法 version '" + kv.value + "'"));
                    }
                } else if ("nsoar".equals(kv.key)) {
                    if (parseVersion(kv.value) == null) {
                        problems.add(new Problem(lineNo, lineStart, lineStart + raw.length(),
                                "非法的 nsoar 版本 '" + kv.value + "'"));
                    }
                } else {
                    problems.add(new Problem(lineNo, lineStart, lineStart + raw.length(),
                            "未知的顶层字段 '" + kv.key + "'（只允许 name、version、nsoar）"));
                }
            } else if ("dependencies".equals(section)) {
                String err = validateImportPath(kv.key);
                if (err != null) {
                    problems.add(new Problem(lineNo, lineStart, lineStart + raw.length(),
                            "依赖 '" + kv.key + "': " + err));
                }
                if (kv.value.trim().isEmpty()) {
                    problems.add(new Problem(lineNo, lineStart, lineStart + raw.length(),
                            "依赖 '" + kv.key + "' 缺少版本约束"));
                } else if (!isValidConstraint(kv.value)) {
                    problems.add(new Problem(lineNo, lineStart, lineStart + raw.length(),
                            "非法版本约束 '" + kv.value + "'（支持 1.2.3、^1.2、~1.2、latest）"));
                }
            } else if ("replacements".equals(section)) {
                String err = validateImportPath(kv.key);
                if (err != null) {
                    problems.add(new Problem(lineNo, lineStart, lineStart + raw.length(),
                            "替换 '" + kv.key + "': " + err));
                }
                String target = kv.value.trim();
                if (target.isEmpty()) {
                    problems.add(new Problem(lineNo, lineStart, lineStart + raw.length(),
                            "替换目标不能为空"));
                    continue;
                }
                int at = target.lastIndexOf('@');
                String targetPath = at >= 0 ? target.substring(0, at).trim() : target;
                String targetVersion = at >= 0 ? target.substring(at + 1).trim() : "";
                if (at >= 0 && targetVersion.isEmpty()) {
                    problems.add(new Problem(lineNo, lineStart, lineStart + raw.length(),
                            "替换目标 '" + target + "' 缺少版本"));
                }
                String pathErr = validateImportPath(targetPath);
                if (pathErr != null) {
                    problems.add(new Problem(lineNo, lineStart, lineStart + raw.length(),
                            "替换 '" + kv.key + "' 的目标 '" + targetPath + "': " + pathErr));
                }
                if (!targetVersion.isEmpty() && parseVersion(targetVersion) == null) {
                    problems.add(new Problem(lineNo, lineStart, lineStart + raw.length(),
                            "替换 '" + kv.key + "': 非法版本 '" + targetVersion + "'"));
                }
            }
        }

        // ---- 结构校验 ----
        if (!lock && !sawName) {
            problems.add(new Problem(1, 0, 0, "缺少必需字段 name"));
        }
        // lock_version 在编译器里缺省为 1（不报错），这里只提示缺失的 name/version。
        for (int i = 0; i < packages.size(); i++) {
            PackageInfo info = packages.get(i);
            if (info.name == null || info.name.isEmpty()) {
                problems.add(new Problem(info.headerLine, info.headerStart,
                        info.headerStart + info.headerLength,
                        "第 " + (i + 1) + " 个 [[packages]] 缺少 name"));
            } else if (!info.hasVersion) {
                int start = info.nameLine > 0 ? info.nameStart : info.headerStart;
                int length = info.nameLine > 0 ? info.nameLength : info.headerLength;
                problems.add(new Problem(info.nameLine > 0 ? info.nameLine : info.headerLine,
                        start, start + length,
                        "锁定的包 '" + info.name + "' 缺少 version"));
            }
        }
        for (String dup : duplicatePackageNames) {
            PackageInfo info = null;
            for (PackageInfo candidate : packages) {
                if (dup.equals(candidate.name)) {
                    info = candidate;
                }
            }
            int start = info != null ? info.nameStart : 0;
            int length = info != null ? info.nameLength : 0;
            problems.add(new Problem(info != null ? info.nameLine : 1, start, start + length,
                    "锁定的包 '" + dup + "' 重复出现"));
        }
        return problems;
    }

    /** 一个 [[packages]] 表的位置与字段状态。 */
    private static final class PackageInfo {
        final int headerLine;
        final int headerStart;
        final int headerLength;
        String name;
        int nameLine;
        int nameStart;
        int nameLength;
        boolean hasVersion;

        PackageInfo(int headerLine, int headerStart, int headerLength) {
            this.headerLine = headerLine;
            this.headerStart = headerStart;
            this.headerLength = headerLength;
        }
    }

    private static void validatePackageField(List<Problem> problems, int lineNo, int lineStart,
                                             String raw, KeyValue kv) {
        String key = kv.key;
        if (!"name".equals(key) && !"version".equals(key)
                && !"source".equals(key) && !"checksum".equals(key)) {
            problems.add(new Problem(lineNo, lineStart, lineStart + raw.length(),
                    "[[packages]] 中的未知字段 '" + key + "'"));
            return;
        }
        if ("source".equals(key)) {
            String value = kv.value.trim();
            if (!value.isEmpty() && !"stdlib".equals(value) && !"local".equals(value)
                    && !"registry".equals(value)) {
                problems.add(new Problem(lineNo, lineStart, lineStart + raw.length(),
                        "source '" + value + "' 非法（允许 stdlib、local、registry）"));
            }
        } else if ("checksum".equals(key)) {
            String value = kv.value.trim();
            if (!value.isEmpty() && !value.startsWith("sha256:")) {
                problems.add(new Problem(lineNo, lineStart, lineStart + raw.length(),
                        "checksum 应以 'sha256:' 开头"));
            }
        } else if ("version".equals(key)) {
            if (parseVersion(kv.value) == null) {
                problems.add(new Problem(lineNo, lineStart, lineStart + raw.length(),
                        "非法 version '" + kv.value + "'"));
            }
        }
    }

    // ------------------------------------------------------------------ 解析工具

    /** 去注释：引号外的 {@code #} 或 {@code //} 截断（与 stripModComment 一致）。 */
    public static String stripComment(String line) {
        boolean inQuote = false;
        for (int i = 0; i < line.length(); i++) {
            char c = line.charAt(i);
            if (c == '\\' && inQuote) {
                i++;
                continue;
            }
            if (c == '"') {
                inQuote = !inQuote;
                continue;
            }
            if (inQuote) {
                continue;
            }
            if (c == '#') {
                return line.substring(0, i);
            }
            if (c == '/' && i + 1 < line.length() && line.charAt(i + 1) == '/') {
                return line.substring(0, i);
            }
        }
        return line;
    }

    /** 引号感知地按第一个 {@code =} 切分；没有等号返回 null。 */
    public static KeyValue splitKeyValue(String line) {
        boolean inQuote = false;
        int eq = -1;
        for (int i = 0; i < line.length(); i++) {
            char c = line.charAt(i);
            if (c == '\\' && inQuote) {
                i++;
                continue;
            }
            if (c == '"') {
                inQuote = !inQuote;
                continue;
            }
            if (c == '=' && !inQuote) {
                eq = i;
                break;
            }
        }
        if (eq < 0) {
            return null;
        }
        return new KeyValue(unquote(line.substring(0, eq).trim()),
                unquote(line.substring(eq + 1).trim()));
    }

    /** 去掉包裹引号并还原 {@code \n \t \\ \"} 转义。 */
    public static String unquote(String s) {
        s = s.trim();
        if (s.length() < 2 || s.charAt(0) != '"' || s.charAt(s.length() - 1) != '"') {
            return s;
        }
        String inner = s.substring(1, s.length() - 1);
        if (inner.indexOf('\\') < 0) {
            return inner;
        }
        StringBuilder sb = new StringBuilder();
        for (int i = 0; i < inner.length(); i++) {
            char c = inner.charAt(i);
            if (c == '\\' && i + 1 < inner.length()) {
                char next = inner.charAt(i + 1);
                switch (next) {
                    case 'n':
                        sb.append('\n');
                        break;
                    case 't':
                        sb.append('\t');
                        break;
                    case '\\':
                        sb.append('\\');
                        break;
                    case '"':
                        sb.append('"');
                        break;
                    default:
                        sb.append(next);
                        break;
                }
                i++;
                continue;
            }
            sb.append(c);
        }
        return sb.toString();
    }

    /** 模块名：非空、无路径分隔符/空白、仅字母数字 _ - .、以字母或 _ 开头、全小写。 */
    public static String validateModuleName(String name) {
        name = name.trim();
        if (name.isEmpty()) {
            return "模块名不能为空";
        }
        if (".".equals(name) || "..".equals(name)) {
            return "非法模块名 '" + name + "'";
        }
        for (int i = 0; i < name.length(); i++) {
            char c = name.charAt(i);
            if (c == '/' || c == '\\' || Character.isWhitespace(c)) {
                return "非法模块名 '" + name + "'（不能包含路径分隔符或空白）";
            }
            boolean ok = c == '_' || c == '-' || c == '.'
                    || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9');
            if (!ok) {
                return "非法模块名 '" + name + "'（仅允许字母、数字、'_'、'-'、'.'）";
            }
        }
        char first = name.charAt(0);
        if (!((first >= 'a' && first <= 'z') || (first >= 'A' && first <= 'Z') || first == '_')) {
            return "非法模块名 '" + name + "'（必须以字母或 '_' 开头）";
        }
        if (!name.equals(name.toLowerCase(Locale.ROOT))) {
            return "模块名 '" + name + "' 必须全小写";
        }
        return null;
    }

    /** 排除模式：非空、不以 / 开头、无反斜杠、不含 .. 段（与 ValidateExcludePattern 一致）。 */
    public static String validateExcludePattern(String pattern) {
        if (pattern == null || pattern.trim().isEmpty()) {
            return "空的排除模式";
        }
        if (pattern.startsWith("/") || pattern.startsWith("\\")) {
            return "排除模式 '" + pattern + "' 不能以 '/' 开头（相对于项目根）";
        }
        if (pattern.indexOf('\\') >= 0) {
            return "排除模式 '" + pattern + "' 不能包含反斜杠（请使用 '/'）";
        }
        for (String seg : pattern.split("/", -1)) {
            if ("..".equals(seg)) {
                return "排除模式 '" + pattern + "' 不能包含 '..'";
            }
        }
        return null;
    }

    /** 导入路径：非空、不以 / 开头、无反斜杠、非相对、无空白、无连续 /、无空段。 */
    public static String validateImportPath(String path) {
        if (path == null || path.isEmpty()) {
            return "导入路径不能为空";
        }
        if (path.startsWith("/") || path.startsWith("\\")) {
            return "导入路径不能以 '/' 开头";
        }
        if (path.indexOf('\\') >= 0) {
            return "导入路径不能包含反斜杠（请使用 '/'）";
        }
        if (path.startsWith(".")) {
            return "禁止相对路径导入 '" + path + "'";
        }
        for (int i = 0; i < path.length(); i++) {
            if (Character.isWhitespace(path.charAt(i))) {
                return "导入路径不能包含空白";
            }
        }
        if (path.contains("//")) {
            return "导入路径不能包含连续的 '/'";
        }
        for (String seg : path.split("/", -1)) {
            if (seg.isEmpty()) {
                return "导入路径不能包含空段";
            }
            if (".".equals(seg) || "..".equals(seg)) {
                return "禁止相对路径导入 '" + path + "'";
            }
        }
        return null;
    }

    // ------------------------------------------------------------------ 版本

    /** 解析版本号；非法返回 null。允许前缀 v 与 -pre 后缀，最多三段。 */
    public static int[] parseVersion(String s) {
        if (s == null) {
            return null;
        }
        s = s.trim();
        if (s.startsWith("v")) {
            s = s.substring(1);
        }
        if (s.isEmpty()) {
            return null;
        }
        int dash = s.indexOf('-');
        if (dash >= 0) {
            s = s.substring(0, dash);
        }
        String[] parts = s.split("\\.", -1);
        if (parts.length > 3) {
            return null;
        }
        int[] nums = new int[3];
        for (int i = 0; i < parts.length; i++) {
            if (parts[i].isEmpty()) {
                return null;
            }
            try {
                int n = Integer.parseInt(parts[i]);
                if (n < 0) {
                    return null;
                }
                nums[i] = n;
            } catch (NumberFormatException e) {
                return null;
            }
        }
        return nums;
    }

    private static final Pattern CONSTRAINT = Pattern.compile("^[\\^~]?v?\\d+(\\.\\d+){0,2}(-[0-9A-Za-z.\\-]+)?$");

    /** 版本约束：1.2.3 / ^1.2 / ~1.2 / latest。 */
    public static boolean isValidConstraint(String s) {
        s = s.trim();
        if ("latest".equals(s)) {
            return true;
        }
        if (!CONSTRAINT.matcher(s).matches()) {
            return false;
        }
        return parseVersion(s.replaceFirst("^[\\^~]", "")) != null;
    }

    private static boolean isInteger(String s) {
        if (s == null || s.trim().isEmpty()) {
            return false;
        }
        try {
            Integer.parseInt(s.trim());
            return true;
        } catch (NumberFormatException e) {
            return false;
        }
    }

    // ------------------------------------------------------------------ //build: 表达式

    /** 已知平台标识（与 filter.go 的 isKnownTargetIdent 一致）。 */
    private static final java.util.Set<String> KNOWN_TARGETS = new java.util.HashSet<>(java.util.Arrays.asList(
            "linux", "windows", "darwin", "freebsd", "openbsd", "netbsd",
            "amd64", "arm64", "386", "arm",
            "unix", "macos", "osx", "x64", "x86_64", "aarch64"));

    /**
     * 校验 {@code //build:} 条件表达式：
     * 文法 {@code or := and ('||' and)*}、{@code and := unary ('&&' unary)*}、
     * {@code unary := '!' unary | '(' or ')' | ident}。
     *
     * @return 错误信息；合法返回 null
     */
    public static String validateBuildExpr(String expr) {
        if (expr == null || expr.trim().isEmpty()) {
            return "空的 //build: 标记";
        }
        BuildExprParser parser = new BuildExprParser(expr);
        try {
            parser.parseOr();
            parser.skipSpace();
            if (parser.pos != expr.length()) {
                return "//build: 表达式在位置 " + (parser.pos + 1) + " 处有多余内容 '" + expr.substring(parser.pos) + "'";
            }
            return null;
        } catch (BuildExprException e) {
            return e.getMessage();
        }
    }

    private static final class BuildExprException extends RuntimeException {
        BuildExprException(String message) {
            super(message);
        }
    }

    private static final class BuildExprParser {
        private final String src;
        private int pos;

        BuildExprParser(String src) {
            this.src = src;
        }

        void skipSpace() {
            while (pos < src.length() && (src.charAt(pos) == ' ' || src.charAt(pos) == '\t')) {
                pos++;
            }
        }

        void parseOr() {
            parseAnd();
            while (true) {
                skipSpace();
                if (!src.startsWith("||", pos)) {
                    return;
                }
                pos += 2;
                parseAnd();
            }
        }

        private void parseAnd() {
            parseUnary();
            while (true) {
                skipSpace();
                if (!src.startsWith("&&", pos)) {
                    return;
                }
                pos += 2;
                parseUnary();
            }
        }

        private void parseUnary() {
            skipSpace();
            if (pos >= src.length()) {
                throw new BuildExprException("//build: 表达式意外结束");
            }
            char c = src.charAt(pos);
            if (c == '!') {
                pos++;
                parseUnary();
                return;
            }
            if (c == '(') {
                pos++;
                parseOr();
                skipSpace();
                if (pos >= src.length() || src.charAt(pos) != ')') {
                    throw new BuildExprException("//build: 表达式缺少 ')'");
                }
                pos++;
                return;
            }
            int start = pos;
            while (pos < src.length()) {
                char ch = src.charAt(pos);
                if (Character.isLetterOrDigit(ch) || ch == '_') {
                    pos++;
                } else {
                    break;
                }
            }
            if (start == pos) {
                throw new BuildExprException("//build: 表达式在位置 " + (pos + 1) + " 处有非法字符 '" + c + "'");
            }
            String ident = src.substring(start, pos);
            if (!ident.equals(ident.toLowerCase(Locale.ROOT))) {
                throw new BuildExprException("//build: 未知的平台标识 '" + ident + "'（应使用小写）");
            }
            if (!KNOWN_TARGETS.contains(ident)) {
                throw new BuildExprException("//build: 未知的平台标识 '" + ident + "'");
            }
        }
    }

    /** 读取文件头（package 之前）的全部 {@code //build:} 标记。 */
    public static List<String> fileBuildTags(String text) {
        List<String> tags = new ArrayList<>();
        for (String raw : text.split("\n", -1)) {
            String line = raw.trim();
            if (line.startsWith("package ") || line.equals("package") || line.startsWith("package\t")) {
                break;
            }
            if (line.startsWith("//build:")) {
                tags.add(line.substring("//build:".length()).trim());
            }
        }
        return tags;
    }

    /** 键值对。 */
    public static final class KeyValue {
        public final String key;
        public final String value;

        public KeyValue(String key, String value) {
            this.key = key;
            this.value = value;
        }
    }
}
