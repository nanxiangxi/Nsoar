// Package toolchain 负责定位 Nsoar 编译/链接所需的 LLVM 工具链（clang、llvm-ar、lld）。
//
// 设计目标（对齐 Zig 的"随附工具链"思路）：
//   - 优先使用随编译器分发的、版本确定的 LLVM 工具链，避免不同用户系统里
//     clang 版本/是否存在不一致导致的构建差异与"工具链缺失"。
//   - 提供确定性的查找顺序与可诊断的解析结果，`nsoar toolchain info/verify`
//     可查看实际使用的 clang 版本与来源。
//
// 查找顺序（先命中先用）：
//  1. 环境变量 NSOAR_TOOLCHAIN 指定的 LLVM 根目录（含 bin/clang）
//  2. 随附目录：可执行文件旁的 toolchain/、../toolchain/、../lib/nsoar/toolchain/
//  3. 环境变量 CLANG_PATH 指定的 clang 可执行文件（向后兼容）
//  4. 系统 PATH 中的 clang
//
// 随附目录可选包含 VERSION 文件（一行版本号，如 "18.1.8"），
// `Verify` 会用它校验随附 clang 版本；系统 PATH 回退则无固定版本可校验。
package toolchain

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Source 表示工具链的解析来源。
type Source string

const (
	SourceEnvToolchain Source = "env:NSOAR_TOOLCHAIN"
	SourceBundled      Source = "bundled"
	SourceEnvClangPath Source = "env:CLANG_PATH"
	SourcePATH         Source = "path"
	SourceNone         Source = "none"
)

// SysrootKind 标记随附系统根的类型（决定默认目标与链接参数）。
type SysrootKind int

const (
	SysrootNone  SysrootKind = iota // 无随附系统根（系统编译器/系统库）
	SysrootMingw                    // mingw-w64（Windows，windows-gnu 目标）
	SysrootMusl                     // musl（Linux，linux-musl 目标，静态链接）
)

// Toolchain 描述一次解析出的工具链。
type Toolchain struct {
	Root    string // 工具链根目录（含 bin/）；系统 PATH 回退时为空
	Clang   string // clang 可执行文件路径（或裸名 "clang"）
	Ar      string // llvm-ar 可执行文件路径（或裸名 "llvm-ar"）
	Version string // clang 报告的主版本串（解析失败为空）
	Source  Source // 来源
	Found   bool   // 是否定位到可用的 clang 可执行文件
	// Sysroot 随附的系统根路径（mingw-w64 的 <root>/x86_64-w64-mingw32，或
	// musl 的 <root>/x86_64-linux-musl）；无随附时为���。
	Sysroot     string
	SysrootKind SysrootKind
	// Ld 同目录的 lld 链接器（ld.lld/lld），gnu 目标链接时需要。
	Ld string
	// Bundles 随附的可用工具链单元（按优先级）。第一个同时作为默认
	// （t.Clang/t.Ld/t.Ar 的来源），其余仅在该单元支持不了当前目标时启用。
	Bundles []ToolchainUnit
	// ManifestVersion 随附目录 VERSION 文件中的版本（仅 bundled 来源且文件存在时非空）
	ManifestVersion string
}

// IsBundled 报告是否使用随附（或 NSOAR_TOOLCHAIN 指定）的确定性工具链。
func (t *Toolchain) IsBundled() bool {
	return t.Source == SourceBundled || t.Source == SourceEnvToolchain
}

// Bundle 是一个可用的工具链单元：clang + 同目录 lld/llvm-ar + resource-dir。
//
// 为什么按目标切换工具链（D317）：Windows 上的 LLVM 发行包只编了部分后端，
// 且随附的 llvm-mingw 与官方发行包的交叉编译能力互补——
//   - llvm-mingw：x86/ARM 全平台（Windows 目标必需，带 mingw 运行库）
//   - 官方发行包：x86/ARM/RISC-V（Linux 目标，带 compiler-rt）
//
// 两者都不含 MIPS/PPC/s390x/LoongArch——这些目标需要用户自备带全套后端的
// LLVM。Zig 的做法同样是「随附常用后端，其余给出明确指引」，这里对齐。
type ToolchainUnit struct {
	Root        string // 工具链根（含 bin/）
	Clang       string // clang 可执行文件
	Ld          string // 同目录 lld（空 = 未找到）
	Ar          string // 同目录 llvm-ar
	ResourceDir string // clang 资源目录（含 lib/clang/<ver>），空 = 用 clang 默认
	Refs        string // 覆盖的 clang 来源标识（std / full / env:...）
	// Sysroot 该单元为目标平台找到的系统根（SelectFor 填充，空 = 无）。
	Sysroot string
}

// HasMingw 报告是否随附 mingw-w64 系统根：可在未安装 MSVC/Windows SDK 的机器上
// 以 windows-gnu 目标完成链接（与 Zig 随附 libc 的思路一致）。
func (t *Toolchain) HasMingw() bool {
	return t != nil && t.SysrootKind == SysrootMingw && t.Sysroot != ""
}

// HasMusl 报告是否随附 musl 系统根：可在无系统头文件/libc-dev 的机器上以
// linux-musl 目标静态链接。
func (t *Toolchain) HasMusl() bool {
	return t != nil && t.SysrootKind == SysrootMusl && t.Sysroot != ""
}

func exeSuffix() string {
	if runtime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}

// clangNames / arNames 覆盖带与不带 .exe 的两种写法，兼容跨平台布局。
func clangNames() []string { return []string{"clang" + exeSuffix(), "clang"} }
func arNames() []string    { return []string{"llvm-ar" + exeSuffix(), "llvm-ar"} }

func isFile(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && !fi.IsDir()
}

// findInRoot 在 root/bin 或 root 自身下查找给定候选名，返回首个存在的文件。
func findInRoot(root string, names []string) string {
	for _, sub := range []string{filepath.Join(root, "bin"), root} {
		for _, n := range names {
			p := filepath.Join(sub, n)
			if isFile(p) {
				return p
			}
		}
	}
	return ""
}

// clangInRoot 判断 root 是否像一个 LLVM 工具链根目录，返回 clang 与 llvm-ar 路径。
func clangInRoot(root string) (clang, ar string, ok bool) {
	if root == "" {
		return "", "", false
	}
	clang = findInRoot(root, clangNames())
	if clang == "" {
		return "", "", false
	}
	ar = findInRoot(root, arNames())
	if ar == "" {
		// 缺少 llvm-ar 时回退裸名，由调用方（如 std 归档）在需要时再报错
		ar = "llvm-ar"
	}
	return clang, ar, true
}

// bundledDirs 返回随附工具链的候选目录（相对可执行文件）。
//
// 安装布局：<根>/bin/nsoar.exe + <根>/llvm/  → 命中 ../llvm
// 源码布局：<repo>/nsoar.exe + <repo>/Nsoar/llvm/ → 命中 Nsoar/llvm
// 兼容旧名 toolchain/ 与系统级 ../lib/nsoar/llvm。
func bundledDirs() []string {
	exe, err := os.Executable()
	if err != nil {
		return nil
	}
	dir := filepath.Dir(exe)
	dirs := []string{
		filepath.Join(dir, "..", "llvm"),           // 安装：bin/ 的上一级
		filepath.Join(dir, "llvm"),                 // 安装：bin/llvm（若把工具链放进 bin）
		filepath.Join(dir, "Nsoar", "bin", "llvm"), // 源码树：Nsoar/bin/llvm
		filepath.Join(dir, "Nsoar", "llvm"),        // 源码树：exe 与 Nsoar/ 同级
		filepath.Join(dir, "llvm"),                 // exe 与 llvm/ 同级
		filepath.Join(dir, "..", "toolchain"),      // 旧布局
		filepath.Join(dir, "toolchain"),            // 旧布局
		filepath.Join(dir, "Nsoar", "toolchain"),   // 旧布局（源码树）
		filepath.Join(dir, "..", "lib", "nsoar", "llvm"),
		filepath.Join(dir, "..", "lib", "nsoar", "toolchain"),
	}
	// 源码树兜底：`go run` 把二进制放在临时目录，靠 exe 路径找不到随附
	// 工具链。从当前工作目录向上找 Nsoar/llvm（仓库根或其子目录都成立）。
	if cwd, err := os.Getwd(); err == nil {
		d := cwd
		for i := 0; i < 6; i++ {
			dirs = append(dirs,
				filepath.Join(d, "Nsoar", "llvm"),
				filepath.Join(d, "..", "Nsoar", "llvm"))
			parent := filepath.Dir(d)
			if parent == d {
				break
			}
			d = parent
		}
	}
	return dirs
}

// mingwSysroot 探测 root 下随附的 mingw-w64 系统根（支持多目标目录）。
func mingwSysroot(root string) string {
	for _, arch := range []string{"x86_64-w64-mingw32", "aarch64-w64-mingw32", "i686-w64-mingw32"} {
		p := filepath.Join(root, arch)
		if fi, err := os.Stat(p); err == nil && fi.IsDir() {
			return p
		}
	}
	return ""
}

// findLld 探测同目录的 lld 链接器。
// muslSysroot 探测 root 下随附的 musl 系统根（不区分架构，返回首个）。
func muslSysroot(root string) string {
	for _, arch := range muslSysrootNames() {
		p := filepath.Join(root, arch)
		if fi, err := os.Stat(p); err == nil && fi.IsDir() {
			return p
		}
	}
	return ""
}

// muslSysrootNames 是随附 musl 系统根可能使用的目录名，按 triple 架构前缀对应。
func muslSysrootNames() []string {
	return []string{
		"x86_64-linux-musl", "aarch64-linux-musl", "arm-linux-musleabihf",
		"riscv64-linux-musl", "loongarch64-linux-musl",
		"i386-linux-musl", "i686-linux-musl",
		"mips-linux-musl", "mipsel-linux-musl",
		"mips64-linux-musl", "mips64el-linux-musl",
		"powerpc64-linux-musl", "powerpc64le-linux-musl", "s390x-linux-musl",
	}
}

// muslSysrootFor 按 triple 的架构前缀挑选**对应架构**的 musl 系统根。
// 目录名与 triple 前缀不完全一致（x86_64 系 i386 目录可能叫 i686），所以
// 先精确按「架构前缀 + -linux-musl」找，再退化为前缀匹配，最后不回退到
// 其他架构——用错架构的系统根会链接出不可运行的产物，宁可不给。
func muslSysrootFor(root, triple string) string {
	arch := triple
	if i := strings.IndexByte(arch, '-'); i > 0 {
		arch = arch[:i]
	}
	// x86: triple 用 x86_64 / i386 / i686，目录统一用 x86_64-linux-musl
	// 与 i386-linux-musl；这里归一化。
	aliases := []string{arch}
	switch arch {
	case "x86_64":
		aliases = []string{"x86_64-linux-musl"}
	case "i386", "i486", "i586", "i686":
		aliases = []string{"i386-linux-musl", "i686-linux-musl"}
	case "arm", "armv7", "armv7l", "armv7a", "armv6":
		aliases = []string{"arm-linux-musleabihf", "armv7l-linux-musl", "arm-linux-musl"}
	case "loongarch64":
		aliases = []string{"loongarch64-linux-musl", "loong64-linux-musl"}
	default:
		aliases = []string{arch + "-linux-musl"}
	}
	for _, name := range aliases {
		p := filepath.Join(root, name)
		if fi, err := os.Stat(p); err == nil && fi.IsDir() {
			return p
		}
	}
	// 退化：目录名以架构开头且含 musl，覆盖 arm-linux-musleabi 等变体。
	entries, err := os.ReadDir(root)
	if err != nil {
		return ""
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		n := e.Name()
		if strings.HasPrefix(n, arch+"-") && strings.Contains(n, "musl") {
			return filepath.Join(root, n)
		}
	}
	return ""
}

// detectSysroot 返回随附系统根路径与其类型。
//
// **两种系统根可以同时存在**（发行版默认如此：mingw 给 Windows 目标、
// musl 给 Linux 静态目标），所以调用方必须按**目标平台**选择（见
// SysrootFor）——不能像以前那样「先命中谁就用谁」，否则有 mingw 时
// musl 目标永远拿不到 sysroot（D316）。
func detectSysroot(root string) (string, SysrootKind) {
	if p := mingwSysroot(root); p != "" {
		return p, SysrootMingw
	}
	if p := muslSysroot(root); p != "" {
		return p, SysrootMusl
	}
	return "", SysrootNone
}

func findLld(root string) string {
	return findInRoot(root, []string{
		"ld.lld" + exeSuffix(), "ld.lld",
		"lld" + exeSuffix(), "lld",
	})
}

// siblingAr 从给定的 clang 路径推断同目录的 llvm-ar。
func siblingAr(clangPath string) string {
	dir := filepath.Dir(clangPath)
	if ar := findInRoot(dir, arNames()); ar != "" {
		return ar
	}
	return "llvm-ar"
}

var clangVersionRe = regexp.MustCompile(`(?i)clang version ([0-9]+(?:\.[0-9]+)*)`)

// parseClangVersion 从 `clang --version` 输出中解析版本号。
func parseClangVersion(output string) string {
	if m := clangVersionRe.FindStringSubmatch(output); len(m) == 2 {
		return m[1]
	}
	return ""
}

// probeVersion 运行 `clang --version` 解析版本；失败返回空串（不致命）。
func probeVersion(clangPath string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, clangPath, "--version").Output()
	if err != nil {
		return ""
	}
	return parseClangVersion(string(out))
}

// Resolve 解析应使用的工具链。永不返回 nil；无法定位时返回 Found=false 且
// Clang 回退为裸名 "clang"（与旧行为一致，交由执行阶段报错）。
func Resolve() *Toolchain {
	// 1. NSOAR_TOOLCHAIN
	if root := strings.TrimSpace(os.Getenv("NSOAR_TOOLCHAIN")); root != "" {
		if clang, ar, ok := clangInRoot(root); ok {
			sr, sk := detectSysroot(root)
			return &Toolchain{
				Root: root, Clang: clang, Ar: ar,
				Sysroot: sr, SysrootKind: sk, Ld: findLld(root),
				Version: probeVersion(clang), Source: SourceEnvToolchain, Found: true,
				ManifestVersion: readManifest(root),
			}
		}
	}

	// 2. 随附目录
	for _, dir := range bundledDirs() {
		if clang, ar, ok := clangInRoot(dir); ok {
			sr, sk := detectSysroot(dir)
			tc := &Toolchain{
				Root: dir, Clang: clang, Ar: ar,
				Sysroot: sr, SysrootKind: sk, Ld: findLld(dir),
				Version: probeVersion(clang), Source: SourceBundled, Found: true,
				ManifestVersion: readManifest(dir),
			}
			tc.Bundles = collectBundles(tc)
			// 主工具链只做载体；按后端能力重排让默认单元尽量全能。
			return tc
		}
	}

	// 3. CLANG_PATH（向后兼容）
	if cp := strings.TrimSpace(os.Getenv("CLANG_PATH")); cp != "" {
		if isFile(cp) {
			sr, sk := detectSysroot(filepath.Dir(filepath.Dir(cp)))
			return &Toolchain{
				Clang: cp, Ar: siblingAr(cp),
				Ld: findLld(filepath.Dir(cp)), Sysroot: sr, SysrootKind: sk,
				Version: probeVersion(cp), Source: SourceEnvClangPath, Found: true,
			}
		}
	}

	// 4. 系统 PATH
	if p, err := exec.LookPath("clang"); err == nil {
		ar := "llvm-ar"
		if ap, err := exec.LookPath("llvm-ar"); err == nil {
			ar = ap
		}
		sr, sk := detectSysroot(filepath.Dir(filepath.Dir(p)))
		return &Toolchain{
			Clang: p, Ar: ar,
			Ld: findLld(filepath.Dir(p)), Sysroot: sr, SysrootKind: sk,
			Version: probeVersion(p), Source: SourcePATH, Found: true,
		}
	}

	return &Toolchain{Clang: "clang", Ar: "llvm-ar", Source: SourceNone, Found: false}
}

// collectBundles 收集随附的可用工具链单元（D317）。
//
// 优先级（也是默认单元的顺序）：
//  1. 主随附工具链自身（Windows 上是 llvm-mingw：带 mingw 运行库，Windows 目标必需）
//  2. <llvm>/full/     官方 LLVM 发行包精简副本（RISC-V 等后端，带 compiler-rt）
//  3. NSOAR_CLANG      用户自备的、带全套后端的 clang（MIPS/PPC/s390x/LoongArch）
//
// 之所以不是「一个 clang 打天下」：Windows 的 LLVM 发行包按后端裁剪编译，
// 随附的 llvm-mingw 与官方包能力互补（见 Bundle 注释）。Zig 同样随附常用
// 后端、其余目标要求用户自备工具链。
func collectBundles(base *Toolchain) []ToolchainUnit {
	var out []ToolchainUnit
	add := func(root string, refs string) {
		if root == "" {
			return
		}
		clang := findInRoot(root, clangNames())
		if clang == "" {
			return
		}
		b := ToolchainUnit{Root: root, Clang: clang}
		if dir := filepath.Dir(clang); dir != "" && dir != "." {
			b.Ld = findLld(dir)
			if ar := findInRoot(dir, arNames()); ar != "" {
				b.Ar = ar
			}
		}
		if b.Ld == "" {
			b.Ld = findLld(root)
		}
		if b.Ar == "" {
			b.Ar = base.Ar
		}
		b.Refs = refs
		// 预探资源目录按 clang 自身位置（llvm/full 的 resource-dir 在它自己
		// 下面，不在主根下）。
		b.ResourceDir = b.ResourceDirPath()
		// 去重（同一 clang 被多个路径发现）
		for _, e := range out {
			if e.Clang == b.Clang {
				return
			}
		}
		out = append(out, b)
	}

	if base != nil && base.Root != "" {
		add(base.Root, "std")
		add(filepath.Join(base.Root, "full"), "full")
	}
	// 用户自备 clang（可以是系统包管理器装的 LLVM，也可指向自定义构建）
	for _, env := range []string{"NSOAR_CLANG", "CLANG_PATH"} {
		p := strings.TrimSpace(os.Getenv(env))
		if p == "" {
			continue
		}
		if !isFile(p) {
			// 允许只给目录
			if found := findInRoot(p, clangNames()); found != "" {
				p = found
			} else {
				continue
			}
		}
		b := ToolchainUnit{Clang: p, Ld: findLld(filepath.Dir(p)), Ar: siblingAr(p), Refs: "env:" + env}
		b.Root = filepath.Dir(filepath.Dir(p))
		if b.Ar == "" {
			b.Ar = "llvm-ar"
		}
		b.ResourceDir = b.ResourceDirPath()
		dup := false
		for _, e := range out {
			if e.Clang == b.Clang {
				dup = true
			}
		}
		if !dup {
			out = append(out, b)
		}
	}
	return out
}
func readManifest(root string) string {
	data, err := os.ReadFile(filepath.Join(root, "VERSION"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// ============================================================================
// 多工具链单元（D317）
//
// Windows 上的 LLVM 发行包按后端裁剪编译，没有任何一个包覆盖全部架构：
//   - 随附 llvm-mingw（llvm/）：x86 / ARM，带 mingw 运行库 —— Windows 目标必需
//   - 官方发行包（llvm/full/）：x86 / ARM / RISC-V，带 compiler-rt
// 因此按**目标三元组**挑选能生成该后端的单元，而不是全局绑死一个 clang。
// 与 Zig 一致：随附常用后端，其余目标给出明确的手工安装指引。
// ============================================================================

// ResourceDir 返回该 clang 自带的资源目录（含 lib/clang/<ver>）。
// 官方发行包与随附 llvm-mingw 的目录布局不同，统一探测一次。
func (b *ToolchainUnit) ResourceDirPath() string {
	if b.ResourceDir != "" {
		return b.ResourceDir
	}
	ver := probeVersion(b.Clang)
	if ver == "" {
		return ""
	}
	// 主版本目录（clang 23.1.4 → lib/clang/23）
	major := ver
	if i := strings.IndexByte(major, '.'); i > 0 {
		major = major[:i]
	}
	for _, cand := range []string{
		filepath.Join(b.Root, "lib", "clang", major),
		filepath.Join(b.Root, "lib", "clang", ver),
		filepath.Join(b.Root, "lib", "clang", "23"),
	} {
		if fi, err := os.Stat(cand); err == nil && fi.IsDir() {
			return cand
		}
	}
	return ""
}

// SupportsTarget 判断该单元能否编译给定三元组（用 -c 空源实测）。
// 结果按三元组缓存，避免每次构建都起子进程。
//
// 返回 true 表示「不是明确不支持」——探测遇到与后端无关的失败（超时、
// 负载过高、进程无法创建）时也返回 true，避免因暂时性资源问题把可用
// 单元排除。需要区分时用 definitelySupports。
func (b *ToolchainUnit) SupportsTarget(triple string) bool {
	return b.probeTarget(triple) != probeMissing
}

// definitelySupports 只在**探测确认**该单元支持目标时返回 true。
// 用于在多个候选之间排序：确定的候选优于未确定的候选。
func (b *ToolchainUnit) definitelySupports(triple string) bool {
	return b.probeTarget(triple) == probeOK
}

// probeTarget 返回三态探测结果。
func (b *ToolchainUnit) probeTarget(triple string) int {
	if b == nil || b.Clang == "" {
		return probeMissing
	}
	supportCacheMu.Lock()
	if v, ok := supportCache[triple+"\x00"+b.Clang]; ok {
		supportCacheMu.Unlock()
		if v {
			return probeOK
		}
		return probeMissing
	}
	supportCacheMu.Unlock()

	tmp, err := os.CreateTemp("", "nsoar-probe-*.c")
	if err != nil {
		return probeUnknown // 探测失败不阻断，交给实际编译报错
	}
	tmp.WriteString("int nsoar_probe;\n")
	tmp.Close()
	defer os.Remove(tmp.Name())

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	outObj := filepath.Join(os.TempDir(), fmt.Sprintf("nsoar-probe-%d-%d.o", os.Getpid(), probeSeq.Add(1)))
	// 官方发行包与 llvm-mingw 都接受 `--target=<triple>`；只有极老的 clang
	// 才需要拆成 `-target <triple>`。两种写法分别试，但**只有**
	//   - 编译成功            → 支持
	//   - 明确报无此后端      → 不支持
	//   - 参数被拒绝/其它失败 → 未知（不据此排除该单元）
	// 之前把"参数写法不被接受"误判为未知→当作支持，导致没有该后端的单元
	// 被选中后在实际编译时才报 "unable to create target"（D317 实测）。
	result := probeUnknown
	for _, tf := range [][]string{
		{"--target=" + triple},
		{"-target", triple},
	} {
		args := append([]string{"-c"}, tf...)
		args = append(args, "-o", outObj, tmp.Name())
		if rd := b.ResourceDirPath(); rd != "" {
			args = append(args, "-resource-dir="+rd)
		}
		out, err := exec.CommandContext(ctx, b.Clang, args...).CombinedOutput()
		if err == nil {
			result = probeOK
			break
		}
		s := string(out)
		switch {
		case strings.Contains(s, "unable to create target"),
			strings.Contains(s, "unknown target"):
			// 明确：该二进制没有这个后端。这是**确定结论**，
			// 不需要再试别的写法。
			result = probeMissing
			break
		case strings.Contains(s, "unknown argument"),
			strings.Contains(s, "no such file or directory: '"+triple+"'"):
			result = probeUnknown // 写法不被接受，换下一种
		default:
			result = probeUnknown
		}
		if result == probeMissing {
			break
		}
	}
	os.Remove(outObj)

	// 只有确定的结论才入缓存：未知结果下次仍可重新探测。
	if result != probeUnknown {
		supportCacheMu.Lock()
		supportCache[triple+"\x00"+b.Clang] = result == probeOK
		supportCacheMu.Unlock()
	}
	return result
}

var (
	supportCacheMu sync.Mutex
	supportCache   = map[string]bool{}
	probeSeq       atomic.Uint64
)

// 目标后端探测的三态结果（D317）。
//
// 并发跑回归时机器负载很高，「未知」既不能当成"不支持"（会把好单元踢掉，
// 见 SelectFor 的说明），也不能当成"支持"（会让没有该后端的单元抢走选择）。
// 因此未知仍保留为候选，但排序时让位于确定支持的单元。
const (
	probeMissing = iota // 明确缺失：clang 报告无此后端
	probeOK             // 明确支持：探测编译成功
	probeUnknown        // 与后端无关的失败（超时、进程创建失败…）
)

// SelectFor 为给定目标三元组挑选工具链单元与系统根（D317）。
//
// 关键约束：**单元与系统根必须配套**，且优先选**能用该后端**的单元。
// 选择顺序：
//  1. 单元自身根下有对应系统根，且该单元**不是主单元**（即 <root>/full
//     这类独立单元持有自己的系统根）——专属配套，直接采用；
//  2. 单元能编该后端 + 主根下的系统根（musl 场景：官方发行包 clang +
//     主根 musl 系统根）。这里必须探测后端，否则会把 riscv64 交给
//     没有该后端的随附 llvm-mingw；
//  3. 单元能编该后端、没有任何系统根（交给系统库或 --sysroot）。
//
// 主单元（llvm/ 自身）持有的 mingw 系统根属"原配"，第 1 轮就已返回；
// musl 系统根是主根下的共有资源，必须等第 2 轮按能力分配，否则会
// 抢先命中（实测：std 单元拿走 riscv64 的 musl 根，阶段 6 报
// "unable to create target"）。
func (t *Toolchain) SelectFor(osName, triple string) (*ToolchainUnit, string) {
	if t == nil {
		return nil, ""
	}
	// 单元列表可能为空（系统 PATH 回退），此时用主工具链自身。
	bundles := t.Bundles
	if len(bundles) == 0 && t.Clang != "" {
		bundles = []ToolchainUnit{{Root: t.Root, Clang: t.Clang, Ld: t.Ld, Ar: t.Ar, Refs: "host"}}
	}
	// 第一轮：非主单元持有的专属系统根（如 <root>/full/<triple>）。
	// 采用它不需要探测——系统根就在该单元根下，是强配套证据。
	for i := range bundles {
		b := &bundles[i]
		if b.Root == "" || b.Root == t.Root || b.Refs == "std" {
			continue
		}
		if sr := rawSysrootIn(b.Root, triple); sr != "" {
			b.Sysroot = sr
			return b, sr
		}
	}
	// 第二轮：主单元持有的 **mingw 原配系统根**。llvm-mingw 的 Windows
	// 目标只能由它自己链接（full 单元没有 mingw 运行库），因此这一轮
	// 直接采用，不探测。**不包含 musl**：musl 系统根是主根下的共有资源，
	// 必须留给第三轮按后端能力分配。
	if isWindowsTargetTriple(triple) {
		for i := range bundles {
			if bundles[i].Root != t.Root {
				continue
			}
			if sr := rawSysrootIn(bundles[i].Root, triple); sr != "" {
				bundles[i].Sysroot = sr
				return &bundles[i], sr
			}
		}
	}
	// 第三轮：主根下的共有系统根（musl），按后端能力分配给能编的单元。
	// 这里取「第一个**明确**支持该后端的单元」；探测结果未知的单元先记下
	// 作为兜底，避免它抢在确定能编的单元前面（随附 llvm-mingw 没有
	// riscv/mips 后端，一旦被选中就会在阶段 6 才失败）。
	var fallback *ToolchainUnit
	var fallbackSr string
	for i := range bundles {
		b := &bundles[i]
		sr := rawSysrootIn(t.Root, triple)
		if sr == "" {
			continue
		}
		if b.SupportsTarget(triple) {
			if !b.definitelySupports(triple) && fallback == nil {
				fallback, fallbackSr = b, sr
				continue
			}
			b.Sysroot = sr
			return b, sr
		}
	}
	if fallback != nil {
		fallback.Sysroot = fallbackSr
		return fallback, fallbackSr
	}
	// 第四轮：只要支持该后端即可（无随附系统根 → 系统库或 --sysroot）。
	for i := range bundles {
		b := &bundles[i]
		if b.SupportsTarget(triple) {
			b.Sysroot = ""
			return b, ""
		}
	}
	return nil, ""
}

// rawSysrootIn 按目标在该根下找系统根，**不做跨根回退**。
func rawSysrootIn(root, triple string) string {
	if root == "" {
		return ""
	}
	if strings.Contains(triple, "musl") {
		return muslSysrootFor(root, triple)
	}
	if isWindowsTargetTriple(triple) {
		return mingwSysroot(root)
	}
	return ""
}

// isWindowsTargetTriple 判断是否 mingw/Windows-gnu 目标。
func isWindowsTargetTriple(triple string) bool {
	return strings.Contains(triple, "windows-gnu") || strings.Contains(triple, "mingw32")
}

// ShortClangVersion 把 "23.1.4" 这类版本串简化用于报错信息。
func ShortClangVersion(v string) string {
	if v == "" {
		return "未知版本"
	}
	return v
}

// MissingBackendHint 给出「随附工具链缺该后端」时的补救指引（D317）。
func MissingBackendHint() string {
	return "请安装带该后端的 LLVM（官方发行包不含 MIPS/PPC/s390x/LoongArch），" +
		"然后用 NSOAR_CLANG=<clang 路径> 指向它重试。"
}

// Verify 校验工具链是否可用：clang 必须存在；随附 VERSION 存在时版本须一致。
// 返回人类可读的说明与错误（错误时）。
func (t *Toolchain) Verify() (string, error) {
	if t == nil || !t.Found {
		return "未定位到 clang：请随附 toolchain/、设置 NSOAR_TOOLCHAIN 指向 LLVM 根目录，或将 clang 加入 PATH",
			errNotInstalled
	}
	if t.Version == "" {
		return "无法执行 clang --version：工具链可能不可运行", errNotRunnable
	}
	if t.ManifestVersion != "" && t.Version != t.ManifestVersion &&
		!strings.HasPrefix(t.Version, t.ManifestVersion) && !strings.HasPrefix(t.ManifestVersion, t.Version) {
		return "随附工具链版本不符：VERSION=" + t.ManifestVersion + "，实际 clang=" + t.Version, errVersionMismatch
	}
	msg := "工具链可用：clang " + t.Version
	if t.Root != "" {
		msg += "（" + t.Root + "）"
	} else {
		msg += "（系统 PATH 回退）"
	}
	if t.ManifestVersion != "" {
		msg += "，与随附 VERSION 一致"
	}
	return msg, nil
}
