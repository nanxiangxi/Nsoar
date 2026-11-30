package new

import (
	"Nsoar/cli"
	"Nsoar/module"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Command new 命令 — 创建新项目
type Command struct{}

func (c *Command) Name() string { return "new" }
func (c *Command) Usage() string {
	return "nsoar new <directory>"
}
func (c *Command) Description() string {
	return "创建新项目（nsoar.mod + main.nsr + .gitignore）"
}

func (c *Command) Run(args []string) error {
	if len(args) == 0 {
		return cli.UsageError("用法: nsoar new <directory>")
	}
	if args[0] == "--help" || args[0] == "-h" {
		fmt.Println(c.Usage())
		return nil
	}
	if len(args) > 1 {
		return cli.UsageError("nsoar new 只接受一个目录参数")
	}
	return Create(args[0])
}

// Create 在 dir 创建新项目；dir 必须不存在或为空。
func Create(dir string) error {
	if strings.TrimSpace(dir) == "" {
		return cli.UsageError("目录名不能为空")
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return fmt.Errorf("非法目录 '%s': %v", dir, err)
	}
	name := filepath.Base(filepath.Clean(abs))
	if err := module.ValidateModuleName(name); err != nil {
		return cli.UsageError("无法从目录名推导模块名: %v（请使用全小写字母/数字/_/-/.）", err)
	}
	if info, err := os.Stat(abs); err == nil {
		if !info.IsDir() {
			return cli.UsageError("'%s' 已存在且不是目录", dir)
		}
		entries, err := os.ReadDir(abs)
		if err != nil {
			return fmt.Errorf("无法读取目录 '%s': %v", dir, err)
		}
		if len(entries) > 0 {
			return cli.UsageError("目录 '%s' 非空，拒绝覆盖", dir)
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("无法检查目录 '%s': %v", dir, err)
	}

	if err := os.MkdirAll(abs, 0755); err != nil {
		return fmt.Errorf("无法创建目录 '%s': %v", dir, err)
	}

	mod := module.NewModFile()
	mod.Name = name
	mod.Version = "0.1.0"
	mod.Nsoar = module.CompilerVersion
	if err := mod.WriteFile(filepath.Join(abs, "nsoar.mod")); err != nil {
		return fmt.Errorf("无法创建 nsoar.mod: %v", err)
	}

	mainSrc := "package main\n\n" +
		"import \"fmt\"\n\n" +
		"fn main()\n" +
		"{\n" +
		"    fmt.Println(\"Hello, " + name + "!\")\n" +
		"}\n"
	if err := os.WriteFile(filepath.Join(abs, "main.nsr"), []byte(mainSrc), 0644); err != nil {
		return fmt.Errorf("无法创建 main.nsr: %v", err)
	}

	gitignore := "# 构建产物\n*.exe\n*.ll\n*_runtime.o\nbuild-log-*/\n# 锁文件可选提交\n"
	if err := os.WriteFile(filepath.Join(abs, ".gitignore"), []byte(gitignore), 0644); err != nil {
		return fmt.Errorf("无法创建 .gitignore: %v", err)
	}

	cli.PrintSuccess("项目 '%s' 创建完成\n", name)
	cli.PrintInfo("  %s\n", filepath.Join(dir, "nsoar.mod"))
	cli.PrintInfo("  %s\n", filepath.Join(dir, "main.nsr"))
	cli.PrintInfo("\n运行:\n  cd %s\n  nsoar build\n", dir)
	return nil
}
