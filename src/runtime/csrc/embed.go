// Package runtimec 把 C 侧的运行时源码（runtime.c / rt_*.inc / plat/*.c）
// 嵌进编译器二进制，使 nsoar 可执行文件自包含。
//
// 与 Nsoar 侧运行时（src/runtime/nsr，package nsr）一样，C 运行时也是编译器
// 的私有内核：安装目录里不需要、也不应该出现运行时源码（旧布局的
// lib/runtime/）。编译器首次需要它时，把嵌入的源码按内容哈希落到用户缓存
// 目录，再交给 clang 编译（编译产物同样按内容哈希缓存）。
//
// 源码放在 `data/` 子目录下：Go 不允许一个包目录里同时有 .go 和 .c 文件
// （会按 cgo 处理）；embed 只能嵌包目录内（含子目录）的文件，所以把源码放
// 子目录再整体嵌入。
//
// 运行时源码随编译器版本一起走：改源码 → 重建编译器 → 内容哈希变化，
// 不会出现「安装目录里的 runtime.c 与编译器版本不一致」。
package runtimec

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

//go:embed data/runtime.c data/rt_*.inc data/plat/*.c
var embedded embed.FS

// Hash 返回嵌入运行时源码集合的内容哈希（用于挑选缓存目录）。
func Hash() string {
	h := sha256.New()
	h.Write([]byte("nsoar-cruntime-v1\x00"))
	_ = fs.WalkDir(embedded, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := embedded.ReadFile(p)
		if err != nil {
			return err
		}
		h.Write([]byte(p))
		h.Write([]byte{0})
		h.Write(b)
		h.Write([]byte{0})
		return nil
	})
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// Materialize 把嵌入的运行时源码写到 <base>/runtime-src-<hash>/，并返回其中
// runtime.c 的路径。已存在时直接复用。
func Materialize(base string) (string, error) {
	dir := filepath.Join(base, "runtime-src-"+Hash())
	rc := filepath.Join(dir, "runtime.c")
	if st, err := os.Stat(rc); err == nil && st.Size() > 0 {
		return rc, nil
	}
	if err := os.MkdirAll(base, 0o755); err != nil {
		return "", err
	}
	// 先写临时目录再原子改名：并发构建时多个进程可能同时首落盘。
	tmp := fmt.Sprintf("%s.%d.%d.tmp", dir, os.Getpid(), time.Now().UnixNano())
	defer os.RemoveAll(tmp)
	err := fs.WalkDir(embedded, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := embedded.ReadFile(p)
		if err != nil {
			return err
		}
		// 去掉嵌入目录的 data/ 前缀：落盘后与旧布局一致
		// （runtime.c、rt_*.inc、plat/*.c）。
		rel := strings.TrimPrefix(p, "data/")
		out := filepath.Join(tmp, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
			return err
		}
		return os.WriteFile(out, data, 0o644)
	})
	if err != nil {
		return "", err
	}
	if err := os.Rename(tmp, dir); err != nil {
		// 别的进程已经写好了（Windows 上 rename 到已存在目录会失败）。
		if st, statErr := os.Stat(rc); statErr == nil && st.Size() > 0 {
			return rc, nil
		}
		return "", err
	}
	return rc, nil
}
