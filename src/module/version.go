package module

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ============================================================================
// 语义化版本与版本约束（nsoar.mod §6.3）
//
// 支持：精确版本（1.0 等价 1.0.0）、^（兼容）、~（补丁）、latest。
// 版本目录形如 pkg/std/fmt/1.0.0/。
// ============================================================================

// BaseVersion 编译器版本基线（正式版本号，语义化版本）。
//
// 开发通道（默认）在其后追加开发戳：`0.1.0-dev.20261217+g46be58b`
// —— 开发期基本一天一个版本，日期戳就是当天构建的标识；
// 正式发布由打包流水线注入 `-X Nsoar/module.BuildChannel=release`，
// 版本号回到干净的 `0.1.0`。详见 CompilerVersion()。
const BaseVersion = "0.1.0"

// 构建元数据：可用 -ldflags "-X ..." 注入。
//
//	BuildChannel   "dev"（默认，本地 go build）| "release"（发布流水线）
//	BuildDate      开发戳日期（YYYYMMDD / YYYY-MM-DD）；空 → VCS 提交日期 / 当天
//	BuildCommit    短 commit；空 → VCS 提交哈希
//
// 未注入时从 Go build info（vcs.revision / vcs.time）推导，本地构建零配置
// 也能得到 `0.1.0-dev.20261217+g46be58b` 这样的可追溯版本。
var (
	BuildChannel = "dev"
	BuildDate    = ""
	BuildCommit  = ""
)

// CompilerVersion 当前编译器完整版本字符串（唯一来源）。
//
//	release → 0.1.0
//	dev     → 0.1.0-dev.20261217+g46be58b
//
// 放在 module 包而不是 cmd/version：modfile 的 nsoar 字段校验需要它，
// 而 cmd/version 依赖 module，反向导入会形成循环。
var CompilerVersion = computeCompilerVersion()

// CompilerChannel 当前构建通道："dev" 或 "release"。
func CompilerChannel() string {
	if BuildChannel == "release" {
		return "release"
	}
	return "dev"
}

// LanguageVersion 语言版本（major.minor 语言线），如 "0.1"。
// nsoar.mod 的 `nsoar = "0.1"` 固定这一语言线。
func LanguageVersion() string {
	v, err := ParseVersion(BaseVersion)
	if err != nil {
		return BaseVersion
	}
	return fmt.Sprintf("%d.%d", v.Major, v.Minor)
}

// BuildCommitShort 当前构建的短 commit（可能为空：不在 git 仓库构建时）。
func BuildCommitShort() string {
	_, _, commit := buildMeta()
	return commit
}

// BuildTimeText 当前构建的时间文本（RFC3339；可能为空）。
func BuildTimeText() string {
	_, at, _ := buildMeta()
	return at
}

// buildMeta 解析版本所需的元数据（渠道注入优先，其次 VCS build info）。
func buildMeta() (date, at, commit string) {
	rev, vcsTime := vcsBuildInfo()
	commit = strings.TrimSpace(BuildCommit)
	if commit == "" {
		commit = rev
	}
	if len(commit) > 7 {
		commit = commit[:7]
	}
	at = strings.TrimSpace(vcsTime)

	date = strings.TrimSpace(BuildDate)
	date = strings.ReplaceAll(date, "-", "")
	if date == "" {
		if len(vcsTime) >= 10 {
			date = strings.ReplaceAll(vcsTime[:10], "-", "")
		} else {
			date = time.Now().Format("20060102")
		}
	}
	return date, at, commit
}

// vcsBuildInfo 从 Go build info 读取 vcs.revision / vcs.time。
func vcsBuildInfo() (rev, at string) {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return "", ""
	}
	for _, s := range bi.Settings {
		switch s.Key {
		case "vcs.revision":
			rev = s.Value
		case "vcs.time":
			at = s.Value
		}
	}
	return rev, at
}

// computeCompilerVersion 计算 CompilerVersion。
func computeCompilerVersion() string {
	if CompilerChannel() == "release" {
		return BaseVersion
	}
	date, _, commit := buildMeta()
	v := BaseVersion + "-dev." + date
	if commit != "" {
		v += "+g" + commit
	}
	return v
}

// IsDevVersion 判断版本串是否带预发布（dev）标记。
func IsDevVersion(s string) bool {
	v, err := ParseVersion(s)
	if err != nil {
		return false
	}
	return v.Pre != ""
}

// Version 语义化版本（major.minor.patch[-pre][+build]）
type Version struct {
	Major, Minor, Patch int
	Pre                 string // 预发布标记（dev.20261217 等）
	Build               string // 构建元数据（+g46be58b）；不参与比较
}

// ParseVersion 解析版本号；允许省略 minor/patch（按 0 补齐）。
func ParseVersion(s string) (Version, error) {
	s = strings.TrimSpace(s)
	// 允许前缀 v（v1.2.3）
	s = strings.TrimPrefix(s, "v")
	if s == "" {
		return Version{}, fmt.Errorf("空版本号")
	}
	// 构建元数据（+ 之后）：不参与优先级/相等比较（SemVer 2.0）。
	build := ""
	if i := strings.IndexByte(s, '+'); i >= 0 {
		build = s[i+1:]
		s = s[:i]
	}
	pre := ""
	if i := strings.IndexByte(s, '-'); i >= 0 {
		pre = s[i+1:]
		s = s[:i]
	}
	parts := strings.Split(s, ".")
	if len(parts) > 3 {
		return Version{}, fmt.Errorf("非法版本号 '%s'", s)
	}
	nums := [3]int{}
	for i, p := range parts {
		if p == "" {
			return Version{}, fmt.Errorf("非法版本号 '%s'", s)
		}
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return Version{}, fmt.Errorf("非法版本号 '%s'", s)
		}
		nums[i] = n
	}
	return Version{Major: nums[0], Minor: nums[1], Patch: nums[2], Pre: pre, Build: build}, nil
}

// String 规范化版本字符串（始终三段）
func (v Version) String() string {
	s := fmt.Sprintf("%d.%d.%d", v.Major, v.Minor, v.Patch)
	if v.Pre != "" {
		s += "-" + v.Pre
	}
	if v.Build != "" {
		s += "+" + v.Build
	}
	return s
}

// Compare 比较两个版本：-1 / 0 / 1
func (v Version) Compare(o Version) int {
	if v.Major != o.Major {
		return cmpInt(v.Major, o.Major)
	}
	if v.Minor != o.Minor {
		return cmpInt(v.Minor, o.Minor)
	}
	if v.Patch != o.Patch {
		return cmpInt(v.Patch, o.Patch)
	}
	// 无预发布 > 有预发布（1.0.0 > 1.0.0-rc）
	switch {
	case v.Pre == o.Pre:
		return 0
	case v.Pre == "":
		return 1
	case o.Pre == "":
		return -1
	}
	return strings.Compare(v.Pre, o.Pre)
}

func cmpInt(a, b int) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// ConstraintKind 约束类型
type ConstraintKind int

const (
	ConstraintExact ConstraintKind = iota
	ConstraintCaret
	ConstraintTilde
	ConstraintLatest
)

// Constraint 版本约束
type Constraint struct {
	Kind  ConstraintKind
	Ver   Version
	Parts int    // 原始写法的段数（"1" = 1，"1.0" = 2，"1.0.0" = 3）
	Raw   string // 原始文本
}

// ParseConstraint 解析版本约束。
func ParseConstraint(s string) (Constraint, error) {
	raw := strings.TrimSpace(s)
	if raw == "" {
		return Constraint{}, fmt.Errorf("空版本约束")
	}
	kind := ConstraintExact
	body := raw
	switch {
	case raw == "latest":
		return Constraint{Kind: ConstraintLatest, Raw: raw}, nil
	case strings.HasPrefix(raw, "^"):
		kind = ConstraintCaret
		body = strings.TrimSpace(raw[1:])
	case strings.HasPrefix(raw, "~"):
		kind = ConstraintTilde
		body = strings.TrimSpace(raw[1:])
	}
	v, err := ParseVersion(body)
	if err != nil {
		return Constraint{}, fmt.Errorf("非法版本约束 '%s'", raw)
	}
	parts := len(strings.Split(strings.TrimPrefix(body, "v"), "."))
	return Constraint{Kind: kind, Ver: v, Parts: parts, Raw: raw}, nil
}

// Satisfies 判断版本是否满足约束。
func (c Constraint) Satisfies(v Version) bool {
	switch c.Kind {
	case ConstraintLatest:
		return true
	case ConstraintExact:
		// 精确：按三段规范化比较（1.0 == 1.0.0）
		return v.Compare(c.Ver) == 0
	case ConstraintCaret:
		if v.Compare(c.Ver) < 0 {
			return false
		}
		if c.Ver.Major > 0 {
			return v.Major == c.Ver.Major
		}
		if c.Ver.Minor > 0 {
			return v.Major == 0 && v.Minor == c.Ver.Minor
		}
		// ^0.0.x：只允许同一补丁版本
		return v.Major == 0 && v.Minor == 0 && v.Patch == c.Ver.Patch
	case ConstraintTilde:
		if v.Compare(c.Ver) < 0 {
			return false
		}
		if c.Parts <= 1 {
			return v.Major == c.Ver.Major
		}
		return v.Major == c.Ver.Major && v.Minor == c.Ver.Minor
	}
	return false
}

// String 约束的可读形式
func (c Constraint) String() string {
	if c.Raw != "" {
		return c.Raw
	}
	switch c.Kind {
	case ConstraintLatest:
		return "latest"
	case ConstraintCaret:
		return "^" + c.Ver.String()
	case ConstraintTilde:
		return "~" + c.Ver.String()
	}
	return c.Ver.String()
}

// VersionDir 一个版本目录
type VersionDir struct {
	Version Version
	Dir     string
}

// ListVersionDirs 列出目录下所有可解析的版本子目录，按版本升序。
func ListVersionDirs(baseDir string) []VersionDir {
	entries, err := os.ReadDir(baseDir)
	if err != nil {
		return nil
	}
	var dirs []VersionDir
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		v, err := ParseVersion(e.Name())
		if err != nil {
			continue
		}
		dirs = append(dirs, VersionDir{Version: v, Dir: filepath.Join(baseDir, e.Name())})
	}
	sort.Slice(dirs, func(i, j int) bool {
		return dirs[i].Version.Compare(dirs[j].Version) < 0
	})
	return dirs
}

// SelectVersionDir 在 baseDir 下选择满足约束的最高版本目录。
// 返回选择结果；found=false 表示没有可解析的版本目录。
func SelectVersionDir(baseDir string, c Constraint) (Version, string, bool, error) {
	dirs := ListVersionDirs(baseDir)
	if len(dirs) == 0 {
		return Version{}, "", false, nil
	}
	for i := len(dirs) - 1; i >= 0; i-- {
		if c.Satisfies(dirs[i].Version) {
			return dirs[i].Version, dirs[i].Dir, true, nil
		}
	}
	return Version{}, "", false, fmt.Errorf("版本约束 '%s' 没有可用版本（%s 下共有 %d 个版本）",
		c.String(), baseDir, len(dirs))
}
