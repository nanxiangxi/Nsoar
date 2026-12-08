package codegen

import (
	"fmt"
	"runtime"
	"sort"
	"strconv"
	"strings"
)

// ============================================================================
// 跨平台支持
//
// 支持的目标平台：
//   桌面：Windows x86_64/arm64, Linux x86_64/arm64, macOS x86_64/arm64
//   移动：Android arm64, iOS arm64, HarmonyOS arm64
//   嵌入式：Linux arm (32-bit)
// ============================================================================

// TargetPlatform 目标平台
type TargetPlatform struct {
	Triple     string
	DataLayout string
	OS         string // windows, linux, darwin, android, ios, harmonyos
	Arch       string // x86_64, arm64, arm
	IsWindows  bool
	IsMobile   bool
	// SDKSysrootEnv 环境变量名：指向该平台**必须由用户提供**的系统 SDK 根
	// （Apple SDK / Android NDK / HarmonyOS SDK）。
	//
	// 为什么必须用户提供：这些 SDK 受许可限制（Apple）或体积巨大
	// （NDK ~1GB），不能随编译器分发。随附的只有 mingw（Windows）与
	// musl（部分 Linux 架构）。
	SDKSysrootEnv string
	// SDKSysrootHint 用户未提供 SDK 时的补充说明（怎么装、指到哪）。
	SDKSysrootHint string
}

// Platform 定义
var Platforms = map[string]*TargetPlatform{
	// === 桌面 ===
	"windows-amd64": {
		Triple:     "x86_64-pc-windows-msvc",
		DataLayout: "e-m:w-p270:32:32-p271:32:32-p272:64:64-i64:64-f80:128-n8:16:32:64-S128",
		OS:         "windows", Arch: "x86_64", IsWindows: true,
	},
	"windows-arm64": {
		Triple:     "aarch64-pc-windows-msvc",
		DataLayout: "e-m:w-p270:32:32-p271:32:32-p272:64:64-i64:64-i128:128-f80:128-n8:16:32:64-S128",
		OS:         "windows", Arch: "arm64", IsWindows: true,
	},
	// windows-gnu：使用随附 mingw-w64（UCRT）系统根 + lld 链接，
	// 无需安装 MSVC/Windows SDK（对应 Zig 的 x86_64-windows-gnu 目标）。
	"windows-gnu-amd64": {
		Triple:     "x86_64-w64-windows-gnu",
		DataLayout: "e-m:w-p270:32:32-p271:32:32-p272:64:64-i64:64-f80:128-n8:16:32:64-S128",
		OS:         "windows", Arch: "x86_64", IsWindows: true,
	},
	"windows-gnu-arm64": {
		Triple:     "aarch64-w64-windows-gnu",
		DataLayout: "e-m:w-p270:32:32-p271:32:32-p272:64:64-i64:64-i128:128-f80:128-n8:16:32:64-S128",
		OS:         "windows", Arch: "arm64", IsWindows: true,
	},
	"linux-amd64": {
		Triple:     "x86_64-unknown-linux-gnu",
		DataLayout: "e-m:e-p270:32:32-p271:32:32-p272:64:64-i64:64-f80:128-n8:16:32:64-S128",
		OS:         "linux", Arch: "x86_64",
	},
	"linux-arm64": {
		Triple:     "aarch64-unknown-linux-gnu",
		DataLayout: "e-m:e-i8:8:32-i16:16:32-i64:64-i128:128-n32:64-S128",
		OS:         "linux", Arch: "arm64",
	},
	"linux-arm": {
		Triple:     "arm-unknown-linux-gnueabihf",
		DataLayout: "e-m:e-p:32:32-Fi8-i64:64-v128:64:128-a:0:32-n32-S64",
		OS:         "linux", Arch: "arm",
	},
	"linux-riscv64": {
		Triple:     "riscv64-unknown-linux-gnu",
		DataLayout: "e-m:e-p:64:64-i64:64-i128:128-n32:64-S128",
		OS:         "linux", Arch: "riscv64",
	},
	"linux-loong64": {
		Triple:     "loongarch64-unknown-linux-gnu",
		DataLayout: "e-m:e-p:64:64-i64:64-i128:128-n32:64-S128",
		OS:         "linux", Arch: "loong64",
	},
	"linux-386": {
		Triple:     "i386-unknown-linux-gnu",
		DataLayout: "e-m:e-p:32:32-p270:32:32-p271:32:32-p272:64:64-i64:64-f80:32-n8:16:32-S128",
		OS:         "linux", Arch: "386",
	},
	"linux-mips": {
		Triple:     "mips-unknown-linux-gnu",
		DataLayout: "E-m:m-p:32:32-i8:8:32-i16:16:32-i64:64-n32-S64",
		OS:         "linux", Arch: "mips",
	},
	"linux-mipsle": {
		Triple:     "mipsel-unknown-linux-gnu",
		DataLayout: "e-m:m-p:32:32-i8:8:32-i16:16:32-i64:64-n32-S64",
		OS:         "linux", Arch: "mipsle",
	},
	"linux-mips64": {
		Triple:     "mips64-unknown-linux-gnuabi64",
		DataLayout: "E-m:e-i8:8:32-i16:16:32-i64:64-n32:64-S128",
		OS:         "linux", Arch: "mips64",
	},
	"linux-mips64le": {
		Triple:     "mips64el-unknown-linux-gnuabi64",
		DataLayout: "e-m:e-i8:8:32-i16:16:32-i64:64-n32:64-S128",
		OS:         "linux", Arch: "mips64le",
	},
	"linux-ppc64": {
		Triple:     "powerpc64-unknown-linux-gnu",
		DataLayout: "E-m:e-Fn32-i64:64-n32:64",
		OS:         "linux", Arch: "ppc64",
	},
	"linux-ppc64le": {
		Triple:     "powerpc64le-unknown-linux-gnu",
		DataLayout: "e-m:e-Fn32-i64:64-n32:64",
		OS:         "linux", Arch: "ppc64le",
	},
	"linux-s390x": {
		Triple:     "s390x-unknown-linux-gnu",
		DataLayout: "E-m:e-i1:8:16-i8:8:16-i64:64-f128:64-v128:64-a:8:16-n32:64",
		OS:         "linux", Arch: "s390x",
	},
	"linux-riscv64-musl": {
		Triple:     "riscv64-unknown-linux-musl",
		DataLayout: "e-m:e-p:64:64-i64:64-i128:128-n32:64-S128",
		OS:         "linux", Arch: "riscv64",
	},

	// linux-musl：随附 musl 系统根 + lld 静态链接（无需系统 libc-dev/头文件，
	// 产物为完全静态可执行文件，跨发行版可运行）。
	"linux-musl-amd64": {
		Triple:     "x86_64-unknown-linux-musl",
		DataLayout: "e-m:e-p270:32:32-p271:32:32-p272:64:64-i64:64-f80:128-n8:16:32:64-S128",
		OS:         "linux", Arch: "x86_64",
	},
	"linux-musl-arm64": {
		Triple:     "aarch64-unknown-linux-musl",
		DataLayout: "e-m:e-i8:8:32-i16:16:32-i64:64-i128:128-n32:64-S128",
		OS:         "linux", Arch: "arm64",
	},
	// 其余架构（D316）：同一套随附 musl 系统根机制，DataLayout 取自
	// clang -target <triple> 的真实输出（手工填写容易错，会静默错排结构体）。
	"linux-musl-arm": {
		Triple:     "arm-unknown-linux-musleabihf",
		DataLayout: "e-m:e-p:32:32-Fi8-i64:64-v128:64:128-a:0:32-n32-S64",
		OS:         "linux", Arch: "arm",
	},
	"linux-musl-386": {
		Triple:     "i386-unknown-linux-musl",
		DataLayout: "e-m:e-p:32:32-p270:32:32-p271:32:32-p272:64:64-i128:128-f64:32:64-f80:32-n8:16:32-S128",
		OS:         "linux", Arch: "386",
	},
	"linux-musl-riscv64": {
		Triple:     "riscv64-unknown-linux-musl",
		DataLayout: "e-m:e-p:64:64-i64:64-i128:128-n32:64-S128",
		OS:         "linux", Arch: "riscv64",
	},
	"linux-musl-loong64": {
		Triple:     "loongarch64-unknown-linux-musl",
		DataLayout: "e-m:e-p:64:64-i64:64-i128:128-n32:64-S128",
		OS:         "linux", Arch: "loong64",
	},
	"linux-musl-mips": {
		Triple:     "mips-unknown-linux-musl",
		DataLayout: "E-m:m-p:32:32-i8:8:32-i16:16:32-i64:64-n32-S64",
		OS:         "linux", Arch: "mips",
	},
	"linux-musl-mipsle": {
		Triple:     "mipsel-unknown-linux-musl",
		DataLayout: "e-m:m-p:32:32-i8:8:32-i16:16:32-i64:64-n32-S64",
		OS:         "linux", Arch: "mipsle",
	},
	"linux-musl-mips64": {
		Triple:     "mips64-unknown-linux-musl",
		DataLayout: "E-m:e-i8:8:32-i16:16:32-i64:64-i128:128-n32:64-S128",
		OS:         "linux", Arch: "mips64",
	},
	"linux-musl-mips64le": {
		Triple:     "mips64el-unknown-linux-musl",
		DataLayout: "e-m:e-i8:8:32-i16:16:32-i64:64-i128:128-n32:64-S128",
		OS:         "linux", Arch: "mips64le",
	},
	"linux-musl-ppc64": {
		Triple:     "powerpc64-unknown-linux-musl",
		DataLayout: "E-m:e-Fn32-i64:64-i128:128-n32:64-S128-v256:256:256-v512:512:512",
		OS:         "linux", Arch: "ppc64",
	},
	"linux-musl-ppc64le": {
		Triple:     "powerpc64le-unknown-linux-musl",
		DataLayout: "e-m:e-Fn32-i64:64-i128:128-n32:64-S128-v256:256:256-v512:512:512",
		OS:         "linux", Arch: "ppc64le",
	},
	"linux-musl-s390x": {
		Triple:     "s390x-unknown-linux-musl",
		DataLayout: "E-S64-m:e-i1:8:16-i8:8:16-i64:64-f128:64-v128:64-a:8:16-n32:64",
		OS:         "linux", Arch: "s390x",
	},
	"macos-amd64": {
		Triple:     "x86_64-apple-darwin",
		DataLayout: "e-m:o-p270:32:32-p271:32:32-p272:64:64-i64:64-f80:128-n8:16:32:64-S128",
		OS:         "darwin", Arch: "x86_64",
		SDKSysrootEnv:  "NSOAR_MACOS_SDK",
		SDKSysrootHint: "需要 Apple SDK（受许可限制，不能随编译器分发）。在 macOS 上装 Xcode 后指向 $(xcrun --show-sdk-path)；交叉编译请在 Mac 上执行。",
	},
	"macos-arm64": {
		Triple:     "aarch64-apple-darwin",
		DataLayout: "e-m:o-i64:64-i128:128-n32:64-S128-Fn32",
		OS:         "darwin", Arch: "arm64",
		SDKSysrootEnv:  "NSOAR_MACOS_SDK",
		SDKSysrootHint: "需要 Apple SDK（受许可限制，不能随编译器分发）。在 macOS 上装 Xcode 后指向 $(xcrun --show-sdk-path)；交叉编译请在 Mac 上执行。",
	},

	// === 其他 Unix（D316）：通用 POSIX 桩 ===
	"freebsd-amd64": {
		Triple:     "x86_64-unknown-freebsd",
		DataLayout: "e-m:e-p270:32:32-p271:32:32-p272:64:64-i64:64-f80:128-n8:16:32:64-S128",
		OS:         "freebsd", Arch: "x86_64",
	},
	"freebsd-arm64": {
		Triple:     "aarch64-unknown-freebsd",
		DataLayout: "e-m:e-i8:8:32-i16:16:32-i64:64-i128:128-n32:64-S128",
		OS:         "freebsd", Arch: "arm64",
	},
	"netbsd-amd64": {
		Triple:     "x86_64-unknown-netbsd",
		DataLayout: "e-m:e-p270:32:32-p271:32:32-p272:64:64-i64:64-f80:128-n8:16:32:64-S128",
		OS:         "netbsd", Arch: "x86_64",
	},
	"openbsd-amd64": {
		Triple:     "x86_64-unknown-openbsd",
		DataLayout: "e-m:e-p270:32:32-p271:32:32-p272:64:64-i64:64-f80:128-n8:16:32:64-S128",
		OS:         "openbsd", Arch: "x86_64",
	},
	"dragonfly-amd64": {
		Triple:     "x86_64-unknown-dragonfly",
		DataLayout: "e-m:e-p270:32:32-p271:32:32-p272:64:64-i64:64-f80:128-n8:16:32:64-S128",
		OS:         "dragonfly", Arch: "x86_64",
	},
	"solaris-amd64": {
		Triple:     "x86_64-unknown-solaris2.11",
		DataLayout: "e-m:e-p270:32:32-p271:32:32-p272:64:64-i64:64-f80:128-n8:16:32:64-S128",
		OS:         "solaris", Arch: "x86_64",
	},
	"aix-ppc64": {
		Triple:     "powerpc64-unknown-aix",
		DataLayout: "E-m:a-p:32:32-fi8-i64:64-n32",
		OS:         "aix", Arch: "ppc64",
	},

	// === 移动端 ===
	// Android 的目标三元组必须带 API level（如 -android24）：NDK r28+ 的
	// sys/cdefs.h 对无版本三元组直接 #error（"Unversioned target triples
	// are not supported"）。24 = Android 7.0，覆盖现代设备。
	"android-arm64": {
		Triple:     "aarch64-linux-android24",
		DataLayout: "e-m:e-i8:8:32-i16:16:32-i64:64-i128:128-n32:64-S128",
		OS:         "android", Arch: "arm64", IsMobile: true,
		SDKSysrootEnv:  "NSOAR_NDK",
		SDKSysrootHint: "需要 Android NDK。装好后设置 NSOAR_NDK 指向 NDK 根目录（含 toolchains/llvm/prebuilt/<host>/sysroot），或用 --sysroot 直接指定该 sysroot。",
	},
	"android-arm": {
		// 必须用 armv7a + thumb2：裸 "arm" 会让 clang 按最古老的 armv4t
		// 编译，8 字节原子操作无法内联展开 → 链接期缺 __sync_*（D318 实测）。
		Triple:     "armv7a-linux-androideabi24",
		DataLayout: "e-m:e-p:32:32-Fi8-i64:64-v128:64:128-a:0:32-n32-S64",
		OS:         "android", Arch: "arm", IsMobile: true,
		SDKSysrootEnv:  "NSOAR_NDK",
		SDKSysrootHint: "需要 Android NDK。装好后设置 NSOAR_NDK 指向 NDK 根目录（含 toolchains/llvm/prebuilt/<host>/sysroot），或用 --sysroot 直接指定该 sysroot。",
	},
	"android-amd64": {
		// x86_64 模拟器目标（CI 用 KVM 加速的 x86_64 emulator 跑 smoke）。
		Triple:     "x86_64-linux-android24",
		DataLayout: "e-m:e-p270:32:32-p271:32:32-p272:64:64-i64:64-i128:128-f80:128-n8:16:32:64-S128",
		OS:         "android", Arch: "x86_64", IsMobile: true,
		SDKSysrootEnv:  "NSOAR_NDK",
		SDKSysrootHint: "需要 Android NDK。装好后设置 NSOAR_NDK 指向 NDK 根目录（含 toolchains/llvm/prebuilt/<host>/sysroot），或用 --sysroot 直接指定该 sysroot。",
	},
	"ios-arm64": {
		Triple:     "aarch64-apple-ios",
		DataLayout: "e-m:o-i64:64-i128:128-n32:64-S128-Fn32",
		OS:         "ios", Arch: "arm64", IsMobile: true,
		SDKSysrootEnv:  "NSOAR_IOS_SDK",
		SDKSysrootHint: "需要 iOS SDK（受许可限制，不能随编译器分发）。在 macOS 上装 Xcode 后指向 $(xcrun --sdk iphoneos --show-sdk-path)；只能在 Mac 上构建。",
	},
	"ios-simulator-arm64": {
		// Apple Silicon 模拟器目标（Xcode simulator 上运行 smoke）。
		Triple:     "arm64-apple-ios-simulator",
		DataLayout: "e-m:o-i64:64-i128:128-n32:64-S128-Fn32",
		OS:         "ios", Arch: "arm64", IsMobile: true,
		SDKSysrootEnv:  "NSOAR_IOS_SIM_SDK",
		SDKSysrootHint: "需要 iOS Simulator SDK。在 macOS 上装 Xcode 后指向 $(xcrun --sdk iphonesimulator --show-sdk-path)；只能在 Mac 上构建。",
	},
	"harmonyos-arm64": {
		Triple:     "aarch64-unknown-linux-ohos",
		DataLayout: "e-m:e-i8:8:32-i16:16:32-i64:64-i128:128-n32:64-S128",
		OS:         "harmonyos", Arch: "arm64", IsMobile: true,
		SDKSysrootEnv:  "NSOAR_OHOS_SDK",
		SDKSysrootHint: "需要 HarmonyOS SDK（DevEco Studio 的 native/ 目录）。设置 NSOAR_OHOS_SDK 指向它，或用 --sysroot 直接指定。",
	},
}

// DetectHostPlatform 检测宿主平台
func DetectHostPlatform() *TargetPlatform {
	os := runtime.GOOS
	arch := runtime.GOARCH

	// 映射 Go OS 名到平台前缀
	osMap := map[string]string{
		"windows": "windows",
		"linux":   "linux",
		"darwin":  "macos",
	}
	mappedOS := osMap[os]
	if mappedOS == "" {
		mappedOS = "linux"
	}

	key := mappedOS + "-" + arch
	if p, ok := Platforms[key]; ok {
		return p
	}

	// 回退到 linux-amd64
	return Platforms["linux-amd64"]
}

// GetPlatform 获取指定目标平台
// 格式: "os-arch"，如 "linux-arm64", "android-arm64", "ios-arm64"
func GetPlatform(target string) (*TargetPlatform, error) {
	if p, ok := Platforms[target]; ok {
		return p, nil
	}
	return nil, fmt.Errorf("不支持的目标平台: %s\n支持的平台: %s", target, strings.Join(ListPlatforms(), ", "))
}

// ListPlatforms 列出所有支持的平台（排序后，便于报错信息稳定可读）
func ListPlatforms() []string {
	var names []string
	for name := range Platforms {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// GetTriple 获取目标三元组
func (p *TargetPlatform) GetTriple() string { return p.Triple }

// GetDataLayout 获取数据布局
func (p *TargetPlatform) GetDataLayout() string { return p.DataLayout }

// GetLinkerFlags 获取平台特定的链接器标志
func (p *TargetPlatform) GetLinkerFlags() []string {
	// 主线程栈（D310）：Windows 的 PE 头默认 SizeOfStackReserve 只有 1MB，
	// 而 Linux/macOS 默认 8MB。编译器这类递归下降程序在深层嵌套源码上
	// 会直接栈溢出（实测：每层分配局部数组的递归在 ~1 万层就 0xC00000FD）。
	// 统一提到 8MB 与 Linux 对齐——用户不该因为换个平台就撞上限。
	// lld 用 `/stack:<reserve>,<commit>`；GNU 风格 lld 也认 `-Wl,--stack,<n>`。
	const stackBytes = 8 * 1024 * 1024
	switch p.OS {
	case "windows":
		if strings.Contains(p.Triple, "msvc") {
			return []string{"-lkernel32", "-lws2_32", "-lshell32", "-lsecur32", "-lcrypt32",
				"-Wl,/stack:" + strconv.Itoa(stackBytes)}
		}
		return []string{"-lkernel32", "-lws2_32", "-lshell32", "-lsecur32", "-lcrypt32",
			"-Wl,--stack," + strconv.Itoa(stackBytes)}
	case "linux", "freebsd", "netbsd", "openbsd", "dragonfly", "solaris":
		return []string{"-lc", "-lm"}
	case "aix":
		return []string{"-lc", "-lm", "-lpthread"}
	case "darwin":
		return []string{"-lc", "-lm", "-lSystem", "-framework", "Security", "-framework", "CoreFoundation"}
	case "android":
		return []string{"-lc", "-lm", "-landroid"}
	case "ios":
		// Security：运行时的 Apple 加密实现（SecKeyCreateSignature /
		// SecKeyCreateWithData 等）在 iOS 上同样存在；Xcode clang 不会
		// autolink，必须显式链接。
		return []string{"-lc", "-lm", "-lSystem", "-framework", "Foundation", "-framework", "Security"}
	case "harmonyos":
		return []string{"-lc", "-lm"}
	default:
		return []string{"-lc", "-lm"}
	}
}

// GetOutputExtension 获取输出文件扩展名
func (p *TargetPlatform) GetOutputExtension() string {
	if p.IsWindows {
		return ".exe"
	}
	return ""
}
