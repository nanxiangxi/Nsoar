package module

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// ============================================================================
// 源文件过滤：[excludes] glob 与 //build: 平台条件
//
// 设计文档 §5：文件头（package 声明之前）的 //build: 注释决定文件是否参与
// 本次构建。[excludes] 中的模式按 「/」分隔的相对路径匹配。
// ============================================================================

// Target 构建目标平台
type Target struct {
	OS   string
	Arch string
}

// DefaultTarget 当前主机平台
func DefaultTarget() Target {
	return Target{OS: runtime.GOOS, Arch: runtime.GOARCH}
}

// String 形如 linux/amd64
func (t Target) String() string { return t.OS + "/" + t.Arch }

// targetAliases 标识符别名 → 匹配函数
var targetAliases = map[string]func(Target) bool{
	"unix":    func(t Target) bool { return t.OS == "linux" || t.OS == "darwin" },
	"macos":   func(t Target) bool { return t.OS == "darwin" },
	"osx":     func(t Target) bool { return t.OS == "darwin" },
	"x64":     func(t Target) bool { return t.Arch == "amd64" },
	"x86_64":  func(t Target) bool { return t.Arch == "amd64" },
	"aarch64": func(t Target) bool { return t.Arch == "arm64" },
}

func targetIdentMatches(ident string, t Target) bool {
	if ident == t.OS || ident == t.Arch {
		return true
	}
	if fn, ok := targetAliases[ident]; ok {
		return fn(t)
	}
	return false
}

// ----------------------------------------------------------------------------
// //build: 表达式
// ----------------------------------------------------------------------------

// EvalBuildExpr 求值 //build: 条件表达式。
// 文法：or := and ('||' and)*；and := unary ('&&' unary)*；
// unary := '!' unary | '(' or ')' | ident。
func EvalBuildExpr(expr string, target Target) (bool, error) {
	p := &buildExprParser{src: expr, target: target}
	v, err := p.parseOr()
	if err != nil {
		return false, err
	}
	p.skipSpace()
	if p.pos != len(p.src) {
		return false, fmt.Errorf("//build: 表达式在位置 %d 处有多余内容 '%s'", p.pos+1, p.src[p.pos:])
	}
	return v, nil
}

type buildExprParser struct {
	src    string
	pos    int
	target Target
}

func (p *buildExprParser) skipSpace() {
	for p.pos < len(p.src) && (p.src[p.pos] == ' ' || p.src[p.pos] == '\t') {
		p.pos++
	}
}

func (p *buildExprParser) parseOr() (bool, error) {
	v, err := p.parseAnd()
	if err != nil {
		return false, err
	}
	for {
		p.skipSpace()
		if !strings.HasPrefix(p.src[p.pos:], "||") {
			return v, nil
		}
		p.pos += 2
		rhs, err := p.parseAnd()
		if err != nil {
			return false, err
		}
		v = v || rhs
	}
}

func (p *buildExprParser) parseAnd() (bool, error) {
	v, err := p.parseUnary()
	if err != nil {
		return false, err
	}
	for {
		p.skipSpace()
		if !strings.HasPrefix(p.src[p.pos:], "&&") {
			return v, nil
		}
		p.pos += 2
		rhs, err := p.parseUnary()
		if err != nil {
			return false, err
		}
		v = v && rhs
	}
}

func (p *buildExprParser) parseUnary() (bool, error) {
	p.skipSpace()
	if p.pos >= len(p.src) {
		return false, fmt.Errorf("//build: 表达式意外结束")
	}
	switch p.src[p.pos] {
	case '!':
		p.pos++
		v, err := p.parseUnary()
		return !v, err
	case '(':
		p.pos++
		v, err := p.parseOr()
		if err != nil {
			return false, err
		}
		p.skipSpace()
		if p.pos >= len(p.src) || p.src[p.pos] != ')' {
			return false, fmt.Errorf("//build: 表达式缺少 ')'")
		}
		p.pos++
		return v, nil
	}
	start := p.pos
	for p.pos < len(p.src) {
		c := p.src[p.pos]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' {
			p.pos++
			continue
		}
		break
	}
	if start == p.pos {
		return false, fmt.Errorf("//build: 表达式在位置 %d 处有非法字符 '%c'", p.pos+1, p.src[p.pos])
	}
	ident := p.src[start:p.pos]
	if ident != strings.ToLower(ident) {
		return false, fmt.Errorf("//build: 未知的平台标识 '%s'（应使用小写）", ident)
	}
	if !targetIdentMatches(ident, p.target) && !isKnownTargetIdent(ident) {
		return false, fmt.Errorf("//build: 未知的平台标识 '%s'", ident)
	}
	return targetIdentMatches(ident, p.target), nil
}

func isKnownTargetIdent(ident string) bool {
	switch ident {
	case "linux", "windows", "darwin", "freebsd", "openbsd", "netbsd",
		"dragonfly", "solaris", "aix", "android", "ios", "harmonyos",
		"amd64", "arm64", "386", "arm", "riscv64", "loong64",
		"mips", "mipsle", "mips64", "mips64le", "ppc64", "ppc64le", "s390x":
		return true
	}
	_, ok := targetAliases[ident]
	return ok
}

// FileBuildTags 读取文件头部的全部 //build: 标记（package 声明之前）。
func FileBuildTags(path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var tags []string
	for _, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "package ") || line == "package" ||
			strings.HasPrefix(line, "package\t") {
			break
		}
		if strings.HasPrefix(line, "//build:") {
			tags = append(tags, strings.TrimSpace(strings.TrimPrefix(line, "//build:")))
		}
	}
	return tags, nil
}

// FileMatchesTarget 判断文件头的 //build: 标记是否全部满足。
// 多行标记按「与」处理（所有条件都必须成立）。
func FileMatchesTarget(path string, target Target) (bool, string, error) {
	tags, err := FileBuildTags(path)
	if err != nil {
		return false, "", err
	}
	for _, expr := range tags {
		if expr == "" {
			return false, "", fmt.Errorf("%s: 空的 //build: 标记", path)
		}
		ok, err := EvalBuildExpr(expr, target)
		if err != nil {
			return false, expr, fmt.Errorf("%s: %v", path, err)
		}
		if !ok {
			return false, expr, nil
		}
	}
	return true, "", nil
}

// ----------------------------------------------------------------------------
// [excludes] glob
// ----------------------------------------------------------------------------

// ValidateExcludePattern 校验排除模式
func ValidateExcludePattern(pattern string) error {
	if strings.TrimSpace(pattern) == "" {
		return fmt.Errorf("空的排除模式")
	}
	if strings.HasPrefix(pattern, "/") || strings.HasPrefix(pattern, "\\") {
		return fmt.Errorf("排除模式 '%s' 不能以 '/' 开头（相对于项目根）", pattern)
	}
	if strings.Contains(pattern, "\\") {
		return fmt.Errorf("排除模式 '%s' 不能包含反斜杠（请使用 '/'）", pattern)
	}
	for _, seg := range strings.Split(pattern, "/") {
		if seg == ".." {
			return fmt.Errorf("排除模式 '%s' 不能包含 '..'", pattern)
		}
	}
	return nil
}

// MatchExclude 判断相对路径（slash 分隔）是否命中任一排除模式。
func MatchExclude(relPath string, patterns []string) bool {
	relPath = filepath.ToSlash(relPath)
	relPath = strings.TrimPrefix(relPath, "./")
	segs := strings.Split(relPath, "/")
	for _, pat := range patterns {
		pat = strings.TrimSpace(pat)
		if pat == "" {
			continue
		}
		pat = strings.TrimPrefix(pat, "./")
		// "dir/**" 只匹配目录内容，不匹配目录本身
		if strings.HasSuffix(pat, "/**") && relPath == strings.TrimSuffix(pat, "/**") {
			continue
		}
		if matchGlobSegments(strings.Split(pat, "/"), segs) {
			return true
		}
		// "dir" 同时排除该目录下的一切
		if matchGlobSegments(append(strings.Split(pat, "/"), "**"), segs) {
			return true
		}
	}
	return false
}

func matchGlobSegments(pat, segs []string) bool {
	if len(pat) == 0 {
		return len(segs) == 0
	}
	if pat[0] == "**" {
		// ** 匹配零个或多个段
		if matchGlobSegments(pat[1:], segs) {
			return true
		}
		if len(segs) > 0 {
			return matchGlobSegments(pat, segs[1:])
		}
		return false
	}
	if len(segs) == 0 {
		return false
	}
	if !matchGlobSegment(pat[0], segs[0]) {
		return false
	}
	return matchGlobSegments(pat[1:], segs[1:])
}

// matchGlobSegment 段内通配：* 任意字符（不含 /），? 单个字符。
func matchGlobSegment(pat, s string) bool {
	// 动态规划避免指数回溯
	pi, si := 0, 0
	star, mark := -1, 0
	for si < len(s) {
		switch {
		case pi < len(pat) && (pat[pi] == '?' || pat[pi] == s[si]):
			pi++
			si++
		case pi < len(pat) && pat[pi] == '*':
			star = pi
			mark = si
			pi++
		case star >= 0:
			pi = star + 1
			mark++
			si = mark
		default:
			return false
		}
	}
	for pi < len(pat) && pat[pi] == '*' {
		pi++
	}
	return pi == len(pat)
}

// ----------------------------------------------------------------------------
// 源文件收集
// ----------------------------------------------------------------------------

// PackageFileFilter 单目录过滤规则
type PackageFileFilter struct {
	Excludes []string // 相对项目根的 slash 路径模式
	Target   Target
	RootDir  string // 用于计算相对路径；空表示不应用 excludes
}

// AcceptFile 判断单个文件是否参与构建；不满足 //build: 时返回 ok=false。
func (f PackageFileFilter) AcceptFile(path string) (ok bool, reason string, err error) {
	if len(f.Excludes) > 0 && f.RootDir != "" {
		rel, err := filepath.Rel(f.RootDir, path)
		if err == nil {
			rel = filepath.ToSlash(rel)
			// 项目之外的目录（如安装目录中的标准库）不应用项目排除规则
			if !strings.HasPrefix(rel, "..") && MatchExclude(rel, f.Excludes) {
				return false, "excludes", nil
			}
		}
	}
	if f.Target.OS == "" && f.Target.Arch == "" {
		return true, "", nil
	}
	matches, expr, err := FileMatchesTarget(path, f.Target)
	if err != nil {
		return false, "", err
	}
	if !matches {
		return false, "//build: " + expr, nil
	}
	return true, "", nil
}

// CollectPackageFiles 收集目录下的 .nsr 文件（不递归），按文件名排序。
func CollectPackageFiles(dir string, filter PackageFileFilter) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("无法读取目录 %s: %v", dir, err)
	}
	var files []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".nsr") {
			continue
		}
		path := filepath.Join(dir, e.Name())
		ok, reason, err := filter.AcceptFile(path)
		if err != nil {
			return nil, err
		}
		if !ok {
			_ = reason
			continue
		}
		files = append(files, path)
	}
	sort.Strings(files)
	return files, nil
}

// CollectSourceFiles 递归收集项目源文件（不进入 pkg/、隐藏目录与构建产物目录）。
func CollectSourceFiles(rootDir string, filter PackageFileFilter) ([]string, error) {
	if filter.RootDir == "" {
		filter.RootDir = rootDir
	}
	var files []string
	var walk func(dir string, top bool) error
	walk = func(dir string, top bool) error {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return fmt.Errorf("无法读取目录 %s: %v", dir, err)
		}
		for _, e := range entries {
			name := e.Name()
			path := filepath.Join(dir, name)
			if e.IsDir() {
				if strings.HasPrefix(name, ".") {
					continue
				}
				if top && name == "pkg" {
					// 项目根 pkg/ 存放依赖与标准库镜像，不属于项目源码
					continue
				}
				if name == "build" || name == "bin" {
					continue
				}
				if err := walk(path, false); err != nil {
					return err
				}
				continue
			}
			if !strings.HasSuffix(name, ".nsr") {
				continue
			}
			ok, _, err := filter.AcceptFile(path)
			if err != nil {
				return err
			}
			if !ok {
				continue
			}
			files = append(files, path)
		}
		return nil
	}
	if err := walk(rootDir, true); err != nil {
		return nil, err
	}
	sort.Strings(files)
	return files, nil
}
