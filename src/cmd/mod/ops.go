package mod

import (
	"Nsoar/cli"
	"Nsoar/module"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// runInit 初始化模块：nsoar mod init [name]
func runInit(args []string) error {
	if len(args) > 1 {
		return cli.UsageError("用法: nsoar mod init [name]")
	}
	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("无法获取当前目录: %v", err)
	}
	modPath := filepath.Join(cwd, "nsoar.mod")
	if _, err := os.Stat(modPath); err == nil {
		return cli.Errorf(cli.ExitGeneral, "nsoar.mod 已存在（%s）", modPath)
	}

	name := ""
	if len(args) == 1 {
		name = args[0]
	} else {
		name = filepath.Base(filepath.Clean(cwd))
	}
	if err := module.ValidateModuleName(name); err != nil {
		return cli.UsageError("%v", err)
	}

	mod := module.NewModFile()
	mod.Name = name
	mod.Version = "0.1.0"
	mod.Nsoar = module.LanguageVersion() // 固定语言线（如 "0.1"），跨 dev 构建稳定
	if err := mod.WriteFile(modPath); err != nil {
		return fmt.Errorf("无法创建 nsoar.mod: %v", err)
	}

	mainFile := filepath.Join(cwd, "main.nsr")
	if _, err := os.Stat(mainFile); os.IsNotExist(err) {
		content := "package main\n\nimpt \"fmt\"\n\nfn main()\n{\n    fmt.Println(\"Hello, " + name + "!\")\n}\n"
		if err := os.WriteFile(mainFile, []byte(content), 0644); err != nil {
			return fmt.Errorf("无法创建 main.nsr: %v", err)
		}
	}

	cli.PrintSuccess("模块 '%s' 初始化完成\n", name)
	cli.PrintInfo("  %s\n", modPath)
	cli.PrintInfo("\n运行 'nsoar build' 编译项目\n")
	return nil
}

// runAdd 添加依赖：nsoar mod add <path>[@constraint]...
func runAdd(args []string) error {
	if len(args) == 0 {
		return cli.UsageError("用法: nsoar mod add <path>[@constraint] [more...]")
	}
	loader, proj, err := openProject()
	if err != nil {
		return err
	}
	mod := copyMod(proj.Mod)
	remoteSeen := map[string]string{}

	for _, spec := range args {
		path, constraint := splitDepSpec(spec)
		if err := module.ValidateImportPath(path); err != nil {
			return cli.UsageError("非法依赖路径 '%s': %v", path, err)
		}
		if _, err := module.ParseConstraint(constraint); err != nil {
			return cli.UsageError("依赖 '%s' 的版本约束非法: %v", path, err)
		}
		// 远程依赖：下载自身与 nsoar.mod 声明的传递依赖。
		if isRemoteDependency(path) {
			sel, err := fetchRemoteClosure(proj.RootDir, path, constraint, 0, remoteSeen)
			if err != nil {
				return cli.Errorf(cli.ExitDependency, "下载依赖 '%s' 失败: %v", path, err)
			}
			ver := sel[path]
			cli.PrintInfo("已下载 %s@%s\n", path, ver)
			for dep, dv := range sel {
				if dep == path {
					continue
				}
				if _, exists := mod.Dependencies[dep]; !exists {
					mod.Dependencies[dep] = dv
					cli.PrintInfo("  传递依赖: %s = %s\n", dep, dv)
				}
			}
		}
		// 离线校验：本地是否真的能解析到满足约束的版本
		probe := copyMod(mod)
		probe.Dependencies[path] = constraint
		resolver := module.NewResolver(probe, proj.RootDir)
		if _, err := resolver.Resolve(path, ""); err != nil {
			return cli.Errorf(cli.ExitDependency, "无法添加依赖 '%s': %v", path, err)
		}
		if old, ok := mod.Dependencies[path]; ok && old == constraint {
			cli.PrintInfo("依赖 '%s' 已存在（%s），未修改\n", path, constraint)
			continue
		}
		mod.Dependencies[path] = constraint
		cli.PrintSuccess("添加依赖: %s = %s\n", path, constraint)
	}

	if err := writeMod(proj, mod); err != nil {
		return err
	}
	newLoader, err := reloadLoader(proj.RootDir)
	if err != nil {
		return err
	}
	if err := updateLock(newLoader); err != nil {
		return cli.Errorf(cli.ExitLock, "更新 nsoar.lock 失败: %v", err)
	}
	_ = loader
	return nil
}

// runRemove 移除依赖：nsoar mod remove <path>...
func runRemove(args []string) error {
	if len(args) == 0 {
		return cli.UsageError("用法: nsoar mod remove <path> [more...]")
	}
	_, proj, err := openProject()
	if err != nil {
		return err
	}
	mod := copyMod(proj.Mod)
	changed := false
	for _, path := range args {
		if _, ok := mod.Dependencies[path]; !ok {
			cli.PrintWarning("依赖 '%s' 不在清单中\n", path)
			continue
		}
		delete(mod.Dependencies, path)
		delete(mod.Replacements, path)
		changed = true
		cli.PrintSuccess("移除依赖: %s\n", path)
	}
	if !changed {
		return nil
	}
	if err := writeMod(proj, mod); err != nil {
		return err
	}
	newLoader, err := reloadLoader(proj.RootDir)
	if err != nil {
		return err
	}
	if err := updateLock(newLoader); err != nil {
		return err
	}
	// 仍被导入的已移除依赖会导致构建失败，给出提示
	if graph, err := newLoader.ScanImportsLenient(); err == nil && len(graph.Unresolved) > 0 {
		cli.PrintWarning("仍有导入无法解析: %s（运行 nsoar mod tidy 查看）\n",
			strings.Join(graph.Unresolved, ", "))
	}
	return nil
}

// runUpdate 重新选择本地最高满足版本：nsoar mod update [path...]
func runUpdate(args []string) error {
	loader, proj, err := openProject()
	if err != nil {
		return err
	}
	targets := args
	if len(targets) == 0 {
		for path := range proj.Mod.Dependencies {
			targets = append(targets, path)
		}
		sort.Strings(targets)
	}
	for _, path := range targets {
		constraintText, ok := proj.Mod.Dependencies[path]
		if !ok {
			return cli.UsageError("依赖 '%s' 不在清单中", path)
		}
		constraint, err := module.ParseConstraint(constraintText)
		if err != nil {
			return cli.UsageError("依赖 '%s' 的版本约束非法: %v", path, err)
		}
		rp, err := loader.ResolveImport(path, "")
		if err != nil {
			return cli.Errorf(cli.ExitDependency, "无法解析依赖 '%s': %v", path, err)
		}
		cli.PrintInfo("%s: 约束 %s → 选中 %s（%s）\n",
			path, constraint.String(), displayVersion(rp.Version), rp.Source)
	}
	if err := updateLock(loader); err != nil {
		return cli.Errorf(cli.ExitLock, "更新 nsoar.lock 失败: %v", err)
	}
	cli.PrintSuccess("nsoar.lock 已更新\n")
	return nil
}

// runTidy 依据导入补齐/清理依赖并重写锁。
func runTidy(args []string) error {
	if len(args) > 0 {
		return cli.UsageError("用法: nsoar mod tidy")
	}
	loader, proj, err := openProject()
	if err != nil {
		return err
	}
	graph, err := loader.ScanImportsLenient()
	if err != nil {
		return fmt.Errorf("扫描导入失败: %v", err)
	}

	requiredExternal, requiredStdlib := requiredDeps(graph, proj.Mod.Name)
	mod := copyMod(proj.Mod)
	changed := false
	// 补齐缺失的外部依赖（标准库隐式可用，不强行加入清单）
	for path := range requiredExternal {
		if _, ok := mod.Dependencies[path]; ok {
			continue
		}
		mod.Dependencies[path] = "latest"
		changed = true
		cli.PrintSuccess("补齐依赖: %s = latest\n", path)
	}
	// 移除未使用的依赖
	for path := range mod.Dependencies {
		if requiredExternal[path] || requiredStdlib[path] {
			continue
		}
		if !isExternalDep(path, proj.Mod.Name) && !isStdlibDep(path) {
			continue
		}
		delete(mod.Dependencies, path)
		changed = true
		cli.PrintSuccess("移除未使用依赖: %s\n", path)
	}
	if changed {
		if err := writeMod(proj, mod); err != nil {
			return err
		}
		loader, err = reloadLoader(proj.RootDir)
		if err != nil {
			return err
		}
		graph, err = loader.ScanImportsLenient()
		if err != nil {
			return err
		}
	}
	if len(graph.Unresolved) > 0 {
		var lines []string
		for _, p := range graph.Unresolved {
			lines = append(lines, fmt.Sprintf("  - %s: %s", p, graph.ResolveErrors[p]))
		}
		return cli.Errorf(cli.ExitDependency,
			"仍有导入无法解析（本地无可用包或版本不满足）:\n%s", strings.Join(lines, "\n"))
	}
	if err := loader.WriteLock(); err != nil {
		return cli.Errorf(cli.ExitLock, "写入 nsoar.lock 失败: %v", err)
	}
	if !changed {
		cli.PrintInfo("依赖已是最新状态（无改动）\n")
	}
	cli.PrintSuccess("nsoar.lock 已更新\n")
	return nil
}

// runList 列出依赖与锁状态。
func runList(args []string) error {
	if len(args) > 0 {
		return cli.UsageError("用法: nsoar mod list")
	}
	loader, proj, err := openProject()
	if err != nil {
		return err
	}
	fmt.Printf("模块: %s (版本 %s)\n", proj.Mod.Name, proj.Mod.Version)
	fmt.Printf("项目根: %s\n", proj.RootDir)

	locked, err := loader.ReadLock()
	if err != nil {
		cli.PrintWarning("nsoar.lock 解析失败: %v\n", err)
	}
	fmt.Printf("锁文件: %s\n\n", lockState(locked))

	paths := make([]string, 0, len(proj.Mod.Dependencies))
	for p := range proj.Mod.Dependencies {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	if len(paths) == 0 {
		cli.PrintInfo("（无外部依赖声明）\n")
	} else {
		fmt.Printf("%-32s %-14s %-12s %-8s %s\n", "依赖", "约束", "锁定版本", "来源", "状态")
		for _, p := range paths {
			constraint := proj.Mod.Dependencies[p]
			ver, source, status := "-", "-", "未锁定"
			if locked != nil {
				if e, ok := locked.FindLockEntry(p); ok {
					ver, source = displayVersion(e.Version), e.Source
					rp, rerr := loader.ResolveImport(p, "")
					if rerr == nil && rp.Version == e.Version {
						status = "已锁定"
					} else if rerr != nil {
						status = "无法解析"
					} else {
						status = "版本已变化"
					}
				}
			}
			fmt.Printf("%-32s %-14s %-12s %-8s %s\n", p, constraint, ver, source, status)
		}
	}

	// 本次实际使用的标准库包
	graph, gerr := loader.ScanImportsLenient()
	if gerr == nil && len(graph.Unresolved) > 0 {
		fmt.Printf("\n无法解析的导入:\n")
		for _, p := range graph.Unresolved {
			fmt.Printf("  - %s: %s\n", p, graph.ResolveErrors[p])
		}
	}
	return nil
}

func lockState(locked *module.LockFile) string {
	if locked == nil {
		return "不存在（运行 nsoar build 或 nsoar mod tidy 生成）"
	}
	return fmt.Sprintf("存在（%d 个包）", len(locked.Packages))
}

func displayVersion(v string) string {
	if v == "" {
		return "（无版本目录）"
	}
	return v
}

// requiredDeps 从导入图推导应保留的依赖：
// external = 必须声明在 [dependencies] 的外部包；stdlib = 实际使用的标准库。
func requiredDeps(graph *module.LenientImports, modName string) (external, stdlib map[string]bool) {
	external = map[string]bool{}
	stdlib = map[string]bool{}
	for _, ref := range graph.Refs {
		path := ref.Path
		if strings.HasPrefix(path, modName+"/") {
			continue // 项目内部包
		}
		if strings.Contains(path, "/") {
			external[path] = true
		} else if isStdlibDep(path) {
			stdlib[path] = true
		}
	}
	return external, stdlib
}

// isExternalDep 是否为外部依赖路径（带斜杠且非模块内部）。
func isExternalDep(path, modName string) bool {
	if strings.HasPrefix(path, modName+"/") {
		return false
	}
	return strings.Contains(path, "/")
}

// isStdlibDep 是否为标准库单段路径。
func isStdlibDep(path string) bool {
	return path != "" && !strings.Contains(path, "/")
}
