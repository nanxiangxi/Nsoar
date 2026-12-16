package run

import (
	"Nsoar/cli"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// Command `run`：编译源文件/项目到临时目录，然后执行产物。
//
// 用法：
//
//	nsoar run [build 选项] <源文件|项目目录> [-- 程序参数...]
//
// 不传源文件时与 build 一样编译当前目录项目。
// 编译阶段的输出在成功时被吞掉；失败时完整打印，避免污染程序输出。
type Command struct{}

func (c *Command) Name() string { return "run" }
func (c *Command) Usage() string {
	return "nsoar run [build options] <source|project> [-- program args...]"
}
func (c *Command) Description() string { return "编译并运行程序" }

func (c *Command) Run(args []string) error {
	buildArgs, progArgs := splitProgramArgs(args)
	for _, a := range buildArgs {
		if a == "--help" || a == "-h" {
			fmt.Println(c.Usage())
			return nil
		}
		if a == "-o" || a == "--output" {
			return cli.UsageError("run 不接受 -o/--output；产物写入临时目录")
		}
		if strings.HasPrefix(a, "-o=") || strings.HasPrefix(a, "--output=") {
			return cli.UsageError("run 不接受 -o/--output；产物写入临时目录")
		}
	}

	tmpDir, err := os.MkdirTemp("", "nsoar-run-")
	if err != nil {
		return fmt.Errorf("无法创建临时目录: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	base := filepath.Join(tmpDir, "prog")
	buildArgs = append(buildArgs, "-o", base)

	self, err := os.Executable()
	if err != nil {
		return fmt.Errorf("无法定位 nsoar 可执行文件: %w", err)
	}
	buildCmd := exec.Command(self, append([]string{"build"}, buildArgs...)...)
	buildCmd.Stdin = os.Stdin
	out, buildErr := buildCmd.CombinedOutput()
	if buildErr != nil {
		// 编译失败：把编译器诊断原样给用户。
		os.Stderr.Write(out)
		if len(out) == 0 {
			return fmt.Errorf("编译失败: %w", buildErr)
		}
		return cli.Coded(cli.ExitGeneral, fmt.Errorf("编译失败"))
	}

	exe := base
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	if _, statErr := os.Stat(exe); statErr != nil {
		// 某些目标/平台可能使用别的扩展名；在临时目录里找唯一产物。
		if matches, _ := filepath.Glob(base + "*"); len(matches) == 1 {
			exe = matches[0]
		} else {
			return fmt.Errorf("编译成功但找不到可执行产物: %s", exe)
		}
	}

	prog := exec.Command(exe, progArgs...)
	prog.Stdin = os.Stdin
	prog.Stdout = os.Stdout
	prog.Stderr = os.Stderr
	if err := prog.Run(); err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			code := ee.ExitCode()
			if code < 0 {
				code = 1
			}
			return &cli.StatusError{Code: code}
		}
		return fmt.Errorf("无法运行程序: %w", err)
	}
	return nil
}

// splitProgramArgs 在第一个单独的 `--` 处切分：左侧给 build，右侧给程序。
func splitProgramArgs(args []string) (buildArgs, progArgs []string) {
	for i, a := range args {
		if a == "--" {
			return append([]string(nil), args[:i]...), append([]string(nil), args[i+1:]...)
		}
	}
	return append([]string(nil), args...), nil
}
