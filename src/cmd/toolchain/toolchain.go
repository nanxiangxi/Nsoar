package toolchain

import (
	"Nsoar/cli"
	soartc "Nsoar/toolchain"
	"os"
	"path/filepath"
	"strings"
)

// Command toolchain — 显示/校验 LLVM 工具链。
type Command struct{}

func (c *Command) Name() string { return "toolchain" }
func (c *Command) Usage() string {
	return "nsoar toolchain <info|verify|path|bundle> [options]"
}
func (c *Command) Description() string {
	return "显示/校验/打包 LLVM 工具链（随附/NSOAR_TOOLCHAIN/系统 PATH）"
}

func (c *Command) Run(args []string) error {
	sub := "info"
	if len(args) > 0 {
		sub = args[0]
	}
	tc := soartc.Resolve()

	switch sub {
	case "info":
		cli.PrintInfo("LLVM 工具链\n")
		cli.PrintInfo("  来源:    %s\n", tc.Source)
		cli.PrintInfo("  clang:   %s\n", tc.Clang)
		cli.PrintInfo("  llvm-ar: %s\n", tc.Ar)
		if tc.Root != "" {
			cli.PrintInfo("  根目录:  %s\n", tc.Root)
		}
		ver := tc.Version
		if ver == "" {
			ver = "(未知)"
		}
		cli.PrintInfo("  版本:    %s\n", ver)
		if tc.ManifestVersion != "" {
			cli.PrintInfo("  清单版本: %s\n", tc.ManifestVersion)
		}
		if !tc.Found {
			cli.PrintError("警告: 未定位到 clang；构建将回退到 PATH 中的 'clang'（可能缺失或版本不一致）\n")
		}
		return nil

	case "verify":
		msg, err := tc.Verify()
		if err != nil {
			return cli.Errorf(cli.ExitVerify, "%s", msg)
		}
		cli.PrintInfo("%s\n", msg)
		return nil

	case "path":
		cli.PrintInfo("%s\n", tc.Clang)
		return nil

	case "bundle":
		return c.runBundle(args[1:])

	default:
		return cli.UsageError("未知子命令 '%s'；用法: %s", sub, c.Usage())
	}
}

// runBundle 把源 LLVM 工具链复制为随附目录布局（供发布打包）。
func (c *Command) runBundle(args []string) error {
	from, to, archive := "", "", ""
	force := false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--from":
			if i+1 >= len(args) {
				return cli.UsageError("--from 需要一个 LLVM 根目录参数")
			}
			i++
			from = args[i]
		case "--to":
			if i+1 >= len(args) {
				return cli.UsageError("--to 需要一个目标目录参数")
			}
			i++
			to = args[i]
		case "--archive":
			if i+1 >= len(args) {
				return cli.UsageError("--archive 需要一个 zip 路径参数")
			}
			i++
			archive = args[i]
		case "--force":
			force = true
		default:
			return cli.UsageError("bundle 未知参数 '%s'；用法: %s", args[i], c.Usage())
		}
	}
	if from == "" {
		return cli.UsageError("bundle 需要 --from <LLVM 根目录|压缩包.zip>")
	}
	// --from 支持直接给发行压缩包：解压到临时目录并自动定位工具链根。
	src := from
	if soartc.IsArchive(from) {
		tmp, err := os.MkdirTemp("", "nsoar-tc-")
		if err != nil {
			return cli.Errorf(cli.ExitGeneral, "创建临时目录失败: %v", err)
		}
		defer os.RemoveAll(tmp)
		cli.PrintInfo("解压 %s …\n", from)
		if err := soartc.ExtractZip(from, tmp); err != nil {
			return cli.Errorf(cli.ExitGeneral, "解压失败: %v", err)
		}
		root := soartc.FindToolchainRoot(tmp)
		if root == "" {
			return cli.Errorf(cli.ExitGeneral, "压缩包内未找到工具链根（应含 bin/clang）")
		}
		src = root
	}
	if to == "" {
		exe, err := os.Executable()
		if err != nil {
			return cli.Errorf(cli.ExitGeneral, "无法确定编译器路径: %v", err)
		}
		exeDir := filepath.Dir(exe)
		if strings.EqualFold(filepath.Base(exeDir), "bin") {
			// 安装布局：<根>/bin/nsoar.exe → <根>/llvm
			to = filepath.Join(exeDir, "..", "llvm")
		} else {
			to = filepath.Join(exeDir, "llvm")
		}
	}

	res, err := soartc.Bundle(soartc.BundleOptions{From: src, To: to, Force: force, Archive: archive})
	if err != nil {
		return cli.Errorf(cli.ExitGeneral, "打包工具链失败: %v", err)
	}

	cli.PrintSuccess("已打包 LLVM 工具链（clang %s）→ %s\n", res.Version, to)
	for _, f := range res.Files {
		cli.PrintInfo("  %s\n", f)
	}
	if archive != "" {
		cli.PrintSuccess("归档: %s\n", archive)
	}
	return nil
}
