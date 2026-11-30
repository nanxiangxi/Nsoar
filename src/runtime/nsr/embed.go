// Package nsr 把**用 Nsoar 写的运行时源码**嵌进编译器二进制。
//
// 运行时是编译器的私有内核（规范 09_编译器/05 §10.0），必须随编译器一起
// 分发，而不是让 `nsoar build` 依赖安装目录里某个预先构建好的
// `libruntime.a`。嵌入源码后，编译器首次需要运行时时把它编译成一个目标
// 文件（按内容哈希缓存），因此：
//
//   - `nsoar.exe` 自包含：把 exe 拷到任何地方都能编译出完整程序；
//   - 运行时改动会改变缓存键，不可能出现「exe 与运行时版本不一致」；
//   - 不再有「安装目录缺 libruntime.a 就链接失败」这类问题。
//
// 与 Go 的做法一致：Go 的 runtime 也是源码随工具链、按需编译并缓存，
// 而不是发一个预编译归档。
//
// 本目录只嵌 `.nsr`（Nsoar 实现）。C 侧的 `runtime.c` / `rt_*.inc` /
// `plat/*.s` 仍是编译器实现的一部分，按文件路径编译。
package nsr

import (
	"embed"
	"sort"
	"strings"
)

//go:embed *.nsr
var nsrFS embed.FS

// File 一份运行时 Nsoar 源文件。
type File struct {
	// Name 文件名（如 "arena.nsr"）。
	Name string
	// Source 源码内容。
	Source []byte
}

// Sources 返回嵌入的全部运行时 Nsoar 源文件（按文件名排序，保证编译顺序确定）。
func Sources() []File {
	entries, err := nsrFS.ReadDir(".")
	if err != nil {
		return nil
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".nsr") {
			continue
		}
		names = append(names, e.Name())
	}
	sort.Strings(names)
	out := make([]File, 0, len(names))
	for _, n := range names {
		data, err := nsrFS.ReadFile(n)
		if err != nil {
			continue
		}
		out = append(out, File{Name: n, Source: data})
	}
	return out
}
