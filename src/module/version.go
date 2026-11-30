package module

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// ============================================================================
// 语义化版本与版本约束（nsoar.mod §6.3）
//
// 支持：精确版本（1.0 等价 1.0.0）、^（兼容）、~（补丁）、latest。
// 版本目录形如 pkg/std/fmt/1.0.0/。
// ============================================================================

// CompilerVersion 当前编译器版本。
//
// 放在 module 包而不是 cmd/version：modfile 的 nsoar 字段校验需要它，
// 而 cmd/version 依赖 module，反向导入会形成循环。cmd/version 从这里取值。
const CompilerVersion = "0.0.1"

// Version 语义化版本（major.minor.patch[-pre]）
type Version struct {
	Major, Minor, Patch int
	Pre                 string
}

// ParseVersion 解析版本号；允许省略 minor/patch（按 0 补齐）。
func ParseVersion(s string) (Version, error) {
	s = strings.TrimSpace(s)
	// 允许前缀 v（v1.2.3）
	s = strings.TrimPrefix(s, "v")
	if s == "" {
		return Version{}, fmt.Errorf("空版本号")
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
	return Version{Major: nums[0], Minor: nums[1], Patch: nums[2], Pre: pre}, nil
}

// String 规范化版本字符串（始终三段）
func (v Version) String() string {
	s := fmt.Sprintf("%d.%d.%d", v.Major, v.Minor, v.Patch)
	if v.Pre != "" {
		s += "-" + v.Pre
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
