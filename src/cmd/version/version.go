package version

import (
	"runtime"

	"Nsoar/module"
)

// Version 编译器完整版本串（唯一来源在 module.CompilerVersion，
// 因为 nsoar.mod 的版本校验也用它）。
//
//	release → 0.1.0
//	dev     → 0.1.0-dev.20261217+g46be58b
var Version = module.CompilerVersion

// Info 版本详情（`nsoar version` 展示）。
type Info struct {
	Version  string `json:"version"`  // 完整版本串
	Channel  string `json:"channel"`  // dev | release
	Language string `json:"language"` // 语言线（major.minor）
	Commit   string `json:"commit"`   // 短提交哈希（可能为空）
	Date     string `json:"date"`     // VCS 提交时间（可能为空）
	Target   string `json:"target"`   // GOOS/GOARCH
	Go       string `json:"go"`       // Go 工具链版本
}

// Get 收集当前编译器的版本详情。
func Get() Info {
	return Info{
		Version:  module.CompilerVersion,
		Channel:  module.CompilerChannel(),
		Language: module.LanguageVersion(),
		Commit:   module.BuildCommitShort(),
		Date:     module.BuildTimeText(),
		Target:   runtime.GOOS + "/" + runtime.GOARCH,
		Go:       runtime.Version(),
	}
}
