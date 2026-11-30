package module

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// ============================================================================
// 项目模型与包加载器
//
// Project 描述一个包含 nsoar.mod 的项目根；Loader 在项目上下文（或无项目
// 的单文件上下文）中解析导入、收集源文件、维护「本次构建实际使用的包」
// 并读写 nsoar.lock。
// ============================================================================

// Project 一个 Nsoar 项目
type Project struct {
	RootDir string // nsoar.mod 所在目录
	ModPath string // nsoar.mod 的绝对路径
	Mod     *ModFile
	Diags   []ModDiagnostic // 清单诊断（不致命，由调用方决定如何呈现）
}

// FindProject 从 startDir（可为文件）向上查找项目根。
func FindProject(startDir string) (*Project, error) {
	dir := startDir
	if info, err := os.Stat(dir); err == nil && !info.IsDir() {
		dir = filepath.Dir(dir)
	}
	modPath, err := FindModFile(dir)
	if err != nil {
		return nil, err
	}
	mod, diags, err := ParseModFileDetailed(modPath)
	if err != nil {
		return nil, err
	}
	return &Project{
		RootDir: filepath.Dir(modPath),
		ModPath: modPath,
		Mod:     mod,
		Diags:   diags,
	}, nil
}

// Excludes 项目排除模式
func (p *Project) Excludes() []string {
	if p == nil || p.Mod == nil {
		return nil
	}
	return p.Mod.Excludes
}

// ----------------------------------------------------------------------------
// Loader
// ----------------------------------------------------------------------------

// LoaderOptions 加载选项
type LoaderOptions struct {
	Target Target // 零值表示当前主机
}

// UsedPackage 本次构建使用的包
type UsedPackage struct {
	ImportPath string
	Resolved   *ResolvedPackage
	Files      []string // 参与编译的源文件（绝对路径）
}

// Loader 包加载器
type Loader struct {
	Project    *Project // 可为 nil
	RootDir    string   // 项目根（standalone 无清单时为源文件目录）
	SourceFile string   // 入口源文件

	Target Target

	resolver *Resolver
	excludes []string

	used    map[string]*UsedPackage
	cache   map[string]*ResolvedPackage
	fileMap map[string][]string
}

// NewLoader 为项目创建加载器（startDir 必须能向上找到 nsoar.mod）。
func NewLoader(startDir string, opts LoaderOptions) (*Loader, error) {
	proj, err := FindProject(startDir)
	if err != nil {
		return nil, err
	}
	target := opts.Target
	if target.OS == "" && target.Arch == "" {
		target = DefaultTarget()
	}
	l := &Loader{
		Project:  proj,
		RootDir:  proj.RootDir,
		Target:   target,
		resolver: NewResolver(proj.Mod, proj.RootDir),
		excludes: proj.Mod.Excludes,
		used:     map[string]*UsedPackage{},
		cache:    map[string]*ResolvedPackage{},
		fileMap:  map[string][]string{},
	}
	l.resolver.Target = target
	return l, nil
}

// NewStandaloneLoader 为单文件编译创建加载器。
// 若源文件位于某个项目内，则沿用该项目的清单（内部包/依赖/排除生效）；
// 否则只提供标准库解析。
func NewStandaloneLoader(sourceFile string, opts LoaderOptions) *Loader {
	target := opts.Target
	if target.OS == "" && target.Arch == "" {
		target = DefaultTarget()
	}
	l := &Loader{
		SourceFile: sourceFile,
		RootDir:    filepath.Dir(sourceFile),
		Target:     target,
		used:       map[string]*UsedPackage{},
		cache:      map[string]*ResolvedPackage{},
		fileMap:    map[string][]string{},
	}
	if proj, err := FindProject(sourceFile); err == nil {
		l.Project = proj
		l.RootDir = proj.RootDir
		l.excludes = proj.Mod.Excludes
		l.resolver = NewResolver(proj.Mod, proj.RootDir)
	} else {
		l.resolver = NewResolver(nil, "")
	}
	l.resolver.Target = target
	return l
}

// Mod 项目清单（可为 nil）
func (l *Loader) Mod() *ModFile {
	if l.Project == nil {
		return nil
	}
	return l.Project.Mod
}

// IsStdlibSource 判断源文件是否属于标准库目录。
//
// 标准库是随编译器分发的**信任计算基（TCB）**：S5 静态边界门禁只强制
// 用户代码与项目内部包；标准库自身保留运行期边界检查（未证明的访问不
// 打 BoundsProven，codegen 仍发射检查）。见 MAL §3.9 与 08_array.md §12。
func (l *Loader) IsStdlibSource(path string) bool {
	if l == nil || l.resolver == nil || l.resolver.StdlibDir == "" {
		return false
	}
	rel, err := filepath.Rel(l.resolver.StdlibDir, path)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// ResolveImport 解析导入路径并记录使用情况。
func (l *Loader) ResolveImport(importPath, importerFile string) (*ResolvedPackage, error) {
	if rp, ok := l.cache[importPath]; ok {
		if rp.Type != PkgInternal {
			l.markUsed(rp)
		}
		return rp, nil
	}
	if importerFile == "" {
		importerFile = l.SourceFile
	}
	rp, err := l.resolver.Resolve(importPath, importerFile)
	if err != nil {
		return nil, err
	}
	l.cache[importPath] = rp
	if rp.Type != PkgInternal {
		l.markUsed(rp)
	}
	return rp, nil
}

func (l *Loader) markUsed(rp *ResolvedPackage) {
	if _, ok := l.used[rp.Import]; !ok {
		l.used[rp.Import] = &UsedPackage{ImportPath: rp.Import, Resolved: rp}
	}
}

// SourceFiles 返回包内参与本次构建的 .nsr 文件（按路径排序）。
func (l *Loader) SourceFiles(rp *ResolvedPackage) ([]string, error) {
	if files, ok := l.fileMap[rp.Dir]; ok {
		return files, nil
	}
	filter := PackageFileFilter{
		Excludes: l.excludes,
		Target:   l.Target,
		RootDir:  l.RootDir,
	}
	files, err := CollectPackageFiles(rp.Dir, filter)
	if err != nil {
		return nil, err
	}
	l.fileMap[rp.Dir] = files
	if u, ok := l.used[rp.Import]; ok {
		u.Files = files
	}
	return files, nil
}

// UsedPackages 返回本次构建使用的外部/标准库包（内部包不进锁）。
// 会计算每个包的校验和。
func (l *Loader) UsedPackages() ([]LockEntry, error) {
	names := make([]string, 0, len(l.used))
	for n := range l.used {
		names = append(names, n)
	}
	sort.Strings(names)
	entries := make([]LockEntry, 0, len(names))
	for _, n := range names {
		u := l.used[n]
		files, err := l.SourceFiles(u.Resolved)
		if err != nil {
			return nil, err
		}
		checksumFiles := append([]string(nil), files...)
		if modFile := filepath.Join(u.Resolved.Dir, "nsoar.mod"); fileExists(modFile) {
			checksumFiles = append(checksumFiles, modFile)
		}
		sum, err := ComputeChecksum(u.Resolved.Dir, checksumFiles)
		if err != nil {
			return nil, fmt.Errorf("计算包 '%s' 的校验和失败: %v", n, err)
		}
		entries = append(entries, LockEntry{
			Name:     n,
			Version:  u.Resolved.Version,
			Source:   u.Resolved.Source,
			Checksum: sum,
		})
	}
	return entries, nil
}

// LockPath 项目的锁文件路径
func (l *Loader) LockPath() string {
	if l.RootDir == "" {
		return ""
	}
	return filepath.Join(l.RootDir, "nsoar.lock")
}

// ReadLock 读取锁文件；不存在时返回 (nil, nil)。
func (l *Loader) ReadLock() (*LockFile, error) {
	path := l.LockPath()
	if path == "" {
		return nil, nil
	}
	if !fileExists(path) {
		return nil, nil
	}
	return ParseLockFile(path)
}

// VerifyLock 校验锁文件与本次解析结果是否一致。
func (l *Loader) VerifyLock() (*LockReport, error) {
	if l.RootDir == "" {
		return &LockReport{Issues: []LockIssue{{Kind: "锁文件不存在", Detail: "当前上下文没有项目根"}}}, nil
	}
	locked, err := l.ReadLock()
	if err != nil {
		return nil, err
	}
	actual, err := l.UsedPackages()
	if err != nil {
		return nil, err
	}
	if locked == nil {
		rep := &LockReport{}
		rep.Issues = append(rep.Issues, LockIssue{Kind: "锁文件不存在", Name: "nsoar.lock",
			Detail: "运行 nsoar build 生成，或使用 nsoar mod tidy"})
		for _, e := range actual {
			rep.Issues = append(rep.Issues, LockIssue{Kind: "未锁定", Name: e.Name,
				Detail: "锁文件不存在"})
		}
		return rep, nil
	}
	return CompareLock(locked, actual), nil
}

// WriteLock 根据本次使用情况写入 nsoar.lock（无项目根时报错）。
func (l *Loader) WriteLock() error {
	if l.RootDir == "" {
		return fmt.Errorf("没有项目根，无法写入 nsoar.lock")
	}
	entries, err := l.UsedPackages()
	if err != nil {
		return err
	}
	lf := &LockFile{LockVersion: LockVersion, Packages: entries}
	return lf.WriteFile(l.LockPath())
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// parentDirOf 返回文件所在目录。
func parentDirOf(path string) string { return filepath.Dir(path) }

// relPathSlash 返回 slash 分隔的相对路径。
func relPathSlash(base, target string) (string, error) {
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return "", err
	}
	return filepath.ToSlash(rel), nil
}
