package toolchain

import (
	"archive/zip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// BundleOptions 描述一次"打包随附工具链"操作。
type BundleOptions struct {
	From    string // LLVM 根目录（其下有 bin/clang，或根目录本身含 clang）
	To      string // 目标 toolchain 目录（将写入 To/bin 与 To/VERSION）
	Force   bool   // 目标目录非空时是否覆盖
	Archive string // 可选：打包完成后额外生成 zip 归档的路径
}

// BundleResult 描述打包产物。
type BundleResult struct {
	Files   []string // 相对 To 的文件清单（bin/... 与 VERSION）
	Version string   // 探测到的 clang 版本（写入 VERSION）
}

// Bundle 把 From 指向的 LLVM 工具链（clang、llvm-ar 及 Windows 下同目录 DLL）
// 复制到 To，并写入 VERSION 清单，形成与发布版一致的随附目录布局。
//
// 要求 From 下的 clang 可执行（能报告版本），以保证随附的是一套可用工具链。
func Bundle(opts BundleOptions) (*BundleResult, error) {
	clang, ar, ok := clangInRoot(opts.From)
	if !ok {
		return nil, fmt.Errorf("%w: %s", errBadSource, opts.From)
	}
	if opts.To == "" {
		return nil, fmt.Errorf("未指定目标目录")
	}
	if !opts.Force {
		if empty, err := dirEmpty(opts.To); err != nil {
			return nil, err
		} else if !empty {
			return nil, fmt.Errorf("%w: %s（使用 --force 覆盖）", errTargetNotEmpty, opts.To)
		}
	}
	version := probeVersion(clang)
	if version == "" {
		return nil, fmt.Errorf("%w: 无法执行 %s --version", errNotRunnable, clang)
	}

	res := &BundleResult{Version: version}
	if isSysrootTree(opts.From) {
		if err := bundleSysrootTree(opts.From, opts.To, res); err != nil {
			return nil, err
		}
	} else {
		binDir := filepath.Join(opts.To, "bin")
		if err := os.MkdirAll(binDir, 0o755); err != nil {
			return nil, err
		}
		type srcDst struct{ src, dst string }
		var plan []srcDst
		add := func(src, base string) {
			plan = append(plan, srcDst{src, filepath.Join(binDir, base)})
		}
		add(clang, filepath.Base(clang))
		if ar != "" && ar != "llvm-ar" && isFile(ar) {
			add(ar, filepath.Base(ar))
		}
		// Windows 发布版 clang 依赖同目录 DLL（libclang-cpp、LLVM-C 等）。
		if runtime.GOOS == "windows" {
			if entries, err := os.ReadDir(filepath.Dir(clang)); err == nil {
				for _, e := range entries {
					if e.IsDir() || !strings.EqualFold(filepath.Ext(e.Name()), ".dll") {
						continue
					}
					add(filepath.Join(filepath.Dir(clang), e.Name()), e.Name())
				}
			}
		}
		for _, p := range plan {
			if err := copyFile(p.src, p.dst); err != nil {
				return nil, err
			}
			rel, _ := filepath.Rel(opts.To, p.dst)
			res.Files = append(res.Files, filepath.ToSlash(rel))
		}
	}

	if err := os.WriteFile(filepath.Join(opts.To, "VERSION"), []byte(version+"\n"), 0o644); err != nil {
		return nil, err
	}
	res.Files = append(res.Files, "VERSION")

	if opts.Archive != "" {
		if err := zipDir(opts.To, opts.Archive); err != nil {
			return nil, err
		}
	}
	return res, nil
}

func dirEmpty(dir string) (bool, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return true, nil
		}
		return false, err
	}
	return len(entries) == 0, nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// zipDir 把 dir 下所有文件打成 zip（相对路径保留，作为压缩包内路径）。
func zipDir(dir, archive string) error {
	if err := os.MkdirAll(filepath.Dir(archive), 0o755); err != nil {
		return err
	}
	f, err := os.Create(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	err = filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		w, err := zw.Create(filepath.ToSlash(rel))
		if err != nil {
			return err
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		_, err = io.Copy(w, in)
		return err
	})
	if err != nil {
		zw.Close()
		return err
	}
	return zw.Close()
}

// isMingwTree 判断 root 是否 llvm-mingw 式布局（含 mingw 系统根）。
func isMingwTree(root string) bool { return mingwSysroot(root) != "" }

// isSysrootTree 判断 root 是否随附系统根布局（mingw 或 musl）。
func isSysrootTree(root string) bool { return mingwSysroot(root) != "" || muslSysroot(root) != "" }

// mingwSkipDll 列出随附时可省略的 DLL（调试器/Python/OpenMP 等）。
// 例外：ASan 动态运行库（libclang_rt.asan_dynamic-*.dll，约 1.4MB）要保留，
// 否则随附工具链下 `nsoar build --asan` 能链接但 exe 启动即 DLL_NOT_FOUND。
func mingwSkipDll(lower string) bool {
	if strings.HasPrefix(lower, "libclang_rt.asan_dynamic") && strings.HasSuffix(lower, ".dll") {
		return false
	}
	for _, p := range []string{"liblldb", "libpython", "libffi", "libomp", "libclang_rt."} {
		if strings.HasPrefix(lower, p) {
			return true
		}
	}
	return false
}

// bundleSysrootTree 按「随附系统根」布局打包（llvm-mingw 或 Linux+musl 同构）：
// bin（clang/lld/llvm-ar + cfg + 必需 DLL）、系统根目录（<triple>/）、头文件（include/，
// mingw 才有）与 clang 资源目录（lib/clang/<ver>）。
func bundleSysrootTree(root, to string, res *BundleResult) error {
	binSrc := filepath.Join(root, "bin")
	binDst := filepath.Join(to, "bin")
	if err := os.MkdirAll(binDst, 0o755); err != nil {
		return err
	}
	keepExe := map[string]bool{
		"clang.exe": true, "clang++.exe": true,
		"ld.lld.exe": true, "lld.exe": true, "lld-link.exe": true,
		"llvm-ar.exe": true, "llvm-ranlib.exe": true, "llvm-objdump.exe": true,
		"clang": true, "clang++": true,
		"ld.lld": true, "lld": true, "lld-link": true,
		"llvm-ar": true, "llvm-ranlib": true, "llvm-objdump": true,
	}
	entries, err := os.ReadDir(binSrc)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		lower := strings.ToLower(name)
		switch {
		case strings.HasSuffix(lower, ".cfg"):
		case keepExe[name]:
		case strings.HasPrefix(lower, "clang-") && strings.HasSuffix(lower, ".exe"):
		case strings.HasPrefix(lower, "clang-") && !strings.Contains(lower, "."):
		case strings.HasSuffix(lower, ".dll") && !mingwSkipDll(lower):
		default:
			continue
		}
		if err := copyFile(filepath.Join(binSrc, name), filepath.Join(binDst, name)); err != nil {
			return err
		}
	}

	sysroot := mingwSysroot(root)
	if sysroot == "" {
		sysroot = muslSysroot(root)
	}
	tripleDir := filepath.Base(sysroot)
	if err := copyTree(sysroot, filepath.Join(to, tripleDir)); err != nil {
		return err
	}
	if isDirPath(filepath.Join(root, "include")) {
		if err := copyTree(filepath.Join(root, "include"), filepath.Join(to, "include")); err != nil {
			return err
		}
	}
	// clang 资源：lib/clang/<ver>/include 与 lib/windows（跳过其它目标 lib/linux 等）。
	if vers, err := os.ReadDir(filepath.Join(root, "lib", "clang")); err == nil {
		for _, v := range vers {
			if !v.IsDir() {
				continue
			}
			src := filepath.Join(root, "lib", "clang", v.Name())
			dst := filepath.Join(to, "lib", "clang", v.Name())
			if isDirPath(filepath.Join(src, "include")) {
				if err := copyTree(filepath.Join(src, "include"), filepath.Join(dst, "include")); err != nil {
					return err
				}
			}
			winLib := filepath.Join(src, "lib", "windows")
			if isDirPath(winLib) {
				if err := copyTree(winLib, filepath.Join(dst, "lib", "windows")); err != nil {
					return err
				}
			}
		}
	}

	res.Files = append(res.Files, "bin/", tripleDir+"/", "include/", "lib/clang/")
	return nil
}

// copyTree 递归复制目录。
func copyTree(src, dst string) error {
	return filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		return copyFile(path, target)
	})
}

func isDirPath(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}
