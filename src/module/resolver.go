package module

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// ============================================================================
// Import 路径解析器 — 统一路径解析逻辑
//
// 路径规则（禁止相对路径，docs/语言设计/package/README.md §3）：
//   无斜杠        → 标准库    "fmt"                → pkg/std/fmt/<version>/
//   模块名/子路径  → 项目内部  "myproject/utils"    → 项目根/utils/
//   其他带斜杠     → 外部库    "github.com/user/pkg" → pkg/deps/...（需在清单声明）
//
// 外部依赖目录优先级：项目根 pkg/deps → 编译器安装目录 pkg/deps → NSOAR_PATH。
// ============================================================================

// PackageType 包类型
type PackageType int

const (
	PkgStdlib   PackageType = iota // 标准库
	PkgInternal                    // 项目内部包
	PkgExternal                    // 外部库
)

func (t PackageType) String() string {
	switch t {
	case PkgStdlib:
		return "stdlib"
	case PkgInternal:
		return "internal"
	case PkgExternal:
		return "external"
	}
	return "unknown"
}

// ResolvedPackage 解析结果
type ResolvedPackage struct {
	Type       PackageType
	Dir        string // 包目录路径（含版本目录）
	Name       string // 包名（目录末段，用于包声明一致性校验）
	Version    string // 选中版本（内部包为模块版本；无版本目录时为空）
	Source     string // stdlib / local / internal
	BaseDir    string // 包根目录（未进入版本子目录）
	Import     string // 原始导入路径
	Canonical  string // 替换后的规范路径（无替换时等于 Import）
	ModuleRoot string // 所属模块根目录（内部包为项目根；标准库为空）
}

// Resolver 带项目上下文的解析器。
type Resolver struct {
	Mod         *ModFile // 可为 nil（单文件模式）
	ModDir      string   // 项目根目录（nsoar.mod 所在目录），可为空
	StdlibDir   string   // 标准库根（已定位）
	ProjectDeps string   // 项目根 pkg/deps
	GlobalDeps  []string // 编译器全局 pkg/deps 候选
	Target      Target
}

// NewResolver 创建解析器；mod 可为 nil，modDir 为项目根。
func NewResolver(mod *ModFile, modDir string) *Resolver {
	r := &Resolver{Mod: mod, ModDir: modDir, Target: DefaultTarget()}
	if modDir != "" {
		r.ProjectDeps = filepath.Join(modDir, "pkg", "deps")
	}
	r.StdlibDir = findStdlibDirIn(modDir)
	r.GlobalDeps = globalDepsDirs()
	return r
}

// Resolve 解析 import 路径。
// importerFile 用于在未设置 ModDir 时定位项目根；可为空。
func (r *Resolver) Resolve(importPath, importerFile string) (*ResolvedPackage, error) {
	return r.resolveDepth(importPath, importerFile, 0)
}

func (r *Resolver) resolveDepth(importPath, importerFile string, depth int) (*ResolvedPackage, error) {
	if err := ValidateImportPath(importPath); err != nil {
		return nil, fmt.Errorf("非法导入路径 '%s': %v", importPath, err)
	}
	if depth > 8 {
		return nil, fmt.Errorf("替换链过深（可能存在循环替换）: %s", importPath)
	}
	if importPath == "main" {
		return nil, fmt.Errorf("不能导入 'main' 包")
	}

	// 替换：使用替换目标的目录，但保留原始导入路径的记录
	canonical := importPath
	forceVersion := ""
	if r.Mod != nil {
		if target, ok := r.Mod.Replacements[importPath]; ok {
			path, ver, err := ParseReplacementTarget(target)
			if err != nil {
				return nil, fmt.Errorf("替换 '%s' 非法: %v", importPath, err)
			}
			canonical = path
			forceVersion = ver
			if err := ValidateImportPath(canonical); err != nil {
				return nil, fmt.Errorf("替换 '%s' 的目标 '%s' 非法: %v", importPath, canonical, err)
			}
		}
	}

	// 无斜杠 → 标准库（替换目标可能带斜杠，按带斜杠规则处理）
	if !strings.Contains(canonical, "/") {
		pkg, err := r.resolveStdlib(canonical, forceVersion)
		if err != nil {
			return nil, err
		}
		pkg.Import = importPath
		pkg.Canonical = canonical
		return pkg, nil
	}

	parts := strings.SplitN(canonical, "/", 2)
	firstSegment := parts[0]

	// 标准库**子包**：`impt "soar/css"` → pkg/std/soar/<version>/css/
	// （第一个斜杠前是标准库包名）。标准库可以按功能拆子包，用户既能
	// `impt "soar"` 用总库，也能只拉 `impt "soar/css"` 用独立子库。
	// 判定放在「内部包」之前：标准库包名不会与项目模块名撞（模块名禁止
	// 与标准库同名，见 mod 校验）。
	if pkg, err := r.resolveStdlibSub(canonical, forceVersion); err == nil {
		pkg.Import = importPath
		pkg.Canonical = canonical
		return pkg, nil
	}

	// 模块名前缀 → 项目内部包
	if r.Mod != nil && r.Mod.Name != "" && firstSegment == r.Mod.Name {
		if forceVersion != "" {
			return nil, fmt.Errorf("内部包 '%s' 不能指定版本 '%s'", canonical, forceVersion)
		}
		pkg, err := r.resolveInternal(canonical, importerFile)
		if err != nil {
			return nil, err
		}
		pkg.Import = importPath
		pkg.Canonical = canonical
		return pkg, nil
	}

	// 其余 → 外部库（替换目标不需要在 [dependencies] 中声明）
	pkg, err := r.resolveExternal(canonical, forceVersion, canonical != importPath)
	if err != nil {
		return nil, err
	}
	pkg.Import = importPath
	pkg.Canonical = canonical
	return pkg, nil
}

// resolveStdlibSub 解析标准库**子包**导入（`soar/css`、`soar/canvas` 等）。
//
// 布局：pkg/std/<包>/<版本>/<子路径>/
//   - 首段必须是标准库包名（pkg/std/<首段> 存在）；
//   - 子路径（可多层）必须在版本目录下存在同名子目录，且该目录有 .nsr；
//   - 子包名（导入路径末段）= 目录末段（既有包名一致性规则照旧）。
//
// 找不到就返回 error，由调用方继续走「内部包 / 外部包」分支——这样
// 「标准库包名恰好和项目模块名相同」的极端情形仍能回退到内部包解析。
func (r *Resolver) resolveStdlibSub(importPath, forceVersion string) (*ResolvedPackage, error) {
	if r.StdlibDir == "" {
		return nil, fmt.Errorf("未找到标准库目录")
	}
	slash := strings.IndexByte(importPath, '/')
	if slash <= 0 {
		return nil, fmt.Errorf("不是标准库子包路径")
	}
	rootName := importPath[:slash]
	sub := importPath[slash+1:]
	pkgBaseDir := filepath.Join(r.StdlibDir, rootName)
	if !isDir(pkgBaseDir) {
		return nil, fmt.Errorf("标准库包 '%s' 不存在", rootName)
	}
	constraint := Constraint{Kind: ConstraintLatest, Raw: "latest"}
	if forceVersion != "" {
		c, err := ParseConstraint(forceVersion)
		if err != nil {
			return nil, fmt.Errorf("标准库包 '%s': %v", rootName, err)
		}
		constraint = c
	} else if r.Mod != nil {
		if c, ok := r.Mod.Dependencies[rootName]; ok {
			parsed, err := ParseConstraint(c)
			if err != nil {
				return nil, fmt.Errorf("标准库包 '%s' 的版本约束非法: %v", rootName, err)
			}
			constraint = parsed
		}
	}
	ver, dir, found, err := SelectVersionDir(pkgBaseDir, constraint)
	if err != nil {
		return nil, fmt.Errorf("标准库包 '%s': %v", rootName, err)
	}
	root := pkgBaseDir
	versionStr := ""
	if found {
		root = dir
		versionStr = ver.String()
	}
	subDir := filepath.Join(root, filepath.FromSlash(sub))
	if !isDir(subDir) {
		return nil, fmt.Errorf("标准库子包 '%s' 不存在（查找路径: %s）", importPath, subDir)
	}
	if !hasNsrFiles(subDir) {
		return nil, fmt.Errorf("标准库子包 '%s' 的目录没有 .nsr 文件（%s）", importPath, subDir)
	}
	return &ResolvedPackage{
		Type:    PkgStdlib,
		Dir:     subDir,
		BaseDir: pkgBaseDir,
		Name:    pathBase(sub),
		Version: versionStr,
		Source:  LockSourceStdlib,
	}, nil
}

// hasNsrFiles 目录下是否有 .nsr 文件（不递归）。
func hasNsrFiles(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".nsr") {
			return true
		}
	}
	return false
}

// resolveStdlib 解析标准库路径。
func (r *Resolver) resolveStdlib(name, forceVersion string) (*ResolvedPackage, error) {
	if r.StdlibDir == "" {
		return nil, fmt.Errorf("未找到标准库目录（期望 pkg/std）")
	}
	pkgBaseDir := filepath.Join(r.StdlibDir, name)
	if !isDir(pkgBaseDir) {
		return nil, fmt.Errorf("标准库包 '%s' 不存在（查找路径: %s）", name, pkgBaseDir)
	}
	constraint := Constraint{Kind: ConstraintLatest, Raw: "latest"}
	if forceVersion != "" {
		c, err := ParseConstraint(forceVersion)
		if err != nil {
			return nil, fmt.Errorf("标准库包 '%s': %v", name, err)
		}
		constraint = c
	} else if r.Mod != nil {
		if c, ok := r.Mod.Dependencies[name]; ok {
			parsed, err := ParseConstraint(c)
			if err != nil {
				return nil, fmt.Errorf("标准库包 '%s' 的版本约束非法: %v", name, err)
			}
			constraint = parsed
		}
	}
	ver, dir, found, err := SelectVersionDir(pkgBaseDir, constraint)
	if err != nil {
		return nil, fmt.Errorf("标准库包 '%s': %v", name, err)
	}
	if !found {
		// 无版本目录 → 扁平布局
		return &ResolvedPackage{
			Type: PkgStdlib, Dir: pkgBaseDir, BaseDir: pkgBaseDir, Name: name,
			Source: LockSourceStdlib,
		}, nil
	}
	return &ResolvedPackage{
		Type: PkgStdlib, Dir: dir, BaseDir: pkgBaseDir, Name: name,
		Version: ver.String(), Source: LockSourceStdlib,
	}, nil
}

// resolveInternal 解析项目内部包路径。
func (r *Resolver) resolveInternal(importPath, importerFile string) (*ResolvedPackage, error) {
	if r.ModDir == "" {
		modFile, err := FindModFileFromSource(importerFile)
		if err != nil {
			return nil, fmt.Errorf("未找到项目根（nsoar.mod）: %v", err)
		}
		r.ModDir = filepath.Dir(modFile)
	}
	subPath := strings.TrimPrefix(importPath, r.Mod.Name)
	subPath = strings.TrimPrefix(subPath, "/")
	if subPath == "" {
		return nil, fmt.Errorf("导入 '%s' 指向模块根，缺少包路径", importPath)
	}
	pkgDir := filepath.Join(r.ModDir, filepath.FromSlash(subPath))
	if !isDir(pkgDir) {
		return nil, fmt.Errorf("项目内部包 '%s' 不存在（查找路径: %s）", importPath, pkgDir)
	}
	pkgName := pathBase(subPath)
	version := ""
	if r.Mod != nil {
		version = r.Mod.Version
	}
	return &ResolvedPackage{
		Type: PkgInternal, Dir: pkgDir, BaseDir: pkgDir, Name: pkgName,
		Version: version, Source: "internal", ModuleRoot: r.ModDir,
	}, nil
}

// resolveExternal 解析外部库路径。
// allowUndeclared 用于替换目标：替换本身即声明，无需重复出现在 [dependencies]。
func (r *Resolver) resolveExternal(importPath, forceVersion string, allowUndeclared bool) (*ResolvedPackage, error) {
	if r.Mod == nil {
		return nil, fmt.Errorf("外部包 '%s' 需要 nsoar.mod 才能解析", importPath)
	}
	constraintText, declared := r.Mod.Dependencies[importPath]
	constraint := Constraint{Kind: ConstraintLatest, Raw: "latest"}
	var err error
	switch {
	case declared:
		constraint, err = ParseConstraint(constraintText)
		if err != nil {
			return nil, fmt.Errorf("外部包 '%s' 的版本约束非法: %v", importPath, err)
		}
	case !allowUndeclared:
		return nil, fmt.Errorf("外部包 '%s' 未在 nsoar.mod 的 [dependencies] 中声明（运行 nsoar mod add %s）", importPath, importPath)
	}
	if forceVersion != "" {
		c, err := ParseConstraint(forceVersion)
		if err != nil {
			return nil, fmt.Errorf("外部包 '%s': %v", importPath, err)
		}
		constraint = c
	}

	bases := r.depsBases()
	var searched []string
	var lastErr error
	for _, base := range bases {
		pkgBaseDir := filepath.Join(base, filepath.FromSlash(importPath))
		if !isDir(pkgBaseDir) {
			searched = append(searched, pkgBaseDir)
			continue
		}
		ver, dir, found, err := SelectVersionDir(pkgBaseDir, constraint)
		if err != nil {
			lastErr = err
			searched = append(searched, pkgBaseDir)
			continue
		}
		if !found {
			return &ResolvedPackage{
				Type: PkgExternal, Dir: pkgBaseDir, BaseDir: pkgBaseDir,
				Name: pathBase(importPath), Source: LockSourceLocal, ModuleRoot: base,
			}, nil
		}
		return &ResolvedPackage{
			Type: PkgExternal, Dir: dir, BaseDir: pkgBaseDir,
			Name: pathBase(importPath), Version: ver.String(),
			Source: LockSourceLocal, ModuleRoot: base,
		}, nil
	}
	if lastErr != nil {
		return nil, fmt.Errorf("外部包 '%s': %v", importPath, lastErr)
	}
	if len(searched) == 0 {
		// 一个候选根都没有：说清楚「没有依赖目录」，而不是给一句空的已查找列表
		return nil, fmt.Errorf("外部包 '%s' 不存在（未找到任何 pkg/deps 目录：项目根、编译器安装目录与 NSOAR_PATH 均无）", importPath)
	}
	return nil, fmt.Errorf("外部包 '%s' 不存在（已查找: %s）", importPath, strings.Join(searched, ", "))
}

func (r *Resolver) depsBases() []string {
	var bases []string
	if r.ProjectDeps != "" && isDir(r.ProjectDeps) {
		bases = append(bases, r.ProjectDeps)
	}
	bases = append(bases, r.GlobalDeps...)
	return bases
}

// Resolve 兼容旧接口：使用给定模块名与源文件定位项目。
func Resolve(importPath, modName, sourceFile string) (*ResolvedPackage, error) {
	modDir := ""
	mod := &ModFile{Name: modName, Dependencies: map[string]string{}, Replacements: map[string]string{}}
	if sourceFile != "" {
		if mf, err := FindModFileFromSource(sourceFile); err == nil {
			modDir = filepath.Dir(mf)
			if parsed, err := ParseModFile(mf); err == nil {
				mod = parsed
			} else if modName != "" {
				mod.Name = modName
			}
		}
	}
	if modName != "" {
		mod.Name = modName
	}
	r := NewResolver(mod, modDir)
	return r.Resolve(importPath, sourceFile)
}

// ----------------------------------------------------------------------------
// 目录查找
// ----------------------------------------------------------------------------

// findStdlibDirIn 查找标准库目录（可带项目根以支持项目内镜像）。
// 顺序：项目根 pkg/std → pkg/stdlib → 编译器安装目录 → 源码树 → NSOAR_PATH → 向上查找。
func findStdlibDirIn(projectRoot string) string {
	candidates := []string{}
	if projectRoot != "" {
		candidates = append(candidates,
			filepath.Join(projectRoot, "pkg", "std"),
			filepath.Join(projectRoot, "pkg", "stdlib"))
	}
	if exePath, err := os.Executable(); err == nil {
		exeDir := filepath.Dir(exePath)
		candidates = append(candidates,
			// 安装布局：<根>/bin/nsoar.exe → <根>/pkg/std
			filepath.Join(exeDir, "..", "pkg", "std"),
			filepath.Join(exeDir, "..", "pkg", "stdlib"),
			filepath.Join(exeDir, "pkg", "std"),
			filepath.Join(exeDir, "pkg", "stdlib"),
			// 标准布局：编译器与 Nsoar/pkg/std 同根
			filepath.Join(exeDir, "Nsoar", "pkg", "std"),
			filepath.Join(exeDir, "Nsoar", "pkg", "stdlib"))
	}
	if env := os.Getenv("NSOAR_PATH"); env != "" {
		candidates = append(candidates,
			filepath.Join(env, "pkg", "std"),
			filepath.Join(env, "pkg", "stdlib"))
	}
	for _, rel := range []string{"pkg/std", "pkg/stdlib"} {
		if d := findInSourceTree(rel); d != "" {
			candidates = append(candidates, d)
		}
	}
	if cwd, err := os.Getwd(); err == nil {
		dir := cwd
		for i := 0; i < 8; i++ {
			candidates = append(candidates,
				filepath.Join(dir, "pkg", "std"),
				filepath.Join(dir, "pkg", "stdlib"),
				filepath.Join(dir, "Nsoar", "pkg", "std"),
				filepath.Join(dir, "Nsoar", "pkg", "stdlib"))
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
			dir = parent
		}
	}
	seen := map[string]bool{}
	for _, c := range candidates {
		if seen[c] {
			continue
		}
		seen[c] = true
		if isDir(c) {
			return c
		}
	}
	return ""
}

// globalDepsDirs 编译器全局外部库目录候选（按优先级）。
func globalDepsDirs() []string {
	var dirs []string
	if exePath, err := os.Executable(); err == nil {
		exeDir := filepath.Dir(exePath)
		dirs = append(dirs,
			filepath.Join(exeDir, "pkg", "deps"),
			filepath.Join(exeDir, "Nsoar", "pkg", "deps"))
	}
	if env := os.Getenv("NSOAR_PATH"); env != "" {
		dirs = append(dirs, filepath.Join(env, "pkg", "deps"))
	}
	var out []string
	seen := map[string]bool{}
	for _, d := range dirs {
		if seen[d] || !isDir(d) {
			continue
		}
		seen[d] = true
		out = append(out, d)
	}
	return out
}

// findInSourceTree 在源码树中查找目录
func findInSourceTree(relPath string) string {
	_, filename, _, _ := runtime.Caller(0)
	dir := filepath.Dir(filename)

	for i := 0; i < 10; i++ {
		candidate := filepath.Join(dir, relPath)
		if isDir(candidate) {
			return candidate
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return ""
}

// isDir 检查路径是否是目录
func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func pathBase(p string) string {
	p = strings.TrimSuffix(p, "/")
	if idx := strings.LastIndex(p, "/"); idx >= 0 {
		return p[idx+1:]
	}
	return p
}
