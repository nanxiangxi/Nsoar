// Package hostplat 的 SDK 系统根解析（D318）。
//
// 背景：跨平台编译到 macOS/iOS/Android/HarmonyOS 需要目标平台的 SDK
// （头文件 + 运行库）。这些 SDK 受许可限制（Apple）或体积巨大（NDK ~1GB），
// 因此不随编译器分发——与 Zig/Rust 的做法一致：编译器只负责**找到**它，
// 不负责**携带**它。
//
// 本文件负责「找」：从环境变量、常见安装位置、以及用户显式给的路径，
// 解析出真正该传给 clang 的 sysroot 目录。不同 SDK 的目录布局差异很大，
// 所以每种平台各有一个 resolver。
package hostplat

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// SDKLayout 描述某种 SDK 的根目录结构。
type SDKLayout struct {
	// EnvVars 按优先级尝试的环境变量（值为 SDK 根目录）。
	EnvVars []string
	// Candidates 相对 SDK 根目录的候选 sysroot 路径，按顺序尝试，
	// 第一个存在且含 include/ 的胜出。
	Candidates func(osName, arch, triple string) []string
	// SearchRoots 已知的 SDK 安装位置（相对系统根），用于自动发现。
	SearchRoots func() []string
}

// androidCandidates 返回 Android NDK 内 sysroot 的相对路径。
//
// NDK r23+ 的布局：
//
//	ndk/<版本>/toolchains/llvm/prebuilt/<host-tag>/sysroot
//
// host-tag 形如 windows-x86_64 / linux-x86_64 / darwin-x86_64。
// 旧版 NDK 把架构分目录，但那些版本早已不再支持，这里只处理当前布局。
func androidHostTag() string {
	switch runtime.GOOS {
	case "windows":
		return "windows-x86_64"
	case "darwin":
		if runtime.GOARCH == "arm64" {
			return "darwin-x86_64" // NDK 至今只有 x86_64 预编译包
		}
		return "darwin-x86_64"
	default:
		return "linux-x86_64"
	}
}

func androidCandidates(osName, arch, triple string) []string {
	tag := androidHostTag()
	return []string{
		filepath.Join("toolchains", "llvm", "prebuilt", tag, "sysroot"),
		// 某些发行版把 NDK 上层目录当作 SDK 根传入
		filepath.Join("ndk", "toolchains", "llvm", "prebuilt", tag, "sysroot"),
	}
}

// androidSearchRoots 返回常见的 NDK 安装位置。
func androidSearchRoots() []string {
	var roots []string
	home, _ := os.UserHomeDir()
	switch runtime.GOOS {
	case "windows":
		local := os.Getenv("LOCALAPPDATA")
		if local == "" && home != "" {
			local = filepath.Join(home, "AppData", "Local")
		}
		if local != "" {
			roots = append(roots, filepath.Join(local, "Android", "Sdk", "ndk"))
		}
		if home != "" {
			roots = append(roots, filepath.Join(home, "AppData", "Local", "Android", "Sdk", "ndk"))
		}
		roots = append(roots, `C:\Android\ndk`, `C:\android-ndk`)
	case "darwin":
		if home != "" {
			roots = append(roots, filepath.Join(home, "Library", "Android", "sdk", "ndk"))
		}
		roots = append(roots, "/usr/local/share/android-ndk", "/opt/homebrew/share/android-ndk")
	default:
		if home != "" {
			roots = append(roots, filepath.Join(home, "Android", "Sdk", "ndk"))
		}
		roots = append(roots, "/opt/android-ndk", "/usr/local/android-ndk")
	}
	return roots
}

// harmonyCandidates 返回 HarmonyOS SDK 内 sysroot 的相对路径。
//
// DevEco Studio 的 native SDK 布局（随版本略有差异）：
//
//	<harmony-sdk>/<版本>/native/sysroot
//	<harmony-sdk>/native/sysroot
func harmonyCandidates(osName, arch, triple string) []string {
	return []string{
		filepath.Join("native", "sysroot"),
		filepath.Join("sysroot"),
	}
}

// harmonySearchRoots 返回常见的 HarmonyOS SDK 位置。
func harmonySearchRoots() []string {
	var roots []string
	home, _ := os.UserHomeDir()
	if home != "" {
		roots = append(roots,
			filepath.Join(home, "AppData", "Local", "Huawei", "Sdk"),
			filepath.Join(home, "Library", "OpenHarmony", "Sdk"),
			filepath.Join(home, "OpenHarmony", "Sdk"),
		)
	}
	if ohos := os.Getenv("OHOS_SDK_HOME"); ohos != "" {
		roots = append(roots, ohos)
	}
	return roots
}

// appleCandidates 返回 Apple SDK 内的 sysroot 路径。
//
// 用户可能指向 SDK 本身（*.sdk 目录，里面直接有 usr/include），
// 也可能指向 Xcode 的 SDKs 父目录。两种都接受。
func appleCandidates(osName, arch, triple string) []string {
	return []string{"."}
}

// appleSearchRoots 返回常见的 Apple SDK 位置（仅在 macOS 上有意义）。
func appleSearchRoots() []string {
	if runtime.GOOS != "darwin" {
		return nil
	}
	return []string{
		"/Applications/Xcode.app/Contents/Developer/Platforms/MacOSX.platform/Developer/SDKs",
		"/Library/Developer/CommandLineTools/SDKs",
	}
}

// sdkLayouts 按平台 OS 名索引的 SDK 布局定义。
var sdkLayouts = map[string]SDKLayout{
	"android": {
		EnvVars:     []string{"ANDROID_NDK_HOME", "ANDROID_NDK_ROOT", "ANDROID_NDK"},
		Candidates:  androidCandidates,
		SearchRoots: androidSearchRoots,
	},
	"harmonyos": {
		EnvVars:     []string{"OHOS_NDK_HOME", "HARMONYOS_SDK_HOME"},
		Candidates:  harmonyCandidates,
		SearchRoots: harmonySearchRoots,
	},
	"darwin": {
		EnvVars:     []string{"NSOAR_MACOS_SDK", "SDKROOT"},
		Candidates:  appleCandidates,
		SearchRoots: appleSearchRoots,
	},
	"ios": {
		EnvVars:    []string{"NSOAR_IOS_SDK", "SDKROOT"},
		Candidates: appleCandidates,
		SearchRoots: func() []string {
			if runtime.GOOS != "darwin" {
				return nil
			}
			return []string{
				"/Applications/Xcode.app/Contents/Developer/Platforms/iPhoneOS.platform/Developer/SDKs",
			}
		},
	},
}

// ResolveSDKSysroot 为需要外部 SDK 的平台解析 sysroot 目录。
//
// 返回 (路径, 是否找到)。查找顺序：
//  1. 平台定义里的 SDKSysrootEnv 环境变量
//  2. 该 SDK 类型的通用环境变量（如 ANDROID_NDK_HOME）
//  3. 已知安装位置的自动发现（NDK：<版本> 子目录取最新的）
//
// 找到的路径必须含 include/ 目录才算数——避免把 SDK 根误当成 sysroot。
func ResolveSDKSysroot(osName, arch, triple, explicitEnv string) (string, bool) {
	if explicitEnv != "" {
		if v := strings.TrimSpace(os.Getenv(explicitEnv)); v != "" {
			if p, ok := resolveUnderRoot(v, osName, arch, triple); ok {
				return p, true
			}
		}
	}
	layout, ok := sdkLayouts[osName]
	if !ok {
		return "", false
	}
	for _, env := range layout.EnvVars {
		if v := strings.TrimSpace(os.Getenv(env)); v != "" {
			if p, ok := resolveUnderRoot(v, osName, arch, triple); ok {
				return p, true
			}
		}
	}
	if layout.SearchRoots == nil {
		return "", false
	}
	for _, root := range layout.SearchRoots() {
		if p, ok := resolveUnderRoot(root, osName, arch, triple); ok {
			return p, true
		}
	}
	return "", false
}

// resolveUnderRoot 在一个 SDK 根下解析 sysroot。
//
// 根目录可能是三种形态，都要接受：
//   - 已经是 sysroot 本身（如 macOS 的 *.sdk，根下直接有 include/）
//   - NDK 安装根（<root>/toolchains/llvm/prebuilt/<host>/sysroot）
//   - 版本目录的**父**目录（<root>/<版本>/toolchains/...，取最高版本）
func resolveUnderRoot(root, osName, arch, triple string) (string, bool) {
	if root == "" {
		return "", false
	}
	// 形态 1/2：根目录自身按布局解析。
	if p, ok := pickSysroot(root, osName, arch, triple); ok {
		return p, true
	}
	// 形态 3：逐个版本子目录尝试（降序，优先新版本）。
	for _, cand := range versionedEntries(root) {
		if p, ok := pickSysroot(cand, osName, arch, triple); ok {
			return p, true
		}
	}
	return "", false
}

// pickSysroot 在给定 SDK 根下按布局找真正的 sysroot（必须含 include/）。
func pickSysroot(root, osName, arch, triple string) (string, bool) {
	if root == "" {
		return "", false
	}
	layout, ok := sdkLayouts[osName]
	if !ok {
		return "", false
	}
	for _, rel := range layout.Candidates(osName, arch, triple) {
		cand := root
		if rel != "." {
			cand = filepath.Join(root, rel)
		}
		if hasInclude(cand) {
			return cand, true
		}
	}
	return "", false
}

// hasInclude 判断目录是否像一个 sysroot。
//
// 两种布局都要认：
//   - musl/mingw 风格：<root>/include
//   - NDK 风格：<root>/usr/include（Android sysroot 是 FHS 布局）
func hasInclude(dir string) bool {
	for _, sub := range []string{"include", filepath.Join("usr", "include")} {
		if st, err := os.Stat(filepath.Join(dir, sub)); err == nil && st.IsDir() {
			return true
		}
	}
	return false
}

// versionedEntries 列出 root 下的子目录（按名字降序，让新版本排在前面）。
// 目录不存在或为空时返回空切片。
func versionedEntries(root string) []string {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var dirs []string
	for _, e := range entries {
		if e.IsDir() {
			dirs = append(dirs, filepath.Join(root, e.Name()))
		}
	}
	// 版本号形如 26.1.10909125；字符串降序对同级版本足够，且不必引入
	// 语义化版本比较（NDK 的版本号也不是严格 semver）。
	sortStringsDesc(dirs)
	return dirs
}

// sortStringsDesc 对字符串切片做降序排序（避免为本文件引入 sort 依赖冲突）。
func sortStringsDesc(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] > s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

// AndroidLinkFlags 返回 Android 目标链接所需的额外参数（D318）。
//
// NDK 的布局与常规 Linux sysroot 差别很大，三处必须显式指定：
//  1. **API 级别目录**：库在 sysroot/usr/lib/<triple>/<api>/ 下（21、22…），
//     不指定时链接器只看 sysroot/usr/lib/<triple>/，那里没有 crtbegin。
//  2. **自带的 resource-dir**：compiler-rt 与 libunwind 在 NDK 的
//     lib/clang/<ver>/lib/linux/ 里，随附工具链的同名路径不存在。
//  3. **-landroid / -llog 等**：这些只在 NDK 里有。
//
// 找不到 sysroot 返回 nil（调用方会给出 SDK 缺失错误）。
func AndroidLinkFlags(sysroot, triple string) []string {
	if sysroot == "" {
		return nil
	}
	// sysroot 形如 <ndk>/toolchains/llvm/prebuilt/<tag>/sysroot，
	// prebuilt/<tag> 就是 NDK 工具链根（含 bin/ lib/clang）。
	prebuilt := filepath.Dir(sysroot)
	var out []string

	// 1. API 级别目录：取 sysroot/usr/lib/<arch>/<N> 里最大的 N。
	//    -L 供链接器找 -lxxx；-B 供 clang **驱动**找 crtbegin_dynamic.o /
	//    crtend_android.o 这类裸文件名的启动对象（它们不受 -L 影响）。
	archDir := filepath.Join(sysroot, "usr", "lib", androidArchOf(triple))
	if api := highestAPIDir(archDir); api != "" {
		apiDir := filepath.Join(archDir, api)
		out = append(out, "-L"+apiDir, "-B"+apiDir)
	}

	// NDK 不含 libgcc；clang 驱动对 unknown-linux 默认仍选 libgcc，
	// 链接期报 "unable to find library -lgcc"。显式选 compiler-rt：
	// NDK 的 resource-dir 里带 libclang_rt.builtins-<arch>-android.a。
	out = append(out, "--rtlib=compiler-rt")

	// 2. NDK 自带的 clang resource-dir（compiler-rt / libunwind）
	if rd := ndkResourceDir(prebuilt); rd != "" {
		out = append(out, "-resource-dir="+rd)
	}

	// 3. Android 专有库
	out = append(out, "-landroid", "-llog")

	// 4. NDK 的 libc++/libunwind 静态库（C 程序也要 libunwind：异常展开
	//    符号由它提供）。放在末尾，让前面的 -L 生效。
	out = append(out, "-l:libunwind.a", "-l:libc++_static.a", "-l:libc++abi.a")

	// 5. 32 位 ARM 的 8 字节原子操作没有内联展开，需要 libatomic。
	//    NDK 把按架构分的运行库放在 lib/clang/<ver>/lib/linux/<arch>/，
	//    不在 API 目录下（实测 r27c）。加 -L 后 -latomic 才找得到。
	if strings.HasPrefix(triple, "arm-") {
		if rd := ndkResourceDir(prebuilt); rd != "" {
			libDir := filepath.Join(rd, "lib", "linux", "arm")
			if st, err := os.Stat(filepath.Join(libDir, "libatomic.a")); err == nil && st.Size() > 0 {
				out = append(out, "-L"+libDir, "-latomic")
			}
		}
	}
	return out
}

// androidArchOf 把三元组映射为 NDK 库目录名。
func androidArchOf(triple string) string {
	switch {
	case strings.HasPrefix(triple, "aarch64"):
		return "aarch64-linux-android"
	case strings.HasPrefix(triple, "arm"):
		return "arm-linux-androideabi"
	case strings.HasPrefix(triple, "x86_64"):
		return "x86_64-linux-android"
	case strings.HasPrefix(triple, "i686"), strings.HasPrefix(triple, "i386"):
		return "i686-linux-android"
	}
	return triple
}

// highestAPIDir 在 archDir 下找出数字最大的 API 目录（21、22…）。
func highestAPIDir(archDir string) string {
	entries, err := os.ReadDir(archDir)
	if err != nil {
		return ""
	}
	best, bestN := "", 0
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		n := 0
		ok := true
		for _, c := range e.Name() {
			if c < '0' || c > '9' {
				ok = false
				break
			}
			n = n*10 + int(c-'0')
		}
		if ok && n > bestN {
			best, bestN = e.Name(), n
		}
	}
	return best
}

// ndkResourceDir 返回 NDK 自带的 clang 资源目录（含 lib/clang/<ver>）。
// HarmonyOSLinkFlags 返回 OpenHarmony（鸿蒙）目标链接所需的额外参数。
//
// OpenHarmony NDK 布局（`<sdk>/native/`）与 Android NDK 类似但有几处
// 关键差异，实测（native 26.0.0.38 / clang 15.0.4）：
//
//	sysroot/usr/lib/aarch64-linux-ohos/{Scrt1.o,crti.o,crtn.o,libc.so}
//	llvm/lib/clang/<ver>/lib/aarch64-linux-ohos/{clang_rt.crtbegin.o,
//	                                            libclang_rt.builtins.a}
//	llvm/lib/aarch64-linux-ohos/libunwind.a
//
// 因此必须显式给：
//  1. sysroot 自带 clang 的 **resource-dir**——crtbegin/crtend 与
//     compiler-rt 只在那里，宿主 clang 的 resource-dir 里没有
//     aarch64-linux-ohos 目标。
//  2. `-L<llvm>/lib/<triple>`——libunwind.a 在这里，不在 sysroot 里。
//
// 不给这两条时链接报 "cannot open crtbeginS.o" 与 "unable to find
// library -l:libunwind.a"（本地实测）。
//
// # 静态链接
//
// 鸿蒙同样是 musl libc，产物应当自包含（不依赖目标机 libc 版本，与其它
// musl 目标一致）。更重要的是：**动态链接会引入 OHOS 专有符号**——
// `<sys/select.h>` 的 FD_SET/FD_CLR 宏会调用 `__fd_chk()`，该符号只在
// OHOS 的 libc.so/libc.a 里，Alpine musl 根（qemu 运行验证用）没有，
// 于是 `Error relocating ... __fd_chk: symbol not found`（实测 10 个
// stdlib/net 用例失败）。static 链接把 OHOS 自己的 libc.a 编进产物，
// 既在真机上正确，也能在 Alpine musl 根下运行。
//
// # 用 NDK 自带的 lld 链接
//
// OHOS sysroot 的 `usr/lib/aarch64-linux-ohos/libc.a` 是 **LLVM 15 位码**
// （`Not an enum attribute (Producer: 'LLVM15.0.4' Reader: 'LLVM 18.1.3')`,
// 实测）。用宿主的 clang-18 lld 静态链接会直接拒绝该归档。NDK 自带
// `llvm/bin/ld.lld`（LLVM 15），能读自己的位码归档；宿主 clang 仍负责把
// `.ll`/运行时编成机器码 .o（关闭 LTO），lld-15 只做最终的 ELF 链接。
// 本地实测：clang-18 编机器码 .o + NDK lld-15 + OHOS libc.a → 静态
// aarch64 ELF，qemu-aarch64 下运行输出正确。
func HarmonyOSLinkFlags(ndkRoot, triple string) []string {
	if ndkRoot == "" {
		return nil
	}
	var out []string
	arch := ohosArchOf(triple)
	// 静态链接：产物自包含 OHOS libc（含 __fd_chk 等专有符号）。
	out = append(out, "-static")
	// 用 NDK 自带的 lld（LLVM 15）链接：只有它能读 OHOS libc.a 的 LLVM15 位码。
	if lld := ohosLld(ndkRoot); lld != "" {
		out = append(out, "-fuse-ld="+lld)
	}
	// 1. resource-dir：`<ndk>/llvm/lib/clang/<ver>`（取含目标目录的那一个）
	if rd := ohosResourceDir(ndkRoot, arch); rd != "" {
		out = append(out, "-resource-dir="+rd)
	}
	// NDK 不带 libgcc；compiler-rt 在 resource-dir 里。
	out = append(out, "--rtlib=compiler-rt")
	// 2. libunwind / libc++ 所在目录
	libDir := filepath.Join(ndkRoot, "llvm", "lib", arch)
	if st, err := os.Stat(filepath.Join(libDir, "libunwind.a")); err == nil && !st.IsDir() {
		out = append(out, "-L"+libDir)
	}
	// C 程序也要 libunwind（异常展开符号）。
	out = append(out, "-l:libunwind.a")
	return out
}

// ohosArchOf 把三元组映射为 OpenHarmony sysroot 里的库目录名。
func ohosArchOf(triple string) string {
	switch {
	case strings.HasPrefix(triple, "aarch64"):
		return "aarch64-linux-ohos"
	case strings.HasPrefix(triple, "arm"):
		return "arm-linux-ohos"
	case strings.HasPrefix(triple, "x86_64"):
		return "x86_64-linux-ohos"
	}
	return triple
}

// ohosResourceDir 在 <ndk>/llvm/lib/clang/<ver> 下找带 arch 子目录的那个。
func ohosResourceDir(ndkRoot, arch string) string {
	base := filepath.Join(ndkRoot, "llvm", "lib", "clang")
	entries, err := os.ReadDir(base)
	if err != nil {
		return ""
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		p := filepath.Join(base, e.Name())
		if st, err := os.Stat(filepath.Join(p, "lib", arch)); err == nil && st.IsDir() {
			return p
		}
	}
	return ""
}

// ohosLld 返回 NDK 自带的 ld.lld（LLVM 15），静态链接 OHOS libc.a 时必须用它。
// OHOS 的 libc.a 是 LLVM 15 位码，宿主 clang-18 的 lld 读不了。
func ohosLld(ndkRoot string) string {
	for _, name := range []string{"ld.lld", "ld.lld.exe", "lld", "lld.exe"} {
		p := filepath.Join(ndkRoot, "llvm", "bin", name)
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}

func ndkResourceDir(prebuilt string) string {
	base := filepath.Join(prebuilt, "lib", "clang")
	entries, err := os.ReadDir(base)
	if err != nil {
		return ""
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		p := filepath.Join(base, e.Name())
		if st, err := os.Stat(filepath.Join(p, "lib", "linux")); err == nil && st.IsDir() {
			return p
		}
	}
	return ""
}
