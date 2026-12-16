// Command runtime —— 生成预编译运行时包（打包用）。
//
// 发布包在安装目录下带 <安装根>/lib/runtime/<triple>/（对照 Rust sysroot
// 里预编译的 std rlib）：runtime.o / plat.a / nsr-runtime.o / manifest.txt。
// 普通构建命中预编译包时直接链接，跳过运行时编译。
package runtime

import (
	"Nsoar/cli"
	"Nsoar/cmd/build"
)

// Command runtime 命令
type Command struct{}

func (c *Command) Name() string { return "runtime" }

func (c *Command) Usage() string {
	return "nsoar runtime bundle --out <dir> [--target <platform>] [--sysroot <dir>]"
}

func (c *Command) Description() string {
	return "生成预编译运行时包（<安装根>/lib/runtime/<triple>/）"
}

func (c *Command) Run(args []string) error {
	if len(args) == 0 {
		return cli.UsageError("用法: %s", c.Usage())
	}
	switch args[0] {
	case "bundle":
		out, target, sysroot := "", "", ""
		for i := 1; i < len(args); i++ {
			switch args[i] {
			case "--out":
				if i+1 >= len(args) {
					return cli.UsageError("--out 需要一个目录参数")
				}
				out = args[i+1]
				i++
			case "--target":
				if i+1 >= len(args) {
					return cli.UsageError("--target 需要一个平台名")
				}
				target = args[i+1]
				i++
			case "--sysroot":
				if i+1 >= len(args) {
					return cli.UsageError("--sysroot 需要一个目录参数")
				}
				sysroot = args[i+1]
				i++
			default:
				return cli.UsageError("未知参数 '%s'；用法: %s", args[i], c.Usage())
			}
		}
		if out == "" {
			return cli.UsageError("bundle 需要 --out <dir>")
		}
		return build.ExportRuntimeBundle(target, sysroot, out)
	default:
		return cli.UsageError("未知子命令 '%s'；用法: %s", args[0], c.Usage())
	}
}
