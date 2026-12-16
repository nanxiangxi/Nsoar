package mod

import (
	"Nsoar/cli"
	"Nsoar/module"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
)

// runVerify 全面校验项目（清单/约束/锁/校验和/包名/循环/过滤规则）。
func runVerify(args []string) error {
	if len(args) > 0 {
		return cli.UsageError("用法: nsoar mod verify")
	}
	loader, proj, err := openProject()
	if err != nil {
		// openProject 已把清单诊断包进错误
		return cli.Coded(cli.ExitVerify, err)
	}

	var problems []string
	add := func(format string, a ...interface{}) {
		problems = append(problems, fmt.Sprintf(format, a...))
	}

	// 1. 清单字段与排除模式
	mod := proj.Mod
	if mod.Version != "" {
		if _, err := module.ParseVersion(mod.Version); err != nil {
			add("清单 version 非法: %v", err)
		}
	}
	for _, p := range mod.Excludes {
		if err := module.ValidateExcludePattern(p); err != nil {
			add("排除模式非法: %v", err)
		}
	}
	for _, path := range sortedModKeys(mod.Replacements) {
		_, ver, err := module.ParseReplacementTarget(mod.Replacements[path])
		if err != nil {
			add("替换 '%s' 非法: %v", path, err)
			continue
		}
		if ver != "" {
			if _, err := module.ParseVersion(ver); err != nil {
				add("替换 '%s' 的版本非法: %v", path, err)
			}
		}
		// 解析**原始导入路径**（而非目标）：这样替换表本身会生效，
		// 校验的是「代码里写 import "x/y" 时能否真的落到某个目录」。
		if _, err := module.NewResolver(copyMod(mod), proj.RootDir).Resolve(path, ""); err != nil {
			add("替换 '%s' 的目标无法解析: %v", path, err)
		}
	}

	// 1.1 声明的依赖是否真的可解析（本地存在 + 版本约束有解）
	for _, p := range checkDeclaredDeps(mod, proj.RootDir) {
		add("%s", p)
	}

	// 2. 导入图（宽松扫描，收集所有无法解析的导入）
	graph, err := loader.ScanImportsLenient()
	if err != nil {
		add("扫描导入失败: %v", err)
		return verifyResult(problems)
	}
	for _, p := range graph.Unresolved {
		add("无法解析导入 '%s': %s", p, graph.ResolveErrors[p])
	}

	// 3. 包名一致性（同目录一致 + 与导入路径末段一致）
	importGraph := &module.ImportGraph{Decls: graph.Decls, Files: graph.Files, Packages: graph.Internal}
	for _, p := range loader.CheckPackageDecls(importGraph) {
		add("%s", p)
	}

	// 4. 循环依赖
	for _, cycle := range findImportCycles(loader, graph) {
		add("包循环依赖: %s", cycle)
	}

	// 5. 锁文件与校验和
	rep, err := loader.VerifyLock()
	if err != nil {
		add("锁文件校验失败: %v", err)
	} else if !rep.OK() {
		for _, issue := range rep.Issues {
			add("锁: %s", issue.String())
		}
	}

	return verifyResult(problems)
}

func verifyResult(problems []string) error {
	if len(problems) == 0 {
		cli.PrintSuccess("校验通过\n")
		return nil
	}
	sort.Strings(problems)
	var b strings.Builder
	b.WriteString("发现 ")
	b.WriteString(fmt.Sprintf("%d", len(problems)))
	b.WriteString(" 个问题:\n")
	for _, p := range problems {
		b.WriteString("  - ")
		b.WriteString(p)
		b.WriteString("\n")
	}
	return cli.Errorf(cli.ExitVerify, "%s", strings.TrimRight(b.String(), "\n"))
}

// checkDeclaredDeps 校验清单 [dependencies] 里每条声明是否真的能解析。
//
// 此前 verify 只比对锁文件，声明了不存在的包要等到编译时才报错——那正是
// 「清单声明了却不校验」的老问题。这里把声明本身也走一遍解析器：
//   - 内部包：项目根下目录必须存在（版本目录约束不适用）
//   - 标准库：pkg/std 下包必须存在，版本约束必须有解
//   - 外部包：pkg/deps 下必须存在，版本约束必须有解
//
// 只检查声明，不检查「声明了但没用到」（那是 tidy 的职责）。
func checkDeclaredDeps(mod *module.ModFile, rootDir string) []string {
	var problems []string
	resolver := module.NewResolver(copyMod(mod), rootDir)
	for _, path := range sortedModKeys(mod.Dependencies) {
		constraint := mod.Dependencies[path]
		rp, err := resolver.Resolve(path, "")
		if err != nil {
			problems = append(problems, fmt.Sprintf("依赖 '%s' 无法解析: %v", path, err))
			continue
		}
		// 内部包解析到目录即算通过；标准库/外部包还需核对选中的版本
		// 确实满足约束（resolveStdlib 在无版本目录时走扁平布局，此时不核对）。
		if rp.Type == module.PkgInternal {
			continue
		}
		if rp.Version == "" {
			continue
		}
		c, err := module.ParseConstraint(constraint)
		if err != nil {
			continue // 约束语法错误已由清单解析阶段报告
		}
		v, err := module.ParseVersion(rp.Version)
		if err != nil {
			continue
		}
		if !c.Satisfies(v) {
			problems = append(problems, fmt.Sprintf(
				"依赖 '%s' 选中版本 %s 不满足约束 %s", path, rp.Version, constraint))
		}
	}
	return problems
}

// sortedModKeys 返回 map 的有序键（诊断输出稳定）。
func sortedModKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// findImportCycles 在内部包导入图中查找环（按目录 DFS）。
func findImportCycles(loader *module.Loader, graph *module.LenientImports) []string {
	// 文件 → 所在目录；目录 → 排序后的导入目录
	edges := map[string]map[string]bool{}
	display := map[string]string{}
	addNode := func(dir string) {
		if _, ok := edges[dir]; !ok {
			edges[dir] = map[string]bool{}
			rel, err := filepath.Rel(loader.RootDir, dir)
			if err != nil {
				rel = dir
			}
			display[dir] = filepath.ToSlash(rel)
		}
	}
	for _, decl := range graph.Decls {
		fromDir := filepath.Dir(decl.Path)
		addNode(fromDir)
		for _, ref := range decl.Imports {
			rp, err := loader.ResolveImport(ref.Path, decl.Path)
			if err != nil || rp.Type != module.PkgInternal {
				continue
			}
			addNode(rp.Dir)
			edges[fromDir][rp.Dir] = true
		}
	}

	const (
		white = 0
		gray  = 1
		black = 2
	)
	color := map[string]int{}
	var stack []string
	var cycles []string
	var dfs func(dir string)
	dfs = func(dir string) {
		color[dir] = gray
		stack = append(stack, dir)
		targets := make([]string, 0, len(edges[dir]))
		for t := range edges[dir] {
			targets = append(targets, t)
		}
		sort.Strings(targets)
		for _, next := range targets {
			switch color[next] {
			case white:
				dfs(next)
			case gray:
				// 找到环：从栈中 next 的位置开始
				start := 0
				for i, d := range stack {
					if d == next {
						start = i
						break
					}
				}
				var names []string
				for _, d := range stack[start:] {
					names = append(names, display[d])
				}
				names = append(names, display[next])
				cycles = append(cycles, strings.Join(names, " → "))
			}
		}
		stack = stack[:len(stack)-1]
		color[dir] = black
	}
	dirs := make([]string, 0, len(edges))
	for d := range edges {
		dirs = append(dirs, d)
	}
	sort.Strings(dirs)
	for _, d := range dirs {
		if color[d] == white {
			dfs(d)
		}
	}
	// 去重（同一环可能从多个入口发现）
	seen := map[string]bool{}
	var out []string
	for _, c := range cycles {
		if seen[c] {
			continue
		}
		seen[c] = true
		out = append(out, c)
	}
	return out
}
