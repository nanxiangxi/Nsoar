package env

import (
	"Nsoar/cli"
	hostplat "Nsoar/cmd/internal/hostplat"
	"Nsoar/cmd/version"
	soartc "Nsoar/toolchain"
	"os"
	"path/filepath"
)

// Command env — 打印当前安装/工具链的解析结果（对标 `zig env`）。
type Command struct{}

func (c *Command) Name() string  { return "env" }
func (c *Command) Usage() string { return "nsoar env" }
func (c *Command) Description() string {
	return "显示编译器路径、目标平台、随附工具链与缓存/标准库目录"
}

func (c *Command) Run(args []string) error {
	exe, _ := os.Executable()
	tc := soartc.Resolve()
	// 与实际构建一致：随附 mingw/musl 系统根时默认切到对应目标。
	plat, _ := hostplat.Select(tc, "")

	cacheDir := os.Getenv("NSOAR_CACHE_DIR")
	if cacheDir == "" {
		if uc, err := os.UserCacheDir(); err == nil && uc != "" {
			cacheDir = filepath.Join(uc, "nsoar", "obj")
		} else {
			cacheDir = filepath.Join(os.TempDir(), "nsoar", "obj")
		}
	}

	cli.PrintInfo("nsoar_exe:        %s\n", exe)
	cli.PrintInfo("version:          %s\n", version.Version)
	cli.PrintInfo("target:           %s\n", plat.Triple)
	cli.PrintInfo("toolchain_source: %s\n", tc.Source)
	if tc.Root != "" {
		cli.PrintInfo("toolchain_dir:    %s\n", tc.Root)
	}
	cli.PrintInfo("clang:            %s\n", tc.Clang)
	if tc.Version != "" {
		cli.PrintInfo("clang_version:    %s\n", tc.Version)
	}
	cli.PrintInfo("llvm_ar:          %s\n", tc.Ar)
	if tc.Sysroot != "" {
		kind := "mingw"
		if tc.SysrootKind == soartc.SysrootMusl {
			kind = "musl"
		}
		cli.PrintInfo("sysroot(%s):     %s\n", kind, tc.Sysroot)
	}
	if tc.Ld != "" {
		cli.PrintInfo("lld:              %s\n", tc.Ld)
	}
	cli.PrintInfo("stdlib_dir:       %s\n", stdlibDir(exe))
	cli.PrintInfo("global_cache_dir: %s\n", cacheDir)
	if !tc.Found {
		cli.PrintWarning("警告: 未定位到随附 clang，构建将回退到系统 PATH（可能缺失）\n")
	}
	return nil
}

// stdlibDir 定位标准库源码目录（与 nsoar std 的查找规则一致的精简版）。
func stdlibDir(exe string) string {
	var roots []string
	if exe != "" {
		dir := filepath.Dir(exe)
		roots = append(roots,
			filepath.Join(dir, "..", "pkg", "std"), // 安装：<根>/bin → <根>/pkg/std
			filepath.Join(dir, "pkg", "std"),
			filepath.Join(dir, "Nsoar", "pkg", "std"),
			filepath.Join(dir, "..", "Nsoar", "pkg", "std"),
		)
	}
	if cwd, err := os.Getwd(); err == nil {
		d := cwd
		for i := 0; i < 5; i++ {
			roots = append(roots, filepath.Join(d, "Nsoar", "pkg", "std"), filepath.Join(d, "pkg", "std"))
			d = filepath.Dir(d)
		}
	}
	for _, r := range roots {
		if fi, err := os.Stat(r); err == nil && fi.IsDir() {
			return r
		}
	}
	return "(未找到)"
}
