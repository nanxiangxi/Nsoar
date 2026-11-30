package hostplat

import (
	"path/filepath"
	"strings"
	"testing"

	"Nsoar/codegen"
	soartc "Nsoar/toolchain"
)

func TestSelect(t *testing.T) {
	// 显式 target 优先
	p, err := Select(&soartc.Toolchain{}, "linux-amd64")
	if err != nil || p.Triple != "x86_64-unknown-linux-gnu" {
		t.Fatalf("explicit target: %v %v", p, err)
	}
	if _, err := Select(&soartc.Toolchain{}, "no-such"); err == nil {
		t.Fatalf("unknown explicit target should error")
	}
	// 无系统根：返回宿主平台
	host := codegen.DetectHostPlatform()
	p, err = Select(&soartc.Toolchain{}, "")
	if err != nil || p != host {
		t.Fatalf("no sysroot should return host: %v %v", p, err)
	}
}

// TestCompileLinkFlagsFor 覆盖 D317 的**按工具链单元**取参数：
// 单元决定 sysroot、resource-dir 与 runtime 库，三者必须一致。
func TestCompileLinkFlagsFor(t *testing.T) {
	// 用真实路径构造（filepath.Dir 的平台语义依赖它；Windows 上 "/x/bin/clang"
	// 的父目录是 "." 而不是 "/x/bin"）。
	base := t.TempDir()
	root := filepath.Join(base, "llvm")
	fullRoot := filepath.Join(base, "llvmfull")
	muslSr := filepath.Join(root, "x86_64-linux-musl")
	mingwSr := filepath.Join(root, "x86_64-w64-mingw32")

	musl := &soartc.ToolchainUnit{
		Clang:       filepath.Join(root, "bin", "clang"),
		Sysroot:     muslSr,
		Ld:          filepath.Join(root, "bin", "ld.lld"),
		Ar:          filepath.Join(root, "bin", "llvm-ar"),
		ResourceDir: filepath.Join(root, "lib", "clang", "23"),
	}
	plat := codegen.Platforms["linux-musl-amd64"]

	cf := CompileFlagsFor(musl, plat)
	assertHas(t, "compile flags", cf,
		"-resource-dir="+filepath.Join(root, "lib", "clang", "23"),
		"--sysroot="+muslSr,
		"--rtlib=libgcc")

	lf := LinkFlagsFor(musl, plat)
	assertHas(t, "link flags", lf, "--sysroot="+muslSr,
		"--rtlib=libgcc", "-static", "-fuse-ld=lld")

	// mingw：clang 就在该根下 → 不显式传 --sysroot（会破坏自动查找，D316），
	// 但 runtime 库要走 compiler-rt（随附 llvm-mingw 不带 libgcc）。
	mingw := &soartc.ToolchainUnit{
		Clang:   filepath.Join(root, "bin", "clang"),
		Sysroot: mingwSr,
		Ld:      filepath.Join(root, "bin", "ld.lld"),
	}
	wp := codegen.Platforms["windows-gnu-amd64"]
	for _, a := range CompileFlagsFor(mingw, wp) {
		if strings.HasPrefix(a, "--sysroot") {
			t.Errorf("mingw must not pass --sysroot when clang lives in that root: %v", a)
		}
	}
	lf = LinkFlagsFor(mingw, wp)
	if len(lf) != 2 || lf[0] != "--rtlib=compiler-rt" || lf[1] != "-fuse-ld=lld" {
		t.Errorf("mingw link flags = %v", lf)
	}

	// 官方发行包 clang 编 mingw 目标：clang 不在系统根里 → 必须显式给 sysroot。
	crossMingw := &soartc.ToolchainUnit{
		Clang:   filepath.Join(fullRoot, "bin", "clang"),
		Sysroot: mingwSr,
		Ld:      filepath.Join(fullRoot, "bin", "ld.lld"),
	}
	assertHas(t, "cross-mingw compile flags", CompileFlagsFor(crossMingw, wp),
		"--sysroot="+mingwSr)

	// 系统工具链：无单元参数
	if cf := CompileFlagsFor(nil, codegen.Platforms["linux-amd64"]); len(cf) != 0 {
		t.Errorf("nil unit compile flags = %v", cf)
	}
}

// TestSupportsLTO 跨架构目标必须关闭 ThinLTO（宿主后端无法产生目标代码）。
func TestSupportsLTO(t *testing.T) {
	if SupportsLTO(codegen.Platforms["linux-musl-riscv64"]) {
		t.Error("riscv64 must not enable LTO")
	}
	if SupportsLTO(codegen.Platforms["linux-musl-mips"]) {
		t.Error("mips must not enable LTO")
	}
	if SupportsLTO(codegen.Platforms["linux-musl-ppc64"]) {
		t.Error("ppc64 must not enable LTO")
	}
}

func assertHas(t *testing.T, what string, got []string, want ...string) {
	t.Helper()
	found := map[string]bool{}
	for _, a := range got {
		found[a] = true
	}
	for _, w := range want {
		if !found[w] {
			t.Errorf("%s missing %q: %v", what, w, got)
		}
	}
}
