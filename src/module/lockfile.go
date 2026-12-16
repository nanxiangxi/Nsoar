package module

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// ============================================================================
// nsoar.lock 读写与校验
//
// 格式（docs/语言设计/package/README.md §6.2）：
//
//	# nsoar.lock - 自动生成，请勿手动编辑
//	lock_version = 1
//
//	[[packages]]
//	name = "fmt"
//	version = "1.0.0"
//	source = "stdlib"
//	checksum = "sha256:..."
//
// source 取值：stdlib / local（兼容设计文档中的 registry）。
// ============================================================================

// LockVersion 当前支持的锁文件版本
const LockVersion = 1

// Lock source 常量
const (
	LockSourceStdlib   = "stdlib"
	LockSourceLocal    = "local"
	LockSourceRegistry = "registry" // 设计文档中的历史取值，解析兼容
)

// LockEntry 一个锁定包
type LockEntry struct {
	Name     string
	Version  string
	Source   string
	Checksum string
}

// LockFile nsoar.lock
type LockFile struct {
	LockVersion int
	Packages    []LockEntry

	Path string
}

// ParseLockFile 解析锁文件。
func ParseLockFile(path string) (*LockFile, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("无法打开 %s: %v", path, err)
	}
	lf, err := ParseLockContent(string(data))
	if err != nil {
		return nil, fmt.Errorf("%s: %v", path, err)
	}
	lf.Path = path
	return lf, nil
}

// ParseLockContent 解析锁文件文本。
func ParseLockContent(content string) (*LockFile, error) {
	lf := &LockFile{LockVersion: LockVersion}
	section := ""
	current := -1
	lineNo := 0

	for _, raw := range strings.Split(content, "\n") {
		lineNo++
		line := strings.TrimSpace(stripModComment(raw))
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[[") {
			if !strings.HasSuffix(line, "]]") {
				return nil, fmt.Errorf("第 %d 行: 非法的表头 '%s'", lineNo, line)
			}
			name := strings.TrimSpace(line[2 : len(line)-2])
			if name != "packages" {
				return nil, fmt.Errorf("第 %d 行: 未知的表 [[%s]]", lineNo, name)
			}
			lf.Packages = append(lf.Packages, LockEntry{})
			current = len(lf.Packages) - 1
			section = "packages"
			continue
		}
		if strings.HasPrefix(line, "[") {
			return nil, fmt.Errorf("第 %d 行: 锁文件不支持段 [%s]", lineNo, strings.Trim(line, "[]"))
		}
		key, value, ok := parseModKeyValue(line)
		if !ok {
			return nil, fmt.Errorf("第 %d 行: 无法解析的行 '%s'", lineNo, line)
		}
		if section == "" {
			switch key {
			case "lock_version":
				var v int
				if _, err := fmt.Sscanf(value, "%d", &v); err != nil {
					return nil, fmt.Errorf("第 %d 行: 非法 lock_version '%s'", lineNo, value)
				}
				lf.LockVersion = v
			default:
				return nil, fmt.Errorf("第 %d 行: 未知的顶层字段 '%s'", lineNo, key)
			}
			continue
		}
		if current < 0 {
			return nil, fmt.Errorf("第 %d 行: 字段 '%s' 不在 [[packages]] 内", lineNo, key)
		}
		e := &lf.Packages[current]
		switch key {
		case "name":
			e.Name = value
		case "version":
			e.Version = value
		case "source":
			e.Source = value
		case "checksum":
			e.Checksum = value
		default:
			return nil, fmt.Errorf("第 %d 行: [[packages]] 中的未知字段 '%s'", lineNo, key)
		}
	}

	if lf.LockVersion != LockVersion {
		return nil, fmt.Errorf("不支持的 lock_version %d（当前支持 %d）", lf.LockVersion, LockVersion)
	}
	seen := map[string]bool{}
	for i, e := range lf.Packages {
		if e.Name == "" {
			return nil, fmt.Errorf("第 %d 个 [[packages]] 缺少 name", i+1)
		}
		if seen[e.Name] {
			return nil, fmt.Errorf("锁定的包 '%s' 重复出现", e.Name)
		}
		seen[e.Name] = true
		switch e.Source {
		case LockSourceStdlib, LockSourceLocal, LockSourceRegistry, "":
		default:
			return nil, fmt.Errorf("锁定的包 '%s' 的 source '%s' 非法", e.Name, e.Source)
		}
	}
	sortLockEntries(lf.Packages)
	return lf, nil
}

// Format 生成规范化锁文件文本。
func (lf *LockFile) Format() string {
	entries := append([]LockEntry(nil), lf.Packages...)
	sortLockEntries(entries)
	var b strings.Builder
	b.WriteString("# nsoar.lock - 自动生成，请勿手动编辑\n")
	fmt.Fprintf(&b, "lock_version = %d\n", LockVersion)
	for _, e := range entries {
		b.WriteString("\n[[packages]]\n")
		b.WriteString("name = " + quoteModValue(e.Name) + "\n")
		b.WriteString("version = " + quoteModValue(e.Version) + "\n")
		b.WriteString("source = " + quoteModValue(e.Source) + "\n")
		if e.Checksum != "" {
			b.WriteString("checksum = " + quoteModValue(e.Checksum) + "\n")
		}
	}
	return b.String()
}

// WriteFile 原子写入锁文件。
func (lf *LockFile) WriteFile(path string) error {
	if lf.LockVersion == 0 {
		lf.LockVersion = LockVersion
	}
	if lf.Path == "" {
		lf.Path = path
	}
	return writeFileAtomic(path, []byte(lf.Format()))
}

func sortLockEntries(entries []LockEntry) {
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
}

// FindLockEntry 按包名查找锁定条目。
func (lf *LockFile) FindLockEntry(name string) (LockEntry, bool) {
	for _, e := range lf.Packages {
		if e.Name == name {
			return e, true
		}
	}
	return LockEntry{}, false
}

// ----------------------------------------------------------------------------
// 校验和
// ----------------------------------------------------------------------------

// ComputeChecksum 计算包目录的校验和。
// files 为参与编译的文件（相对或绝对路径）；按相对路径排序后
// 依次写入「相对路径 \x00 内容 \x00」再 SHA-256。
func ComputeChecksum(pkgDir string, files []string) (string, error) {
	type item struct {
		rel string
		abs string
	}
	items := make([]item, 0, len(files))
	for _, f := range files {
		abs := f
		if !filepath.IsAbs(abs) {
			abs = filepath.Join(pkgDir, f)
		}
		rel, err := filepath.Rel(pkgDir, abs)
		if err != nil {
			rel = filepath.Base(abs)
		}
		items = append(items, item{rel: filepath.ToSlash(rel), abs: abs})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].rel < items[j].rel })

	h := sha256.New()
	for _, it := range items {
		data, err := os.ReadFile(it.abs)
		if err != nil {
			return "", fmt.Errorf("读取 %s 失败: %v", it.abs, err)
		}
		h.Write([]byte(it.rel))
		h.Write([]byte{0})
		h.Write(data)
		h.Write([]byte{0})
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil)), nil
}

// ----------------------------------------------------------------------------
// 锁校验报告
// ----------------------------------------------------------------------------

// LockIssue 一条锁校验问题
type LockIssue struct {
	Kind   string // 未锁定 / 多余锁定 / 版本不符 / 校验和不符 / 来源不符
	Name   string
	Detail string
}

func (i LockIssue) String() string {
	if i.Detail == "" {
		return fmt.Sprintf("%s: %s", i.Name, i.Kind)
	}
	return fmt.Sprintf("%s: %s（%s）", i.Name, i.Kind, i.Detail)
}

// LockReport 锁校验结果
type LockReport struct {
	Issues []LockIssue
}

// OK 是否全部通过
func (r *LockReport) OK() bool { return len(r.Issues) == 0 }

// Error 汇总为错误
func (r *LockReport) Error() string {
	if r.OK() {
		return ""
	}
	lines := make([]string, 0, len(r.Issues))
	for _, i := range r.Issues {
		lines = append(lines, "  - "+i.String())
	}
	return "锁文件校验失败:\n" + strings.Join(lines, "\n")
}

// CompareLock 比较锁文件与本次实际解析结果。
// locked 可为 nil（视为空锁文件）。actual 按 name 索引。
func CompareLock(locked *LockFile, actual []LockEntry) *LockReport {
	rep := &LockReport{}
	actualMap := map[string]LockEntry{}
	for _, e := range actual {
		actualMap[e.Name] = e
	}
	lockedMap := map[string]LockEntry{}
	if locked != nil {
		for _, e := range locked.Packages {
			lockedMap[e.Name] = e
		}
	}
	names := make([]string, 0, len(lockedMap)+len(actualMap))
	seen := map[string]bool{}
	for n := range lockedMap {
		if !seen[n] {
			seen[n] = true
			names = append(names, n)
		}
	}
	for n := range actualMap {
		if !seen[n] {
			seen[n] = true
			names = append(names, n)
		}
	}
	sort.Strings(names)
	for _, n := range names {
		le, inLock := lockedMap[n]
		ae, inActual := actualMap[n]
		switch {
		case !inLock:
			rep.Issues = append(rep.Issues, LockIssue{Kind: "未锁定", Name: n,
				Detail: "本次构建使用了该包，但锁文件中没有记录（运行 nsoar mod tidy）"})
		case !inActual:
			rep.Issues = append(rep.Issues, LockIssue{Kind: "多余锁定", Name: n,
				Detail: "锁文件记录了该包，但本次构建未使用（运行 nsoar mod tidy）"})
		default:
			if le.Version != ae.Version {
				rep.Issues = append(rep.Issues, LockIssue{Kind: "版本不符", Name: n,
					Detail: fmt.Sprintf("锁文件 %s，实际 %s", le.Version, ae.Version)})
			}
			if le.Source != "" && ae.Source != "" && le.Source != ae.Source {
				rep.Issues = append(rep.Issues, LockIssue{Kind: "来源不符", Name: n,
					Detail: fmt.Sprintf("锁文件 %s，实际 %s", le.Source, ae.Source)})
			}
			if le.Checksum != "" && ae.Checksum != "" && le.Checksum != ae.Checksum {
				rep.Issues = append(rep.Issues, LockIssue{Kind: "校验和不符", Name: n,
					Detail: "包内容已变化（运行 nsoar mod update 或检查本地依赖）"})
			}
		}
	}
	return rep
}
