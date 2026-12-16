package core

import (
	"fmt"
	"hash/fnv"
	"path/filepath"
	"strings"
)

// IsFilePrivateName 判断包级名字是否属于「本文件私有」可见级别
// （05_naming.md：全小写，可含下划线与数字；首字符非大写）。
// 编译器生成名（__ 前缀）不按用户私有名处理。
func IsFilePrivateName(name string) bool {
	if name == "" || strings.HasPrefix(name, "__") {
		return false
	}
	if name[0] < 'a' || name[0] > 'z' {
		return false
	}
	for i := 1; i < len(name); i++ {
		if name[i] >= 'A' && name[i] <= 'Z' {
			return false
		}
	}
	return true
}

// FilePrivateQualifiedName 为「本文件私有」包级符号生成内部唯一名。
// 同一包的不同文件允许各自声明同名私有符号，因此符号表/代码生成必须
// 按文件区分；名字中包含文件哈希，语义层与翻译器使用同一算法。
func FilePrivateQualifiedName(pkg, file, name string) string {
	base := filepath.Base(file)
	h := fnv.New32a()
	_, _ = h.Write([]byte(base))
	// 不能使用 ".__" 片段：codegen 会把它当作 intrinsic 前缀并映射成
	// nsoar_*，进而误判为运行时函数、不生成函数体。这里用单下划线片段。
	return fmt.Sprintf("%s._f%08x_%s", pkg, h.Sum32(), name)
}

// NormalizeFilePrivateQualified 去掉本文件私有内部名里的哈希段：
//
//	core._f93919897_wrap → core.wrap
//
// 语义层的 marker 按**源码短名**（`wrap`）记录，而 NIR 函数名/链接符号用
// 内部唯一名（`core._f93919897_wrap`）。按点后缀匹配时 `wrap` 不是它的
// 后缀，drop 注入会整条失效（文件私有函数里的拥有型局部泄漏）。比较
// marker 与 NIR 函数名时要先归一化。不是该形态时原样返回。
func NormalizeFilePrivateQualified(name string) string {
	i := strings.Index(name, "._f")
	if i < 0 {
		return name
	}
	rest := name[i+3:] // 跳过 "._f"
	if len(rest) < 10 {
		return name
	}
	for j := 0; j < 8; j++ {
		c := rest[j]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return name
		}
	}
	if rest[8] != '_' {
		return name
	}
	short := rest[9:]
	if short == "" {
		return name
	}
	return name[:i+1] + short
}
