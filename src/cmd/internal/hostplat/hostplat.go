// Package hostplat 统一「随附工具链 + 宿主平台 → 实际目标平台」的选择规则，
// 供 build/std/env 共用，避免三处逻辑漂移。
package hostplat

import (
	"Nsoar/codegen"
	soartc "Nsoar/toolchain"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Select 选择目标平台：
//   - 显式 --target 优先；
//   - Windows 且随附 mingw 系统根 → windows-gnu-<arch>；
//   - Linux 且随附 musl 系统根  → linux-musl-<arch>；
//   - 否则宿主平台（系统编译器/系统库）。
func Select(tc *soartc.Toolchain, explicit string) (*codegen.TargetPlatform, error) {
	if explicit != "" {
		return codegen.GetPlatform(explicit)
	}
	host := codegen.DetectHostPlatform()
	key := archKey(host.Arch)
	if host.IsWindows && tc.HasMingw() {
		if p, ok := codegen.Platforms["windows-gnu-"+key]; ok {
			return p, nil
		}
	}
	if host.OS == "linux" && tc.HasMusl() {
		if p, ok := codegen.Platforms["linux-musl-"+key]; ok {
			return p, nil
		}
	}
	return host, nil
}

func archKey(arch string) string {
	if arch == "x86_64" {
		return "amd64"
	}
	return arch
}

// ohosNDKRoot 返回 HarmonyOS 目标的 OpenHarmony NDK 根（空 = 非目标或无 sysroot）。
// unit.Sysroot 形如 <ndk>/sysroot，含 llvm/ 与 sysroot/ 的 NDK 根就是它的上一级。
func ohosNDKRoot(p *codegen.TargetPlatform, unit *soartc.ToolchainUnit) string {
	if p == nil || unit == nil || p.OS != "harmonyos" || unit.Sysroot == "" {
		return ""
	}
	return filepath.Dir(unit.Sysroot)
}

// CompileFlagsFor 返回**指定工具链单元**编译该目标所需的参数（D317）。
//
// 与 CompileFlags 的差别：sysroot 与 runtime 库都由单元决定，因为不同单元
// 的能力不同——随附 llvm-mingw 带 mingw 运行库但没有 libgcc，官方发行包带
// compiler-rt，musl 系统根本身带 libgcc。选错 runtime 库会得到链接期
// "unable to find library -lgcc" 这类与真实原因无关的报错。
func CompileFlagsFor(unit *soartc.ToolchainUnit, p *codegen.TargetPlatform) []string {
	if unit == nil {
		return nil
	}
	var out []string
	// HarmonyOS：NDK 自带 clang 的 resource-dir 必须**替代**宿主单元的那个
	// （宿主 resource-dir 里没有 aarch64-linux-ohos 目标）。
	ohosNDK := ohosNDKRoot(p, unit)
	if unit.ResourceDir != "" && ohosNDK == "" {
		// 官方发行包的资源目录与 llvm-mingw 布局不同，必须显式指定。
		// 注意：mingw 目标也要传——不在随附 llvm-mingw 目录里运行时，
		// clang 靠自身位置找不到内置头（stddef.h/stdarg.h），
		// 表现为 "stdlib.h not found"，与 sysroot 无关（D317）。
		out = append(out, "-resource-dir="+unit.ResourceDir)
	}
	if sr := unit.Sysroot; sr != "" {
		// mingw 目标：随附 llvm-mingw 的 clang 会按自身位置自动定位
		// <root>/include 与 <root>/<triple>/lib，显式 --sysroot 反而会破坏
		// 自动查找（D316）。但**只有当 clang 就在那个根里**才成立——用官方
		// 发行包的 clang 编 mingw 目标时它找不到随附头文件，必须显式给。
		explicitOK := !isWindowsGnu(p.Triple) || !clangOwnsSysroot(unit.Clang, sr)
		if explicitOK {
			out = append(out, "--sysroot="+sr)
			// 补 -I：部分 sysroot（测试桩、自定义 SDK）不遵循 clang 的
			// 默认 <sysroot>/usr/include 查找规则。NDK 是 FHS 布局，
			// 顶层没有 include/，此时不加（--sysroot 已能覆盖）。
			if st, err := os.Stat(filepath.Join(sr, "include")); err == nil && st.IsDir() {
				out = append(out, "-I"+filepath.Join(sr, "include"))
			}
		}
	}
	out = append(out, runtimeLibFlag(p.Triple))
	// HarmonyOS 编译期：NDK 的 resource-dir 提供 crt 与 compiler-rt。
	if ohosNDK != "" {
		arch := ohosArchOf(p.Triple)
		if rd := ohosResourceDir(ohosNDK, arch); rd != "" {
			out = append(out, "-resource-dir="+rd)
		}
		// OpenHarmony SDK 的 sysroot 是**分架构头的 FHS 布局**：
		//   公共头（stdio.h/string.h…）在  <sysroot>/usr/include/
		//   架构头（bits/alltypes.h、asm/…）在 <sysroot>/usr/include/<arch>/
		// `--sysroot` 只会把 <sysroot>/usr/include 加进搜索路径，而 musl 的
		// stdio.h 里写的是 `#include <bits/alltypes.h>` —— 架构目录不给就
		// 报 "bits/libc-header-start.h file not found"（本地实测）。
		// 用 -isystem 而非 -I：这些是系统头，必须排在宿主 /usr/include
		// 之前且不参与 -Wunused 告警（宿主 glibc 头会抢先命中同名文件）。
		if sr := unit.Sysroot; sr != "" {
			inc := filepath.Join(sr, "usr", "include")
			if st, err := os.Stat(inc); err == nil && st.IsDir() {
				out = append(out, "-isystem", inc)
			}
			archInc := filepath.Join(inc, arch)
			if st, err := os.Stat(archInc); err == nil && st.IsDir() {
				out = append(out, "-isystem", archInc)
			}
		}
	}
	// iOS 必须显式给部署目标：不给时 clang 认为目标过老而禁用 TLS
	// （"thread-local storage is not supported for the current target"），
	// 运行时全部 thread_local 状态都会编译失败。CI 探针实测 13.0 可用。
	if p.OS == "ios" {
		if strings.Contains(p.Triple, "ios-simulator") {
			out = append(out, "-mios-simulator-version-min=13.0")
		} else {
			out = append(out, "-mios-version-min=13.0")
		}
	}
	return out
}

// RuntimeLibFlag 按目标与单元能力选择 runtime 库（--rtlib=...）。
//
// 规则（全部来自实测）：
//   - musl 目标 → libgcc：随附的 musl 系统根内自带 libgcc.a，而 clang 发行版
//     普遍不带 *-linux-musl 的 compiler-rt。
//   - Windows gnu 目标 → compiler-rt：llvm-mingw 与官方发行包都带
//     libclang_rt.builtins-<arch>.a，但两者都没有 mingw 的 libgcc。
//   - 其余（宿主 Linux/macOS）→ 不自带 sysroot，交给 clang 默认选择。
func runtimeLibFlag(triple string) string {
	switch {
	case strings.Contains(triple, "musl"):
		return "--rtlib=libgcc"
	case strings.Contains(triple, "windows-gnu") || strings.Contains(triple, "mingw32"):
		return "--rtlib=compiler-rt"
	}
	return ""
}

// SupportsLTO 报告该目标能否安全启用 ThinLTO（D317）。
//
// ThinLTO 的优化后端跑在**宿主**进程里，只用宿主 CPU 后端。给非宿主架构
// 编位码再用宿主 LTO 后端合并，产出的是宿主架构的代码——链接期表现为
// 一堆莫名缺失的编译器内建函数（__floatdidf / __gtdf2 等）。实测 riscv64
// 上必失败；同类目标（mips/ppc/s390x/loong64）同理。
//
// 判断依据：只对「与宿主同架构」的目标启用。宿主架构取自 Targets 表里
// windows-amd64 这类名称的 arm64/x86_64 一致部分；简化起见用目标三元组的
// 架构前缀与 runtime.GOARCH 比对。
func SupportsLTO(p *codegen.TargetPlatform) bool {
	// HarmonyOS 目标关闭 LTO：其 libc.a 是 LLVM 15 位码，链接必须用 NDK 的
	// lld-15；宿主 clang-18 产出的 LTO 位码它读不了。所以 IR/运行时都必须
	// 编成机器码 .o（-fno-lto），即便宿主与目标同架构（arm64 host）。
	if p != nil && p.OS == "harmonyos" {
		return false
	}
	host := runtime.GOARCH // amd64 / arm64 / 386 / arm
	arch := p.Arch
	// 平台表用 x86_64/arm64/arm/386/riscv64/... 这类写法，先归一化。
	switch arch {
	case "x86_64":
		arch = "amd64"
	}
	switch arch {
	case "amd64", "arm64", "386":
		return arch == host
	}
	// arm / riscv64 / mips* / ppc64* / s390x / loong64：一律不启用。
	return false
}

// LinkFlagsFor 返回**指定工具链单元**链接该目标所需的参数（D317）。
func LinkFlagsFor(unit *soartc.ToolchainUnit, p *codegen.TargetPlatform) []string {
	if unit == nil {
		return nil
	}
	var out []string
	// HarmonyOS：NDK 自带 clang 的 resource-dir 必须**替代**宿主单元的那个。
	// 宿主 clang 的 resource-dir 里没有 aarch64-linux-ohos 目标，
	// crtbegin/crtend 与 compiler-rt 都找不到（实测 "cannot open
	// crtbeginS.o"）。resource-dir 重复出现时 clang 取其一，所以这里
	// 直接不追加 unit.ResourceDir。
	ohosNDK := ohosNDKRoot(p, unit)
	if unit.ResourceDir != "" && ohosNDK == "" {
		out = append(out, "-resource-dir="+unit.ResourceDir)
	}
	musl := strings.Contains(p.Triple, "musl")
	if unit.Sysroot != "" && (!isWindowsGnu(p.Triple) || !clangOwnsSysroot(unit.Clang, unit.Sysroot)) {
		out = append(out, "--sysroot="+unit.Sysroot)
		// musl 目标走**静态链接**：产物不依赖目标机 libc 版本，
		// 跨发行版可直接运行（这是随附 musl 根的主要价值）。
		if musl {
			out = append(out, "-static")
		}
	}
	if rt := runtimeLibFlag(p.Triple); rt != "" {
		out = append(out, rt)
	}
	if unit.Ld != "" && (p.IsWindows || p.OS == "linux") && isGnuLike(p.Triple) {
		out = append(out, "-fuse-ld=lld")
	}
	// musl 静态链接需要显式带上 libatomic：运行时通道/调度用的是
	// __atomic_load_8 / __atomic_compare_exchange_8，32 位目标与部分 64 位
	// 目标（riscv64、mips*）没有内联展开，必须由 libatomic 提供（D317）。
	// x86_64/aarch64 上这些操作全部能内联，musl.cc 的这两个包也不带
	// libatomic——所以**按系统根中是否真有该库**决定，而不是按架构硬编码。
	if musl && unit.Sysroot != "" {
		if st, err := os.Stat(filepath.Join(unit.Sysroot, "lib", "libatomic.a")); err == nil && st.Size() > 0 {
			out = append(out, "-latomic")
		}
	}
	// Android：NDK 布局特殊（API 目录、自带 resource-dir、专有库），
	// 全部由 AndroidLinkFlags 补齐（D318）。
	if p.OS == "android" {
		out = append(out, AndroidLinkFlags(unit.Sysroot, p.Triple)...)
	}
	// HarmonyOS：OpenHarmony NDK 的 resource-dir / libunwind 不在 sysroot 里。
	if ohosNDK != "" {
		out = append(out, HarmonyOSLinkFlags(ohosNDK, p.Triple)...)
	}
	// 与编译期一致：部署目标决定 TLS/load command，链接也必须带。
	if p.OS == "ios" {
		if strings.Contains(p.Triple, "ios-simulator") {
			out = append(out, "-mios-simulator-version-min=13.0")
		} else {
			out = append(out, "-mios-version-min=13.0")
		}
	}
	return out
}

// isGnuLike 判断是否 mingw/musl 这类需要自备链接器的目标。
func isGnuLike(triple string) bool {
	return strings.Contains(triple, "windows-gnu") ||
		strings.Contains(triple, "mingw32") ||
		strings.Contains(triple, "musl")
}

// isWindowsGnu 判断是否 mingw 目标（显式 --sysroot 需谨慎，见 D316）。
func isWindowsGnu(triple string) bool {
	return strings.Contains(triple, "windows-gnu") || strings.Contains(triple, "mingw32")
}

// clangOwnsSysroot 报告 clang 是否就是这个系统根的"原配"（位于
// <root>/bin，而系统根是 <root>/<triple>）。只有原配 clang 才能靠自身
// 位置自动找到 <root>/include；换用别的 clang 时必须显式给 --sysroot，
// 否则连内置头都找不到（D317）。
//
// 用字符串归一化判断而不是 filepath.Rel：clang 与系统根可能来自不同
// 驱动器/前缀（官方发行包副本 vs 主根），Rel 在这种输入上会失败。
func clangOwnsSysroot(clang, sysroot string) bool {
	root := filepath.Dir(sysroot) // <root>/<triple> → <root>
	clangDir := filepath.Dir(clang)
	return samePath(clangDir, root) || samePath(clangDir, filepath.Join(root, "bin"))
}

// samePath 比较两个路径是否指向同一位置。路径分隔符统一后再比，
// 忽略大小写（Windows 语义）。
func samePath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	norm := func(p string) string {
		p = strings.ReplaceAll(p, "\\", "/")
		for strings.HasSuffix(p, "/") && len(p) > 1 {
			p = p[:len(p)-1]
		}
		return strings.ToLower(p)
	}
	return norm(a) == norm(b)
}

// PlatformLinkLibs 返回平台汇编桩（src/runtime/plat/*.s）所引用的系统库。
// 只在链接了平台桩时追加，避免给纯 Nsoar 程序引入无用依赖。
//
// Windows：
//   - synchronization → WaitOnAddress / WakeByAddress{Single,All}
//   - kernel32        → CreateThread / Sleep / GetActiveProcessorCount / ExitThread
//
// Linux/macOS：syscall 桩直接发 syscall 指令，不需要额外库。
func PlatformLinkLibs(p *codegen.TargetPlatform) []string {
	if p.IsWindows {
		return []string{"-lsynchronization", "-lkernel32", "-luser32", "-lgdi32"}
	}
	return nil
}
