// Command doctor — 安装/工具链/缓存自检（对标 flutter doctor 的最小版）。
package doctor

import (
	"Nsoar/cli"
	hostplat "Nsoar/cmd/internal/hostplat"
	"Nsoar/cmd/version"
	soartc "Nsoar/toolchain"
	"fmt"
	"os"
	"path/filepath"
)

type Command struct{}

func (c *Command) Name() string  { return "doctor" }
func (c *Command) Usage() string { return "nsoar doctor" }
func (c *Command) Description() string {
	return "检查编译器/LLVM/标准库/缓存是否可用"
}

func (c *Command) Run(args []string) error {
	problems := 0
	ok := func(format string, a ...any) { fmt.Printf("[ok]   "+format+"\n", a...) }
	bad := func(format string, a ...any) {
		problems++
		fmt.Printf("[fail] "+format+"\n", a...)
	}

	exe, err := os.Executable()
	if err == nil && exe != "" {
		ok("nsoar 可执行文件: %s", exe)
	} else {
		bad("无法定位 nsoar 可执行文件: %v", err)
	}
	ok("版本: %s", version.Version)

	tc := soartc.Resolve()
	if tc.Found && tc.Clang != "" {
		ok("LLVM 工具链: %s (%s)", tc.Clang, tc.Source)
	} else {
		bad("未找到 LLVM 工具链（设置 NSOAR_TOOLCHAIN 或随附 llvm/）")
	}
	if tc.Ar != "" {
		if _, err := os.Stat(tc.Ar); err == nil {
			ok("llvm-ar: %s", tc.Ar)
		} else {
			bad("llvm-ar 不可用: %s", tc.Ar)
		}
	}
	if plat, err := hostplat.Select(tc, ""); err == nil {
		ok("目标平台: %s", plat.Triple)
	} else {
		bad("无法选择目标平台: %v", err)
	}

	stdDir := findStdlib(exe)
	if stdDir == "" {
		bad("未找到标准库目录（pkg/std）")
	} else {
		ok("标准库源码: %s", stdDir)
		libDir := filepath.Join(filepath.Dir(stdDir), "lib")
		if n := countLibs(libDir); n > 0 {
			ok("标准库静态库: %s（%d 个）", libDir, n)
		} else {
			// pkg/lib 只是可选的预编译产物（nsoar std 生成），构建并不依赖它；
			// 发布压缩包默认不包含，因此不算问题。
			fmt.Printf("[info] 标准库静态库未预编译（可选，运行 nsoar std 可生成）: %s\n", libDir)
		}
	}

	cache := os.Getenv("NSOAR_CACHE_DIR")
	if cache == "" {
		if uc, err := os.UserCacheDir(); err == nil && uc != "" {
			cache = filepath.Join(uc, "nsoar", "obj")
		} else {
			cache = filepath.Join(os.TempDir(), "nsoar", "obj")
		}
	}
	if err := os.MkdirAll(cache, 0755); err != nil {
		bad("缓存目录不可创建: %s: %v", cache, err)
	} else {
		f, err := os.CreateTemp(cache, "doctor-*")
		if err != nil {
			bad("缓存目录不可写: %s: %v", cache, err)
		} else {
			name := f.Name()
			f.Close()
			os.Remove(name)
			ok("缓存目录可写: %s", cache)
		}
	}

	if problems > 0 {
		return cli.Errorf(cli.ExitGeneral, "自检发现 %d 个问题", problems)
	}
	fmt.Println("自检通过。")
	return nil
}

func findStdlib(exe string) string {
	var roots []string
	if exe != "" {
		d := filepath.Dir(exe)
		roots = append(roots,
			filepath.Join(d, "..", "pkg", "std"),
			filepath.Join(d, "pkg", "std"),
			filepath.Join(d, "..", "..", "Nsoar", "pkg", "std"),
			filepath.Join(d, "Nsoar", "pkg", "std"),
		)
	}
	if wd, err := os.Getwd(); err == nil {
		for x := wd; ; x = filepath.Dir(x) {
			roots = append(roots, filepath.Join(x, "Nsoar", "pkg", "std"), filepath.Join(x, "pkg", "std"))
			if filepath.Dir(x) == x {
				break
			}
		}
	}
	for _, r := range roots {
		if st, err := os.Stat(r); err == nil && st.IsDir() {
			return r
		}
	}
	return ""
}

func countLibs(dir string) int {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	n := 0
	for _, e := range entries {
		if e.IsDir() {
			n++
		}
	}
	return n
}
