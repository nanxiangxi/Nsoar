package build

// 预编译运行时包（<安装根>/lib/runtime/<triple>/）。
//
// 对照 Rust 的 sysroot：Rust 在 toolchain 目录里放预编译的 std rlib；这里
// 放 C 侧运行时、平台桩与 Nsoar 侧运行时的目标文件（runtime.o / plat.a /
// nsr-runtime.o + manifest.txt）。编译器构建用户程序时，若找到与目标三元组
// 和编译选项匹配的预编译包就直接链接——跳过运行时编译（首次构建不用再等
// Nsoar 侧运行时的 NIR 编译）；找不到（交叉编译/调试/ASan/regionDirect=off/
// clang 主版本不匹配等）则回退到内嵌源码按需编译。

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	hostplat "Nsoar/cmd/internal/hostplat"
	"Nsoar/codegen"
	soartc "Nsoar/toolchain"
)

// ExportRuntimeBundle 为指定目标编译一份预编译运行时包到 outDir。
//
// 目录内容：
//
//	runtime.o        C 侧运行时（-O2 + 与普通 release 构建相同的 flags）
//	plat.a           平台桩归档（按需抽取）
//	nsr-runtime.o    Nsoar 侧运行时（NIR → 目标文件）
//	manifest.txt     triple= / clang_major= / lto=
//
// 与普通 release 构建的默认选项一致（无 sanitize / debug，regionDirect=true）。
func ExportRuntimeBundle(target, sysroot, outDir string) error {
	tc := soartc.Resolve()
	platform, err := hostplat.Select(tc, target)
	if err != nil {
		return err
	}
	unit, unitSysroot := tc.SelectFor(platform.OS, platform.Triple)
	if unit == nil {
		return fmt.Errorf("工具链不支持目标 %s（clang %s）", platform.Triple, soartc.ShortClangVersion(tc.Version))
	}
	clangPath := unit.Clang
	if clangPath == "" {
		clangPath = tc.Clang
	}
	sr := sysroot
	if sr == "" {
		sr = unitSysroot
	}
	if sr != "" && unit.Sysroot != sr {
		unit.Sysroot = sr
	}
	runtimeC := findRuntimeC()
	if runtimeC == "" {
		return fmt.Errorf("找不到运行时源码 runtime.c")
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}

	// 1) C 侧运行时
	cObj := filepath.Join(outDir, "runtime.o")
	args := []string{"-c", "--target=" + platform.Triple, "-Wno-override-module", "-O2",
		"-ffunction-sections", "-fdata-sections", "-o", cObj, runtimeC}
	lto := canLTO(platform, false, "")
	if lto {
		args = append(args, ltoFlag)
	}
	args = append(args, hostplat.CompileFlagsFor(unit, platform)...)
	if err := runClang(clangPath, args); err != nil {
		return fmt.Errorf("编译 runtime.o 失败: %v", err)
	}

	// 2) 平台桩 → plat.a
	tmp, err := os.MkdirTemp("", "nsoar-runtime-bundle-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	var platObjs []string
	for i, src := range findRuntimeStubs(runtimeC, platform) {
		o := filepath.Join(tmp, fmt.Sprintf("plat-%d.o", i))
		a := []string{"-c", "--target=" + platform.Triple, "-o", o, src}
		a = append(a, hostplat.CompileFlagsFor(unit, platform)...)
		if err := runClang(clangPath, a); err != nil {
			return fmt.Errorf("编译平台桩 %s 失败: %v", filepath.Base(src), err)
		}
		platObjs = append(platObjs, o)
	}
	if len(platObjs) > 0 {
		ar := platformArchive(clangPath, platObjs, platform)
		if ar == "" {
			return fmt.Errorf("打包平台桩失败")
		}
		if err := copyFile(ar, filepath.Join(outDir, "plat.a")); err != nil {
			return err
		}
	}

	// 3) Nsoar 侧运行时（NIR → 目标文件）
	cfg := compileConfig{regionDirect: true}
	rtObj := compileEmbeddedRuntime(clangPath, platform, sr, cfg)
	if rtObj == "" {
		return fmt.Errorf("编译 Nsoar 侧运行时失败")
	}
	if err := copyFile(rtObj, filepath.Join(outDir, "nsr-runtime.o")); err != nil {
		return err
	}

	// 4) 清单
	major := clangMajorOf(clangPath)
	manifest := fmt.Sprintf("triple=%s\nclang_major=%s\nlto=%d\n", platform.Triple, major, boolToInt(lto))
	if err := os.WriteFile(filepath.Join(outDir, "manifest.txt"), []byte(manifest), 0o644); err != nil {
		return err
	}
	fmt.Printf("预编译运行时已生成: %s\n  triple=%s clang_major=%s lto=%d\n", outDir, platform.Triple, major, boolToInt(lto))
	return nil
}

// prebuiltRuntime 是一份可用的预编译运行时包。
type prebuiltRuntime struct {
	cObj   string // C 侧运行时
	platA  string // 平台桩归档（可空）
	nsrObj string // Nsoar 侧运行时
}

// findPrebuiltRuntime 查找 <exe 目录>/../lib/runtime/<triple>/ 的预编译运行时。
//
// 只有与生成时一致的编译选项才采用：release、无 sanitize/debug、
// regionDirect=true、默认环境变量；LTO 位码还要求 clang 主版本一致。
// 其余情况返回 nil，由内嵌源码按需编译。
func findPrebuiltRuntime(platform *codegen.TargetPlatform, cfg compileConfig, clangPath string) *prebuiltRuntime {
	if cfg.sanitize != "" || cfg.debugInfo || cfg.regionDirectOff || !cfg.regionDirect || cfg.cellParamOff {
		return nil
	}
	if os.Getenv("NSOAR_CFLAGS") != "" || os.Getenv("NSOAR_DEBUG_SCHED") != "" ||
		os.Getenv("NSOAR_VALUE_INLINE") == "0" || os.Getenv("NSOAR_STRUCT_HANDLES") == "0" {
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return nil
	}
	dir := filepath.Join(filepath.Dir(exe), "..", "lib", "runtime", platform.Triple)
	data, err := os.ReadFile(filepath.Join(dir, "manifest.txt"))
	if err != nil {
		return nil
	}
	m := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		if k, v, ok := strings.Cut(line, "="); ok {
			m[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	if m["triple"] != platform.Triple {
		return nil
	}
	lto := canLTO(platform, cfg.debugInfo, cfg.sanitize)
	if (m["lto"] == "1") != lto {
		return nil
	}
	// LTO 产物是 LLVM 位码，只能被同主版本的 clang 读取。
	if lto && m["clang_major"] != clangMajorOf(clangPath) {
		return nil
	}
	pre := &prebuiltRuntime{
		cObj:   filepath.Join(dir, "runtime.o"),
		nsrObj: filepath.Join(dir, "nsr-runtime.o"),
	}
	if st, err := os.Stat(pre.cObj); err != nil || st.Size() == 0 {
		return nil
	}
	if st, err := os.Stat(pre.nsrObj); err != nil || st.Size() == 0 {
		return nil
	}
	if st, err := os.Stat(filepath.Join(dir, "plat.a")); err == nil && st.Size() > 0 {
		pre.platA = filepath.Join(dir, "plat.a")
	}
	return pre
}

func runClang(clang string, args []string) error {
	cmd := exec.Command(clang, args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func copyFile(src, dst string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, data, 0o644)
}

var clangMajorRe = regexp.MustCompile(`(?i)clang version ([0-9]+)`)

// clangMajorOf 返回 clang 主版本（如 23），失败返回空串。
func clangMajorOf(clangPath string) string {
	out, err := exec.Command(clangPath, "--version").Output()
	if err != nil {
		return ""
	}
	if m := clangMajorRe.FindStringSubmatch(string(out)); len(m) == 2 {
		return m[1]
	}
	return ""
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
