package registry

import (
	"Nsoar/cli"
	"Nsoar/cmd/version"
	"fmt"
	"os"
	"runtime/debug"
)

// Command 命令接口
type Command interface {
	Name() string
	Usage() string
	Description() string
	Run(args []string) error
}

// Registry 命令注册表
type Registry struct {
	commands map[string]Command
	order    []string // 保持注册顺序
}

// New 创建新的注册表
func New() *Registry {
	r := &Registry{
		commands: make(map[string]Command),
		order:    []string{},
	}

	// 注册内置命令
	r.Register(&versionCommand{})
	r.Register(&helpCommand{registry: r})

	return r
}

// Register 注册命令
func (r *Registry) Register(cmd Command) {
	name := cmd.Name()
	if _, exists := r.commands[name]; !exists {
		r.order = append(r.order, name)
	}
	r.commands[name] = cmd
}

// Get 获取命令
func (r *Registry) Get(name string) (Command, bool) {
	cmd, ok := r.commands[name]
	return cmd, ok
}

// Run 运行注册表（处理命令行参数）
//
// 顶层 ICE 捕获：语法错误门禁已挡住已知的 nil AST 路径，但编译器仍可能因
// 未预料的输入组合 panic。panic 不应让用户看到 Go 堆栈后以 2 退出（那会
// 与「用法错误」混淆），而应给出明确的「编译器内部错误」诊断、完整堆栈
// （供报告）和独立的退出码 6。`NSOAR_ICE_STACK=0` 可只保留首行诊断。
func (r *Registry) Run(args []string) {
	defer func() {
		if rec := recover(); rec != nil {
			fmt.Fprintf(os.Stderr, "编译器内部错误 (ICE): %v\n", rec)
			fmt.Fprintln(os.Stderr, "这是编译器缺陷，不是程序错误；请报告触发输入与下方堆栈。")
			if os.Getenv("NSOAR_ICE_STACK") != "0" {
				debug.PrintStack()
			}
			os.Exit(cli.ExitInternal)
		}
	}()
	if len(args) < 2 {
		r.showHelp()
		return
	}

	commandName := args[1]

	// 查找并执行命令
	cmd, ok := r.commands[commandName]
	if !ok {
		cli.PrintError("未知命令: %s\n", commandName)
		r.showHelp()
		os.Exit(2)
	}

	// 执行命令（带码错误按约定退出）
	err := cmd.Run(args[2:])
	if err != nil {
		if s, ok := err.(interface{ Silent() bool }); !ok || !s.Silent() {
			fmt.Fprintf(os.Stderr, "错误: %v\n", err)
		}
		os.Exit(cli.ExitCode(err))
	}
}

// showHelp 显示帮助信息
func (r *Registry) showHelp() {
	cli.PrintInfo("Nsoar 编程语言编译器 v%s\n\n", version.Version)
	cli.PrintInfo("用法:\n")
	cli.PrintInfo("  nsoar <command> [options] [args]\n\n")
	cli.PrintInfo("命令:\n")

	// 自动生成命令列表（跳过内置命令）
	for _, name := range r.order {
		if name == "version" || name == "help" {
			continue
		}
		cmd := r.commands[name]
		cli.PrintInfo("  %-12s %s\n", cmd.Name(), cmd.Description())
	}

	cli.PrintInfo("\n内置命令:\n")
	cli.PrintInfo("  %-12s %s\n", "version", "显示版本信息")
	cli.PrintInfo("  %-12s %s\n", "help", "显示帮助信息")

	cli.PrintInfo("\n示例:\n")
	cli.PrintInfo("  nsoar build test.nsr                     # 编译单个文件\n")
	cli.PrintInfo("  nsoar build                              # 编译当前目录项目（需要 nsoar.mod）\n")
	cli.PrintInfo("  nsoar build --log all test.nsr           # 编译并输出所有日志\n")
	cli.PrintInfo("  nsoar build --debug test.nsr             # 调试构建（-O0 -g，行号映射）\n")
	cli.PrintInfo("  nsoar build --platforms                  # 列出目标平台\n")
	cli.PrintInfo("  nsoar build --target linux-amd64 test.nsr          # 指定目标平台\n")
	cli.PrintInfo("  nsoar build --target linux-amd64 --sysroot <dir> ...  # 跨平台工具链 sysroot\n")
	cli.PrintInfo("  nsoar build --locked                     # 严格校验 nsoar.lock\n")
	cli.PrintInfo("  nsoar build --asan test.nsr              # 地址消毒器构建（内存安全回归）\n")
	cli.PrintInfo("  nsoar std                                # 编译标准库\n")
	cli.PrintInfo("  nsoar mod init myproject                 # 初始化新模块\n")
	cli.PrintInfo("  nsoar mod add github.com/user/pkg@^1.2.0 # 添加本地依赖\n")
	cli.PrintInfo("  nsoar mod tidy                           # 按导入补齐/清理依赖\n")
	cli.PrintInfo("  nsoar mod verify                         # 校验清单与锁\n")
	cli.PrintInfo("\n使用 nsoar help <command> 查看特定命令的详细帮助\n")
	cli.PrintInfo("使用 nsoar version 查看版本信息\n")
}

// showCommandHelp 显示特定命令的帮助
func (r *Registry) showCommandHelp(name string) {
	cmd, ok := r.commands[name]
	if !ok {
		cli.PrintError("未知命令: %s\n", name)
		cli.PrintInfo("可用命令:")
		for _, n := range r.order {
			cli.PrintInfo(" %s", n)
		}
		cli.PrintInfo("\n")
		return
	}

	cli.PrintInfo("nsoar %s - %s\n\n", cmd.Name(), cmd.Description())
	cli.PrintInfo("用法:\n")
	cli.PrintInfo("  %s\n\n", cmd.Usage())
}

// ============================================================================
// 内置命令
// ============================================================================

// versionCommand 版本命令
type versionCommand struct{}

func (c *versionCommand) Name() string        { return "version" }
func (c *versionCommand) Usage() string       { return "nsoar version [--short|--json]" }
func (c *versionCommand) Description() string { return "显示版本信息" }
func (c *versionCommand) Run(args []string) error {
	mode := ""
	for _, a := range args {
		switch a {
		case "--short", "-s":
			mode = "short"
		case "--json":
			mode = "json"
		case "--help", "-h":
			registry_helpVersion()
			return nil
		default:
			return cli.UsageError("version: 未知参数 '%s'（支持 --short / --json）", a)
		}
	}
	info := version.Get()
	switch mode {
	case "short":
		fmt.Println(info.Version)
		return nil
	case "json":
		fmt.Printf("{\"version\":%q,\"channel\":%q,\"language\":%q,\"commit\":%q,\"date\":%q,\"target\":%q,\"go\":%q}\n",
			info.Version, info.Channel, info.Language, info.Commit, info.Date, info.Target, info.Go)
		return nil
	}
	label := "开发版"
	if info.Channel == "release" {
		label = "正式版"
	}
	cli.PrintInfo("Nsoar version %s (%s)\n", info.Version, label)
	cli.PrintInfo("  语言版本: %s\n", info.Language)
	cli.PrintInfo("  构建通道: %s\n", info.Channel)
	if info.Commit != "" {
		cli.PrintInfo("  构建提交: %s\n", info.Commit)
	}
	if info.Date != "" {
		cli.PrintInfo("  构建时间: %s\n", info.Date)
	}
	cli.PrintInfo("  目标平台: %s\n", info.Target)
	cli.PrintInfo("  Go 版本:  %s\n", info.Go)
	return nil
}

func registry_helpVersion() {
	cli.PrintInfo("nsoar version [--short|--json]\n\n")
	cli.PrintInfo("  显示编译器版本信息：\n")
	cli.PrintInfo("    - 完整版本号（开发版：0.1.0-dev.20261217+g46be58b；正式版：0.1.0）\n")
	cli.PrintInfo("    - 语言版本（major.minor，nsoar.mod 的 nsoar 字段固定它）\n")
	cli.PrintInfo("    - 构建通道 / 提交 / 时间 / 目标平台 / Go 版本\n")
	cli.PrintInfo("  --short  只输出版本号（脚本用）\n")
	cli.PrintInfo("  --json   输出 JSON\n")
}

// helpCommand 帮助命令
type helpCommand struct {
	registry *Registry
}

func (c *helpCommand) Name() string        { return "help" }
func (c *helpCommand) Usage() string       { return "nsoar help [command]" }
func (c *helpCommand) Description() string { return "显示帮助信息" }
func (c *helpCommand) Run(args []string) error {
	if len(args) > 0 {
		c.registry.showCommandHelp(args[0])
	} else {
		c.registry.showHelp()
	}
	return nil
}
