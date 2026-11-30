package mod

import (
	"Nsoar/cli"
	"fmt"
	"os"
	"strings"

	"Nsoar/module"
)

// Command mod 命令 — 模块管理
type Command struct{}

func (c *Command) Name() string { return "mod" }
func (c *Command) Usage() string {
	return `nsoar mod <init|add|remove|update|tidy|verify|list> [args]

  init [name]                 初始化当前目录为模块
  add <path>[@constraint]     添加依赖（GitHub 仓库自动下载；本地依赖离线校验）
  remove <path>               移除依赖
  update [path...]            重新选择本地最高满足版本并更新锁
  tidy                        按导入补齐/清理依赖并重写锁
  verify                      校验清单/约束/锁/校验和/包名/循环
  list                        列出依赖与锁定状态`
}
func (c *Command) Description() string { return "模块管理（初始化、依赖、锁、校验）" }

func (c *Command) Run(args []string) error {
	if len(args) == 0 {
		return cli.UsageError("用法:\n%s", c.Usage())
	}
	sub := args[0]
	rest := args[1:]
	if sub == "help" || sub == "--help" || sub == "-h" {
		fmt.Println(c.Usage())
		return nil
	}
	for _, a := range rest {
		if a == "--help" || a == "-h" {
			fmt.Printf("%s\n", subUsage(sub))
			return nil
		}
	}

	switch sub {
	case "init":
		return runInit(rest)
	case "add":
		return runAdd(rest)
	case "remove":
		return runRemove(rest)
	case "update":
		return runUpdate(rest)
	case "tidy":
		return runTidy(rest)
	case "verify":
		return runVerify(rest)
	case "list":
		return runList(rest)
	default:
		return cli.UsageError("未知子命令: %s\n\n%s", sub, c.Usage())
	}
}

func subUsage(sub string) string {
	switch sub {
	case "init":
		return "用法: nsoar mod init [name]\n  在当前目录创建 nsoar.mod（已存在则拒绝）；未指定 name 时使用目录名（全小写）。"
	case "add":
		return "用法: nsoar mod add <import-path>[@constraint] [more...]\n  constraint 支持 1.0 / ^1.2.0 / ~1.5.0 / latest（默认 latest）。\n  github.com/owner/repo 会从 codeload 下载 zip（tag 或 main/master）到 pkg/deps；\n  其他路径只使用本地 pkg/deps 与标准库。@latest 通过 GitHub tags API 选最高 semver，\n  无 tag 时回退 main/master（版本记为 0.0.0）。"
	case "remove":
		return "用法: nsoar mod remove <import-path> [more...]"
	case "update":
		return "用法: nsoar mod update [import-path...]\n  忽略当前锁，按清单约束重新选择本地最高满足版本。"
	case "tidy":
		return "用法: nsoar mod tidy\n  依据导入关系补齐缺失的外部依赖、移除未使用依赖，并重写 nsoar.lock。"
	case "verify":
		return "用法: nsoar mod verify\n  校验 nsoar.mod、版本约束、锁文件、校验和、包名一致性、循环依赖与过滤规则。"
	case "list":
		return "用法: nsoar mod list\n  列出依赖、约束、锁定版本、来源与锁状态。"
	}
	return "未知子命令: " + sub
}

// ----------------------------------------------------------------------------
// 公共辅助
// ----------------------------------------------------------------------------

// openProject 从当前目录向上发现项目并返回加载器。
func openProject() (*module.Loader, *module.Project, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return nil, nil, fmt.Errorf("无法获取当前目录: %v", err)
	}
	loader, err := module.NewLoader(cwd, module.LoaderOptions{})
	if err != nil {
		return nil, nil, cli.Errorf(cli.ExitDependency,
			"未找到项目（从 %s 向上查找 nsoar.mod）: %v", cwd, err)
	}
	proj := loader.Project
	var fatalDiags []module.ModDiagnostic
	for _, d := range proj.Diags {
		if d.IsWarning() {
			fmt.Println(d.String())
			continue
		}
		fatalDiags = append(fatalDiags, d)
	}
	if len(fatalDiags) > 0 {
		return nil, nil, cli.Errorf(cli.ExitVerify,
			"nsoar.mod 校验失败:\n%s", formatModDiags(fatalDiags))
	}
	return loader, proj, nil
}

func formatModDiags(diags []module.ModDiagnostic) string {
	var b strings.Builder
	for i, d := range diags {
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString("  - " + d.String())
	}
	return b.String()
}

// writeMod 规范化写回清单并重新加载。
func writeMod(proj *module.Project, mod *module.ModFile) error {
	if err := mod.WriteFile(proj.ModPath); err != nil {
		return err
	}
	return nil
}

// reloadLoader 重新读取清单后的加载器（扫描导入会记录使用包）。
func reloadLoader(rootDir string) (*module.Loader, error) {
	return module.NewLoader(rootDir, module.LoaderOptions{})
}

// updateLock 按当前项目实际使用情况重写 nsoar.lock。
func updateLock(loader *module.Loader) error {
	if _, err := loader.ScanImportsLenient(); err != nil {
		return err
	}
	return loader.WriteLock()
}

// splitDepSpec 拆分 path[@constraint]。
func splitDepSpec(spec string) (path, constraint string) {
	spec = strings.TrimSpace(spec)
	if i := strings.LastIndexByte(spec, '@'); i > 0 {
		return strings.TrimSpace(spec[:i]), strings.TrimSpace(spec[i+1:])
	}
	return spec, "latest"
}

// copyMod 浅拷贝清单（map 复制），用于预检依赖而无需写盘。
func copyMod(mod *module.ModFile) *module.ModFile {
	cp := module.NewModFile()
	cp.Name, cp.Version, cp.Nsoar, cp.Path = mod.Name, mod.Version, mod.Nsoar, mod.Path
	for k, v := range mod.Dependencies {
		cp.Dependencies[k] = v
	}
	for k, v := range mod.Replacements {
		cp.Replacements[k] = v
	}
	cp.Excludes = append([]string(nil), mod.Excludes...)
	return cp
}
