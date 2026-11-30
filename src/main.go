package main

import (
	"Nsoar/cmd/build"
	doctorcmd "Nsoar/cmd/doctor"
	envcmd "Nsoar/cmd/env"
	fmtcmd "Nsoar/cmd/fmt"
	"Nsoar/cmd/lsp"
	"Nsoar/cmd/mod"
	newcmd "Nsoar/cmd/new"
	"Nsoar/cmd/registry"
	runCmd "Nsoar/cmd/run"
	"Nsoar/cmd/std"
	"Nsoar/cmd/test"
	toolchaincmd "Nsoar/cmd/toolchain"
	"os"
)

func main() {
	// 创建命令注册表
	r := registry.New()

	// 注册所有命令
	r.Register(&newcmd.Command{})
	r.Register(&build.Command{})
	r.Register(&runCmd.Command{})
	r.Register(&std.Command{})
	r.Register(&mod.Command{})
	r.Register(&test.Command{})
	r.Register(&toolchaincmd.Command{})
	r.Register(&envcmd.Command{})
	r.Register(&lsp.Command{})
	r.Register(&doctorcmd.Command{})
	r.Register(&fmtcmd.Command{})

	// 运行
	r.Run(os.Args)
}
