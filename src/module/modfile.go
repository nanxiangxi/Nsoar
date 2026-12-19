package module

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// ============================================================================
// nsoar.mod 解析器 — 记录开发者意图（模块名、版本、依赖声明）
//
// 格式（docs/语言设计/package/README.md §6.1）：
//
//	name = "myproject"
//	version = "1.0.0"
//	nsoar = "1.0"
//
//	[dependencies]
//	"fmt" = "1.0"
//	"network/http" = "^1.2.0"
//
//	[replacements]
//	"old/module" = "new/module@v2.0.0"
//
//	[excludes]
//	"testdata/**"
//
// 解析是引号感知的：引号内的 '#'、'//'、'='、'[' 不参与结构判定。
// 解析不会因单个错误放弃整份文件；诊断以行号给出，由调用方决定如何呈现。
// ============================================================================

// ModDiagnostic 清单文件诊断（行号从 1 开始；0 表示整份文件级别）
type ModDiagnostic struct {
	Line    int
	Message string
}

func (d ModDiagnostic) String() string {
	if d.Line > 0 {
		return fmt.Sprintf("第 %d 行: %s", d.Line, d.Message)
	}
	if d.Line < 0 {
		return "警告: " + d.Message
	}
	return d.Message
}

// IsWarning 信息级诊断（负行号约定）：不得阻断构建/命令。
func (d ModDiagnostic) IsWarning() bool { return d.Line < 0 }

// ModFile nsoar.mod 文件结构
type ModFile struct {
	Name         string            // 模块名（如 "myproject"）
	Version      string            // 模块版本
	Nsoar        string            // Nsoar 版本要求
	Dependencies map[string]string // 依赖声明（包名 → 版本约束）
	Replacements map[string]string // 替换声明（包名 → 目标[@版本]）
	Excludes     []string          // 排除模式
	// LinkLibs [link] libs = [...]：extern fn 需要链接的 C 库（→ -l<name>）。
	// 绑定包声明 `[link] libs = ["sqlite3"]` 后，用户不用手写 --link-lib。
	LinkLibs []string

	Path string // 清单文件路径（解析后填充；仅用于诊断）
}

// NewModFile 返回带初始化 map 的空清单
func NewModFile() *ModFile {
	return &ModFile{
		Dependencies: make(map[string]string),
		Replacements: make(map[string]string),
	}
}

// ParseModFile 解析 nsoar.mod 文件。存在诊断时返回聚合错误；
// 返回的清单始终包含已成功解析的字段（调用方可自行决定是否继续）。
func ParseModFile(path string) (*ModFile, error) {
	mod, diags, err := ParseModFileDetailed(path)
	if err != nil {
		return nil, err
	}
	if len(diags) > 0 {
		lines := make([]string, 0, len(diags))
		for _, d := range diags {
			lines = append(lines, d.String())
		}
		return mod, fmt.Errorf("%s: %s", path, strings.Join(lines, "; "))
	}
	return mod, nil
}

// ParseModFileDetailed 解析并返回逐条诊断（不因语法错误中断）。
// 仅当文件无法读取时返回 err；结构/字段问题进入 diags。
func ParseModFileDetailed(path string) (*ModFile, []ModDiagnostic, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, fmt.Errorf("无法打开 %s: %v", path, err)
	}
	mod, diags := ParseModContent(string(data))
	mod.Path = path
	return mod, diags, nil
}

// ParseModContent 解析清单文本（供测试与内存生成使用）。
func ParseModContent(content string) (*ModFile, []ModDiagnostic) {
	mod := NewModFile()
	var diags []ModDiagnostic

	section := ""
	sectionLine := 0
	seenTop := map[string]int{}
	seenSection := map[string]int{}
	seenDep := map[string]int{}
	seenRepl := map[string]int{}

	lines := strings.Split(content, "\n")
	for i, raw := range lines {
		lineNo := i + 1
		line := strings.TrimSpace(stripModComment(raw))
		if line == "" {
			continue
		}

		// section 头
		if strings.HasPrefix(line, "[") {
			if !strings.HasSuffix(line, "]") {
				diags = append(diags, ModDiagnostic{lineNo, "非法的段标题 '" + line + "'（缺少 ']'）"})
				continue
			}
			name := strings.TrimSpace(line[1 : len(line)-1])
			switch name {
			case "dependencies", "replacements", "excludes", "link":
				if prev, ok := seenSection[name]; ok {
					diags = append(diags, ModDiagnostic{lineNo,
						fmt.Sprintf("重复的段 [%s]（首次出现在第 %d 行）", name, prev)})
				}
				seenSection[name] = lineNo
				section = name
				sectionLine = lineNo
			default:
				diags = append(diags, ModDiagnostic{lineNo, "未知的段 [" + name + "]"})
				section = ""
				sectionLine = lineNo
			}
			continue
		}

		switch section {
		case "excludes":
			if strings.Contains(line, "=") {
				diags = append(diags, ModDiagnostic{lineNo, "[excludes] 段每行一个模式，不支持 key = value"})
				continue
			}
			pattern := unquoteModValue(line)
			if pattern == "" {
				diags = append(diags, ModDiagnostic{lineNo, "空的排除模式"})
				continue
			}
			mod.Excludes = append(mod.Excludes, pattern)
		case "link":
			// [link] libs = ["sqlite3", "z"]：extern fn 需要的 C 库。
			// 也接受每行一个库名的简写（无 '='）：单行 `sqlite3` 等价 libs。
			if !strings.Contains(line, "=") {
				if lib := unquoteModValue(line); lib != "" {
					mod.LinkLibs = append(mod.LinkLibs, lib)
				}
				continue
			}
			key, value, ok := parseModKeyValue(line)
			if !ok {
				diags = append(diags, ModDiagnostic{lineNo, "无法解析的行 '" + line + "'（期望 libs = [\"name\", ...]）"})
				continue
			}
			if key != "libs" {
				diags = append(diags, ModDiagnostic{lineNo, "[link] 段只支持 'libs = [\"name\", ...]'，得到键 '" + key + "'"})
				continue
			}
			for _, lib := range parseModStringList(value) {
				if lib != "" {
					mod.LinkLibs = append(mod.LinkLibs, lib)
				}
			}
		default:
			key, value, ok := parseModKeyValue(line)
			if !ok {
				diags = append(diags, ModDiagnostic{lineNo, "无法解析的行 '" + line + "'（期望 key = \"value\"）"})
				continue
			}
			if key == "" {
				diags = append(diags, ModDiagnostic{lineNo, "空的键名"})
				continue
			}
			switch section {
			case "":
				switch key {
				case "name":
					if prev, ok := seenTop[key]; ok {
						diags = append(diags, ModDiagnostic{lineNo,
							fmt.Sprintf("重复的字段 '%s'（首次出现在第 %d 行）", key, prev)})
					}
					seenTop[key] = lineNo
					mod.Name = value
				case "version":
					if prev, ok := seenTop[key]; ok {
						diags = append(diags, ModDiagnostic{lineNo,
							fmt.Sprintf("重复的字段 '%s'（首次出现在第 %d 行）", key, prev)})
					}
					seenTop[key] = lineNo
					mod.Version = value
				case "nsoar":
					if prev, ok := seenTop[key]; ok {
						diags = append(diags, ModDiagnostic{lineNo,
							fmt.Sprintf("重复的字段 '%s'（首次出现在第 %d 行）", key, prev)})
					}
					seenTop[key] = lineNo
					mod.Nsoar = value
				default:
					diags = append(diags, ModDiagnostic{lineNo, "未知的顶层字段 '" + key + "'"})
				}
			case "dependencies":
				if prev, ok := seenDep[key]; ok {
					diags = append(diags, ModDiagnostic{lineNo,
						fmt.Sprintf("重复的依赖 '%s'（首次出现在第 %d 行）", key, prev)})
				}
				seenDep[key] = lineNo
				mod.Dependencies[key] = value
			case "replacements":
				if prev, ok := seenRepl[key]; ok {
					diags = append(diags, ModDiagnostic{lineNo,
						fmt.Sprintf("重复的替换 '%s'（首次出现在第 %d 行）", key, prev)})
				}
				seenRepl[key] = lineNo
				mod.Replacements[key] = value
			}
		}
	}

	// 结构校验（即使缺字段也继续，便于一次报告全部问题）
	if mod.Name == "" {
		diags = append(diags, ModDiagnostic{0, "缺少必需字段 name"})
	} else if err := ValidateModuleName(mod.Name); err != nil {
		diags = append(diags, ModDiagnostic{0, err.Error()})
	}
	if mod.Version != "" {
		if _, err := ParseVersion(mod.Version); err != nil {
			diags = append(diags, ModDiagnostic{0, fmt.Sprintf("非法 version '%s'", mod.Version)})
		}
	}
	for _, dep := range sortedKeys(mod.Dependencies) {
		constraint := mod.Dependencies[dep]
		if err := ValidateImportPath(dep); err != nil {
			diags = append(diags, ModDiagnostic{0, fmt.Sprintf("依赖 '%s': %v", dep, err)})
			continue
		}
		if constraint == "" {
			diags = append(diags, ModDiagnostic{0, fmt.Sprintf("依赖 '%s' 缺少版本约束", dep)})
			continue
		}
		if _, err := ParseConstraint(constraint); err != nil {
			diags = append(diags, ModDiagnostic{0, fmt.Sprintf("依赖 '%s': %v", dep, err)})
		}
	}
	for _, name := range sortedKeys(mod.Replacements) {
		if err := ValidateImportPath(name); err != nil {
			diags = append(diags, ModDiagnostic{0, fmt.Sprintf("替换 '%s': %v", name, err)})
			continue
		}
		target, ver, err := ParseReplacementTarget(mod.Replacements[name])
		if err != nil {
			diags = append(diags, ModDiagnostic{0, fmt.Sprintf("替换 '%s': %v", name, err)})
			continue
		}
		if err := ValidateImportPath(target); err != nil {
			diags = append(diags, ModDiagnostic{0, fmt.Sprintf("替换 '%s' 的目标 '%s': %v", name, target, err)})
			continue
		}
		if ver != "" {
			if _, err := ParseVersion(ver); err != nil {
				diags = append(diags, ModDiagnostic{0, fmt.Sprintf("替换 '%s': 非法版本 '%s'", name, ver)})
			}
		}
	}
	for i, pattern := range mod.Excludes {
		if strings.TrimSpace(pattern) == "" {
			diags = append(diags, ModDiagnostic{0, fmt.Sprintf("第 %d 个排除模式为空", i+1)})
		}
	}

	// nsoar 字段：固定本项目的语言/编译器版本（见 checkNsoarVersionCompat）。
	// 不匹配 = 致命诊断（阻断构建）：语言语义由编译器版本决定。
	if mod.Nsoar != "" {
		if err := checkNsoarVersionCompat(mod.Nsoar); err != nil {
			diags = append(diags, ModDiagnostic{0, err.Error()})
		}
	}

	_ = sectionLine // 段起始行暂未用于诊断文案，保留以说明段状态
	return mod, diags
}

// checkNsoarVersionCompat 检查 nsoar.mod 的 nsoar 字段（固定语言/编译器版本）。
//
// 语义（"固定版本"）：
//   - `nsoar = "0.1"`        固定到语言线 0.1（major.minor，任何 patch / dev 快照）
//   - `nsoar = "0.1.0"`      固定到 0.1.0：release 0.1.0 或同基线的 dev 快照
//                            （0.1.0-dev.20261217+…）都满足
//   - `nsoar = "0.1.0-dev.20261217"`  精确到该 dev 快照（必须逐字相等，build
//                            元数据 `+g…` 不参与比较）
//   - `^0.1.0` / `~0.1.0` / `latest`  约束写法（按基线版本比较）
//
// 不匹配是**错误**（阻断构建）——语言语义由编译器版本决定，不能再"警告了事"。
func checkNsoarVersionCompat(declared string) error {
	declared = strings.TrimSpace(declared)
	if declared == "" {
		return nil
	}
	c, err := ParseConstraint(declared)
	if err != nil {
		return fmt.Errorf("非法的 nsoar 版本 '%s'", declared)
	}
	cv, err := ParseVersion(CompilerVersion)
	if err != nil {
		return nil // 编译器自身版本串异常时不误报
	}
	base := Version{Major: cv.Major, Minor: cv.Minor, Patch: cv.Patch}

	// 精确声明带预发布（dev 快照）：必须完全相等（忽略 +build）。
	if c.Kind == ConstraintExact && c.Ver.Pre != "" {
		if cv.Compare(c.Ver) == 0 {
			return nil
		}
		return fmt.Errorf(
			"nsoar.mod 固定编译器版本 %s，当前为 %s（dev 快照日期/提交不同）",
			declared, CompilerVersion)
	}
	// 只写 major.minor（"0.1"）：固定语言线。
	if c.Kind == ConstraintExact && c.Parts < 3 {
		if cv.Major == c.Ver.Major && cv.Minor == c.Ver.Minor {
			return nil
		}
		return fmt.Errorf(
			"nsoar.mod 固定语言版本 %s，当前编译器 %s 为 %d.%d 语言线",
			declared, CompilerVersion, cv.Major, cv.Minor)
	}
	// 精确三段（"0.1.0"）/ ^ / ~ / latest：按基线版本比较（dev 快照视作其基线）。
	if c.Satisfies(base) {
		return nil
	}
	return fmt.Errorf(
		"nsoar.mod 固定编译器版本 %s，当前为 %s（不满足约束）",
		declared, CompilerVersion)
}

// ValidateModuleName 校验模块名格式（作为导入路径前缀使用）。
func ValidateModuleName(name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("模块名不能为空")
	}
	if name == "." || name == ".." {
		return fmt.Errorf("非法模块名 '%s'", name)
	}
	if strings.ContainsAny(name, "/\\ \t\r\n") {
		return fmt.Errorf("非法模块名 '%s'（不能包含路径分隔符或空白）", name)
	}
	for _, r := range name {
		ok := r == '_' || r == '-' || r == '.' ||
			(r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
		if !ok {
			return fmt.Errorf("非法模块名 '%s'（仅允许字母、数字、'_'、'-'、'.'）", name)
		}
	}
	if r := rune(name[0]); !(r >= 'a' && r <= 'z') && !(r >= 'A' && r <= 'Z') && r != '_' {
		return fmt.Errorf("非法模块名 '%s'（必须以字母或 '_' 开头）", name)
	}
	// 与语言命名规范一致：模块名（同时是包名）使用小写。
	if name != strings.ToLower(name) {
		return fmt.Errorf("模块名 '%s' 必须全小写", name)
	}
	return nil
}

// ValidateImportPath 校验导入路径格式。
// 设计文档 §1：所有路径都是绝对路径；禁止相对路径、反斜杠、空段。
func ValidateImportPath(path string) error {
	if path == "" {
		return fmt.Errorf("导入路径不能为空")
	}
	if strings.HasPrefix(path, "/") || strings.HasPrefix(path, "\\") {
		return fmt.Errorf("导入路径不能以 '/' 开头")
	}
	if strings.Contains(path, "\\") {
		return fmt.Errorf("导入路径不能包含反斜杠（请使用 '/'）")
	}
	if strings.HasPrefix(path, ".") {
		return fmt.Errorf("禁止相对路径导入 '%s'", path)
	}
	if strings.ContainsAny(path, " \t\r\n") {
		return fmt.Errorf("导入路径不能包含空白")
	}
	if strings.Contains(path, "//") {
		return fmt.Errorf("导入路径不能包含连续的 '/'")
	}
	for _, seg := range strings.Split(path, "/") {
		if seg == "" {
			return fmt.Errorf("导入路径不能包含空段")
		}
		if seg == "." || seg == ".." {
			return fmt.Errorf("禁止相对路径导入 '%s'", path)
		}
	}
	return nil
}

// ParseReplacementTarget 解析替换目标 "path" 或 "path@version"。
func ParseReplacementTarget(target string) (path, version string, err error) {
	target = strings.TrimSpace(target)
	if target == "" {
		return "", "", fmt.Errorf("替换目标不能为空")
	}
	if i := strings.LastIndexByte(target, '@'); i >= 0 {
		path = strings.TrimSpace(target[:i])
		version = strings.TrimSpace(target[i+1:])
		if version == "" {
			return "", "", fmt.Errorf("替换目标 '%s' 缺少版本", target)
		}
	} else {
		path = target
	}
	if path == "" {
		return "", "", fmt.Errorf("替换目标 '%s' 缺少路径", target)
	}
	return path, version, nil
}

// Format 生成规范化清单文本。
func (m *ModFile) Format() string {
	var b strings.Builder
	b.WriteString("name = " + quoteModValue(m.Name) + "\n")
	if m.Version != "" {
		b.WriteString("version = " + quoteModValue(m.Version) + "\n")
	}
	if m.Nsoar != "" {
		b.WriteString("nsoar = " + quoteModValue(m.Nsoar) + "\n")
	}
	if len(m.Dependencies) > 0 {
		b.WriteString("\n[dependencies]\n")
		for _, k := range sortedKeys(m.Dependencies) {
			b.WriteString(quoteModValue(k) + " = " + quoteModValue(m.Dependencies[k]) + "\n")
		}
	}
	if len(m.Replacements) > 0 {
		b.WriteString("\n[replacements]\n")
		for _, k := range sortedKeys(m.Replacements) {
			b.WriteString(quoteModValue(k) + " = " + quoteModValue(m.Replacements[k]) + "\n")
		}
	}
	if len(m.Excludes) > 0 {
		b.WriteString("\n[excludes]\n")
		for _, p := range m.Excludes {
			b.WriteString(quoteModValue(p) + "\n")
		}
	}
	return b.String()
}

// WriteFile 原子写入规范化清单（同目录临时文件 + rename）。
func (m *ModFile) WriteFile(path string) error {
	if m.Path == "" {
		m.Path = path
	}
	return writeFileAtomic(path, []byte(m.Format()))
}

// writeFileAtomic 同目录临时文件写完后 rename，避免半截文件。
func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".nsoar-tmp-*")
	if err != nil {
		return fmt.Errorf("创建临时文件失败: %v", err)
	}
	tmpName := tmp.Name()
	cleanup := func() {
		tmp.Close()
		os.Remove(tmpName)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return fmt.Errorf("写入 %s 失败: %v", path, err)
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return fmt.Errorf("写入 %s 失败: %v", path, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("写入 %s 失败: %v", path, err)
	}
	return nil
}

// ----------------------------------------------------------------------------
// 词法辅助
// ----------------------------------------------------------------------------

// stripModComment 去掉引号外的注释（# 或 //）。
func stripModComment(line string) string {
	inQuote := false
	for i := 0; i < len(line); i++ {
		c := line[i]
		if c == '\\' && inQuote {
			i++
			continue
		}
		if c == '"' {
			inQuote = !inQuote
			continue
		}
		if inQuote {
			continue
		}
		if c == '#' {
			return line[:i]
		}
		if c == '/' && i+1 < len(line) && line[i+1] == '/' {
			return line[:i]
		}
	}
	return line
}

// parseModKeyValue 在引号感知下按第一个 '=' 分割。
func parseModKeyValue(line string) (key, value string, ok bool) {
	inQuote := false
	eq := -1
	for i := 0; i < len(line); i++ {
		c := line[i]
		if c == '\\' && inQuote {
			i++
			continue
		}
		if c == '"' {
			inQuote = !inQuote
			continue
		}
		if c == '=' && !inQuote {
			eq = i
			break
		}
	}
	if eq < 0 {
		return "", "", false
	}
	key = unquoteModValue(strings.TrimSpace(line[:eq]))
	value = unquoteModValue(strings.TrimSpace(line[eq+1:]))
	return key, value, true
}

// unquoteModValue 去掉包裹引号并还原转义；非引号文本原样返回。
func unquoteModValue(s string) string {
	s = strings.TrimSpace(s)
	if len(s) < 2 || s[0] != '"' || s[len(s)-1] != '"' {
		return s
	}
	inner := s[1 : len(s)-1]
	if !strings.Contains(inner, "\\") {
		return inner
	}
	var b strings.Builder
	for i := 0; i < len(inner); i++ {
		if inner[i] == '\\' && i+1 < len(inner) {
			switch inner[i+1] {
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			case '\\':
				b.WriteByte('\\')
			case '"':
				b.WriteByte('"')
			default:
				b.WriteByte(inner[i+1])
			}
			i++
			continue
		}
		b.WriteByte(inner[i])
	}
	return b.String()
}

// parseModStringList 解析 `["a", "b"]` 形式的字符串列表值；
// 非列表形式（裸字符串）按单元素返回。
func parseModStringList(s string) []string {
	s = strings.TrimSpace(s)
	if len(s) < 2 || s[0] != '[' || s[len(s)-1] != ']' {
		if v := unquoteModValue(s); v != "" {
			return []string{v}
		}
		return nil
	}
	inner := s[1 : len(s)-1]
	var out []string
	inQuote := false
	start := -1
	for i := 0; i < len(inner); i++ {
		c := inner[i]
		if c == '\\' && inQuote {
			i++
			continue
		}
		if c == '"' {
			inQuote = !inQuote
			if inQuote {
				start = i
			} else if start >= 0 {
				out = append(out, unquoteModValue(inner[start:i+1]))
				start = -1
			}
			continue
		}
	}
	return out
}

// quoteModValue 生成带引号的清单值。
func quoteModValue(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '\\':
			b.WriteString("\\\\")
		case '"':
			b.WriteString("\\\"")
		case '\n':
			b.WriteString("\\n")
		case '\t':
			b.WriteString("\\t")
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// ----------------------------------------------------------------------------
// 查找
// ----------------------------------------------------------------------------

// FindModFile 从指定目录向上查找 nsoar.mod
func FindModFile(startDir string) (string, error) {
	// 转为绝对路径再向上走：相对路径（如 "examples\demo\todo"）向上收敛后
	// 会丢失原目录前缀，导致找不到上层的 nsoar.mod（内部包解析全部失效）
	dir, err := filepath.Abs(startDir)
	if err != nil {
		dir = startDir
	}
	for i := 0; i < 64; i++ {
		candidate := filepath.Join(dir, "nsoar.mod")
		if _, err := os.Stat(candidate); err == nil {
			return candidate, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return "", fmt.Errorf("未找到 nsoar.mod（从 %s 向上查找）", startDir)
}

// FindModFileFromSource 从源文件路径查找 nsoar.mod
func FindModFileFromSource(sourceFile string) (string, error) {
	return FindModFile(filepath.Dir(sourceFile))
}
