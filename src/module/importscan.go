package module

import (
	"fmt"
	"os"
	"sort"
	"strings"

	"Nsoar/lexer"
	"Nsoar/parser"
)

// ============================================================================
// 仅解析的导入图扫描（tidy / update / verify / list 共用）
//
// 不做语义分析：读取 package 声明与顶层 import，递归跟进项目内部包。
// 扫描会经过 Loader，因此具备与编译一致的路径解析、版本选择与过滤规则。
// ============================================================================

// ImportRef 一条导入引用
type ImportRef struct {
	Path  string
	Alias string
	File  string // 绝对路径
	Line  int
}

// String 诊断可读形式
func (r ImportRef) String() string {
	alias := ""
	if r.Alias != "" {
		alias = " (别名 " + r.Alias + ")"
	}
	return fmt.Sprintf("%s:%d: %s%s", r.File, r.Line, r.Path, alias)
}

// FileDecl 文件级声明信息
type FileDecl struct {
	Path    string
	Package string
	Imports []ImportRef
}

// ImportGraph 导入图
type ImportGraph struct {
	Refs     []ImportRef
	Files    []string
	Packages map[string]*ResolvedPackage // 内部包：导入路径 → 解析结果
	Decls    []FileDecl
}

// ScanFileDecls 解析单个文件，返回包名与导入。
func ScanFileDecls(path string) (*FileDecl, error) {
	src, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("无法读取 %s: %v", path, err)
	}
	tokens := lexer.Tokenize(string(src), path)
	program, diags := parser.Parse(tokens, path)
	if diags != nil && diags.HasErrors() {
		msgs := make([]string, 0, 4)
		for _, d := range diags.Errors() {
			msgs = append(msgs, d.String())
		}
		return nil, fmt.Errorf("%s", joinLimited(msgs, 5))
	}
	if program == nil {
		return nil, fmt.Errorf("%s: 无法解析", path)
	}
	decl := &FileDecl{Path: path, Package: program.PackageName}
	for _, imp := range program.Imports {
		ref := ImportRef{Path: imp.Path, File: path, Line: imp.Pos.Line}
		if imp.Alias != nil {
			ref.Alias = imp.Alias.Value
		}
		decl.Imports = append(decl.Imports, ref)
	}
	return decl, nil
}


// LenientImports 宽松导入扫描结果（tidy/verify 用）。
// 未声明/不存在的外部导入不立即失败，而是收集到 Unresolved，供工具一次性报告。
type LenientImports struct {
	Refs          []ImportRef
	Decls         []FileDecl
	Files         []string
	Unresolved    []string                    // 无法解析的导入路径（去重、排序）
	ResolveErrors map[string]string           // 导入路径 → 错误文本
	Internal      map[string]*ResolvedPackage // 内部包
}

// ScanProjectImports 扫描项目全部源文件的导入（递归跟随内部包）。
//
// 严格版：任一导入解析失败即返回错误（对照宽松版 ScanImportsLenient）。
// 由测试 TestScanProjectImports / TestScanProjectPackageMismatch 覆盖。
func (l *Loader) ScanProjectImports() (*ImportGraph, error) {
	if l.Project == nil {
		return nil, fmt.Errorf("当前上下文不是项目（缺少 nsoar.mod）")
	}
	graph := &ImportGraph{Packages: map[string]*ResolvedPackage{}}
	filter := PackageFileFilter{Excludes: l.excludes, Target: l.Target, RootDir: l.RootDir}
	files, err := CollectSourceFiles(l.RootDir, filter)
	if err != nil {
		return nil, err
	}

	scannedDirs := map[string]bool{}
	queue := append([]string(nil), files...)
	seenFile := map[string]bool{}

	for len(queue) > 0 {
		file := queue[0]
		queue = queue[1:]
		if seenFile[file] {
			continue
		}
		seenFile[file] = true
		graph.Files = append(graph.Files, file)

		decl, err := ScanFileDecls(file)
		if err != nil {
			return nil, err
		}
		graph.Decls = append(graph.Decls, *decl)
		graph.Refs = append(graph.Refs, decl.Imports...)

		for _, ref := range decl.Imports {
			rp, err := l.ResolveImport(ref.Path, file)
			if err != nil {
				return nil, fmt.Errorf("%s:%d: 无法解析导入 %q: %v",
					file, ref.Line, ref.Path, err)
			}
			if rp.Type != PkgInternal {
				continue
			}
			if scannedDirs[rp.Dir] {
				continue
			}
			scannedDirs[rp.Dir] = true
			graph.Packages[ref.Path] = rp
			pkgFiles, err := l.SourceFiles(rp)
			if err != nil {
				return nil, err
			}
			queue = append(queue, pkgFiles...)
		}
	}
	sort.Strings(graph.Files)
	sort.Slice(graph.Refs, func(i, j int) bool {
		if graph.Refs[i].File != graph.Refs[j].File {
			return graph.Refs[i].File < graph.Refs[j].File
		}
		return graph.Refs[i].Line < graph.Refs[j].Line
	})
	return graph, nil
}

// ScanImportsLenient 扫描项目导入（递归跟进内部包；外部导入失败不中断）。
func (l *Loader) ScanImportsLenient() (*LenientImports, error) {
	if l.Project == nil || l.Mod() == nil {
		return nil, fmt.Errorf("当前上下文不是项目（缺少 nsoar.mod）")
	}
	modName := l.Mod().Name
	out := &LenientImports{
		ResolveErrors: map[string]string{},
		Internal:      map[string]*ResolvedPackage{},
	}
	filter := PackageFileFilter{Excludes: l.excludes, Target: l.Target, RootDir: l.RootDir}
	files, err := CollectSourceFiles(l.RootDir, filter)
	if err != nil {
		return nil, err
	}
	queue := append([]string(nil), files...)
	seenFile := map[string]bool{}
	scannedDirs := map[string]bool{}

	for len(queue) > 0 {
		file := queue[0]
		queue = queue[1:]
		if seenFile[file] {
			continue
		}
		seenFile[file] = true
		out.Files = append(out.Files, file)

		decl, err := ScanFileDecls(file)
		if err != nil {
			return nil, err
		}
		out.Decls = append(out.Decls, *decl)
		out.Refs = append(out.Refs, decl.Imports...)

		for _, ref := range decl.Imports {
			internal := strings.Contains(ref.Path, "/") &&
				strings.HasPrefix(ref.Path, modName+"/")
			rp, err := l.ResolveImport(ref.Path, file)
			if err != nil {
				if internal {
					return nil, fmt.Errorf("%s:%d: 无法解析内部包 %q: %v",
						file, ref.Line, ref.Path, err)
				}
				if _, ok := out.ResolveErrors[ref.Path]; !ok {
					out.ResolveErrors[ref.Path] = err.Error()
					out.Unresolved = append(out.Unresolved, ref.Path)
				}
				continue
			}
			if rp.Type != PkgInternal {
				continue
			}
			if scannedDirs[rp.Dir] {
				continue
			}
			scannedDirs[rp.Dir] = true
			out.Internal[ref.Path] = rp
			pkgFiles, err := l.SourceFiles(rp)
			if err != nil {
				return nil, err
			}
			queue = append(queue, pkgFiles...)
		}
	}
	sort.Strings(out.Files)
	sort.Strings(out.Unresolved)
	sort.Slice(out.Refs, func(i, j int) bool {
		if out.Refs[i].File != out.Refs[j].File {
			return out.Refs[i].File < out.Refs[j].File
		}
		return out.Refs[i].Line < out.Refs[j].Line
	})
	return out, nil
}


// ImportedPaths 返回导入图中的全部导入路径（去重、排序）。
func (g *ImportGraph) ImportedPaths() []string {
	seen := map[string]bool{}
	var out []string
	for _, r := range g.Refs {
		if seen[r.Path] {
			continue
		}
		seen[r.Path] = true
		out = append(out, r.Path)
	}
	sort.Strings(out)
	return out
}

// CheckPackageDecls 校验每个目录内的 package 声明一致，
// 且非 main 包名等于导入路径末段。返回所有问题。
func (l *Loader) CheckPackageDecls(graph *ImportGraph) []string {
	var problems []string
	byDir := map[string][]FileDecl{}
	for _, d := range graph.Decls {
		dir := parentDirOf(d.Path)
		byDir[dir] = append(byDir[dir], d)
	}
	dirs := make([]string, 0, len(byDir))
	for d := range byDir {
		dirs = append(dirs, d)
	}
	sort.Strings(dirs)
	for _, dir := range dirs {
		decls := byDir[dir]
		first := decls[0].Package
		for _, d := range decls[1:] {
			if d.Package != first {
				problems = append(problems, fmt.Sprintf(
					"%s: 包名 '%s' 与同目录其他文件的 '%s' 不一致", d.Path, d.Package, first))
			}
		}
		if first == "" || first == "main" {
			continue
		}
		if expected := l.expectedPackageName(dir); expected != "" && first != expected {
			problems = append(problems, fmt.Sprintf(
				"%s: 包名 '%s' 与目录/导入路径末段 '%s' 不一致", decls[0].Path, first, expected))
		}
	}
	return problems
}

// expectedPackageName 根据目录相对项目根的位置推断期望包名。
func (l *Loader) expectedPackageName(dir string) string {
	if l.RootDir == "" {
		return ""
	}
	rel, err := relPathSlash(l.RootDir, dir)
	if err != nil || rel == "." || rel == "" {
		return ""
	}
	return pathBase(rel)
}

func joinLimited(msgs []string, max int) string {
	if len(msgs) <= max {
		out := ""
		for i, m := range msgs {
			if i > 0 {
				out += "; "
			}
			out += m
		}
		return out
	}
	out := ""
	for i := 0; i < max; i++ {
		if i > 0 {
			out += "; "
		}
		out += msgs[i]
	}
	return out + fmt.Sprintf("（另有 %d 条错误）", len(msgs)-max)
}
