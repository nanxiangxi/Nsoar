package std

import (
	"Nsoar/cli"
	"Nsoar/cmd/build"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// ============================================================================
// nsoar std —— 编译标准库与运行时为静态库
//
// **编译本身走正规管线**：每个包调用 build.CompilePackage（内部就是
// 「词法 → 语法 → 语义 → NIR → codegen → clang -c」），只把终点从
// 「可执行文件」换成「.o」（Options.EmitObject），随后用 llvm-ar 归成 .a。
//
// 这样缓存、日志、平台选择、包内多文件合并、诊断全部与普通程序一致，
// 不需要 std 再维护一套私有编译管线（历史上那套私管线导致的跨文件内联、
// 符号重复、预编译 .ll 冲突等问题随之消失）。
//
// 目录职责（规范 09_编译器/05 §10.0）：
//   Nsoar/pkg/std/<pkg>/<ver>/*.nsr  标准库（用户可 import）
//   src/runtime/nsr/*.nsr            运行时内核（用户不可见，D244）
// 两者的产物都落在 Nsoar/pkg/lib/ 下。
// ============================================================================

var arBin = "llvm-ar"

// Command std 命令
type Command struct{}

func (c *Command) Name() string        { return "std" }
func (c *Command) Usage() string       { return "nsoar std [--log all]" }
func (c *Command) Description() string { return "编译标准库与运行时为静态库" }

func (c *Command) Run(args []string) error {
	logDir := ""
	targetPlatform := ""
	sysroot := ""
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--log":
			if i+1 < len(args) {
				logDir = args[i+1]
				i++
			}
		case "--target":
			if i+1 < len(args) {
				targetPlatform = args[i+1]
				i++
			}
		case "--sysroot":
			if i+1 < len(args) {
				sysroot = args[i+1]
				i++
			}
		}
	}

	// 归档工具：随附工具链的 llvm-ar（缺失时回退 PATH 上的 llvm-ar）
	arBin = resolveAr()
	//  macOS 的 /usr/bin/llvm-ar 是 xcrun shim（无 Xcode CLT 时报 exit 72），不能直接用。
	// 若 NSOAR_TOOLCHAIN/bin/llvm-ar 指向它，改为系统 /usr/bin/ar。
	if runtime.GOOS == "darwin" && strings.Contains(arBin, "llvm-ar") {
		if target, err := os.Readlink(arBin); err == nil && strings.HasSuffix(target, "/llvm-ar") {
			if _, err := os.Stat("/usr/bin/ar"); err == nil {
				arBin = "/usr/bin/ar"
			}
		}
	}

	stdlibDir := findStdlibDir()
	if stdlibDir == "" {
		return cli.Errorf(cli.ExitGeneral, "未找到标准库目录（查找 pkg/std/）")
	}
	outDir := filepath.Join(filepath.Dir(stdlibDir), "lib")
	if err := os.MkdirAll(outDir, 0755); err != nil {
		return cli.Errorf(cli.ExitGeneral, "无法创建输出目录 %s: %v", outDir, err)
	}

	cli.PrintInfo("编译标准库\n")
	cli.PrintInfo("源码目录: %s\n", stdlibDir)
	cli.PrintInfo("输出目录: %s\n", outDir)

	opts := build.Options{TargetPlatform: targetPlatform, Sysroot: sysroot, AllowIntrinsic: true}
	if logDir != "" {
		opts.LogStages = "all"
	}

	compiled, failed := 0, 0

	// ---- 标准库各包 ----
	packages := collectPackages(stdlibDir)
	cli.PrintInfo("找到 %d 个标准库包\n", len(packages))
	for _, pkgDir := range packages {
		name := filepath.Base(pkgDir)
		files := collectNsrFiles(pkgDir)
		if len(files) == 0 {
			continue
		}
		cli.PrintInfo("编译 %s...\n", name)
		libFile := filepath.Join(outDir, name, "lib"+name+".a")
		if err := buildOnePackage(name, files, libFile, opts, logDir); err != nil {
			cli.PrintWarning("  %v\n", err)
			failed++
			continue
		}
		cli.PrintSuccess("  %s: %s\n", name, libFile)
		compiled++
	}

	// 运行时（Nsoar 实现）不再在这里构建：它的源码**内嵌在编译器里**
	// （D246，package nsr + go:embed），每次 `nsoar build` 按需编译并按内容
	// 哈希缓存。因此 pkg/lib/ 下**不产生** libruntime.a —— 也就没有「安装
	// 目录里的运行时与 exe 版本不一致」这类问题。

	if failed > 0 || compiled == 0 {
		return cli.Errorf(cli.ExitGeneral, "标准库编译失败：成功 %d 个包，失败 %d 个", compiled, failed)
	}
	cli.PrintSuccess("标准库编译完成（%d 个包 + 运行时）\n", compiled)
	return nil
}

// buildOnePackage 用正规管线把一个包编译为静态库。
func buildOnePackage(name string, files []string, libFile string, opts build.Options, logDir string) error {
	objFile := filepath.Join(filepath.Dir(libFile), name+".o")
	if err := os.MkdirAll(filepath.Dir(libFile), 0755); err != nil {
		return err
	}
	pkgOpts := opts
	pkgOpts.EmitObject = objFile
	if logDir != "" {
		pkgOpts.LogStages = "all"
	}
	if _, err := build.CompilePackage(name, files, pkgOpts); err != nil {
		return err
	}
	defer os.Remove(objFile)
	if err := createStaticLib([]string{objFile}, libFile); err != nil {
		return cli.Errorf(cli.ExitGeneral, "创建 %s 失败: %v", filepath.Base(libFile), err)
	}
	return nil
}

// resolveAr 定位 llvm-ar：随附工具链优先，其次 PATH。
func resolveAr() string {
	// macOS 的 llvm-ar 有两个坑：brew 版可能不在 PATH；Xcode 的 /usr/bin/llvm-ar
	// 是 xcrun shim，缺少 CLT 时直接 exit 72。/usr/bin/ar 是系统自带的真 ar，
	// 能归档 clang -c 产出的 .o，优先用它。
	if runtime.GOOS == "darwin" {
		if _, err := os.Stat("/usr/bin/ar"); err == nil {
			return "/usr/bin/ar"
		}
	}
	// NSOAR_TOOLCHAIN 指向 macOS/自定义工具链目录（bin/ 下是 clang 包装与
	// llvm-ar 符号链接）；该目录不在 PATH 上，必须显式查。
	if dir := os.Getenv("NSOAR_TOOLCHAIN"); dir != "" {
		for _, cand := range []string{
			filepath.Join(dir, "bin", "llvm-ar"),
			filepath.Join(dir, "llvm-ar"),
		} {
			if st, err := os.Stat(cand); err == nil && !st.IsDir() {
				return cand
			}
		}
	}
	// NSOAR_MACOS_CLANG 指向 brew LLVM 的 clang，同目录一般有 llvm-ar。
	if cl := os.Getenv("NSOAR_MACOS_CLANG"); cl != "" {
		cand := filepath.Join(filepath.Dir(cl), "llvm-ar")
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			return cand
		}
	}
	if p, err := exec.LookPath("llvm-ar"); err == nil {
		return p
	}
	return "llvm-ar"
}

// createStaticLib 用 llvm-ar 归档（覆盖式创建）。
func createStaticLib(objFiles []string, libFile string) error {
	os.Remove(libFile) // 覆盖：rcs 会向已有归档追加，旧成员会残留
	args := append([]string{"rcs", libFile}, objFiles...)
	cmd := exec.Command(arBin, args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

// findStdlibDir 查找标准库目录。
func findStdlibDir() string {
	if exePath, err := os.Executable(); err == nil {
		exeDir := filepath.Dir(exePath)
		for _, c := range []string{
			filepath.Join(exeDir, "..", "pkg", "std"),
			filepath.Join(exeDir, "pkg", "std"),
			filepath.Join(exeDir, "..", "..", "Nsoar", "pkg", "std"),
			filepath.Join(exeDir, "..", "pkg", "stdlib"),
		} {
			if isDir(c) {
				return c
			}
		}
	}
	if cwd, err := os.Getwd(); err == nil {
		dir := cwd
		for i := 0; i < 6; i++ {
			for _, c := range []string{
				filepath.Join(dir, "Nsoar", "pkg", "std"),
				filepath.Join(dir, "pkg", "std"),
			} {
				if isDir(c) {
					return c
				}
			}
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
			dir = parent
		}
	}
	return ""
}

// collectPackages 收集标准库包目录（每个子目录一个包）。
//
// 同时收集**标准库子包**：`pkg/std/<包>/<版本>/<子路径>/` 这类带 .nsr 的
// 子目录也是一个包（导入写作 `impt "soar/css"`，包名 = 子路径末段）。
// 这样标准库可以按功能拆成可独立引入的子库，用户既能用总库也能只拉子库。
// 子包的产物路径是 lib/<包>/<子路径>/lib<子包名>.a，与顶层包不冲突。
func collectPackages(stdlibDir string) []string {
	entries, err := os.ReadDir(stdlibDir)
	if err != nil {
		return nil
	}
	var packages []string
	for _, e := range entries {
		if !e.IsDir() || e.Name() == "cache" {
			continue
		}
		root := filepath.Join(stdlibDir, e.Name())
		packages = append(packages, root)
		// 子包：在包的内容目录（有版本子目录就进版本目录）下找子目录。
		content := root
		if subs, err := os.ReadDir(root); err == nil {
			for _, se := range subs {
				if se.IsDir() && isVersionDirName(se.Name()) {
					content = filepath.Join(root, se.Name())
					break
				}
			}
		}
		packages = append(packages, collectSubPackages(content, "")...)
	}
	return packages
}

// collectSubPackages 递归收集内容目录下的子包（含 .nsr 的子目录）。
func collectSubPackages(dir, rel string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		sub := filepath.Join(dir, e.Name())
		subRel := e.Name()
		if rel != "" {
			subRel = rel + "/" + e.Name()
		}
		if hasNsrDirect(sub) {
			out = append(out, sub)
			continue
		}
		out = append(out, collectSubPackages(sub, subRel)...)
	}
	return out
}

// hasNsrDirect 目录自身（不递归）是否有 .nsr 文件。
func hasNsrDirect(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".nsr") {
			return true
		}
	}
	return false
}

// collectNsrFiles 收集目录中的 .nsr 文件。
// 若目录下存在版本子目录（如 1.0.0），只收集版本目录内的文件；否则收集
// 目录自身的 .nsr。
func collectNsrFiles(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	versionDirs := false
	for _, e := range entries {
		if e.IsDir() && isVersionDirName(e.Name()) {
			versionDirs = true
			break
		}
	}
	var files []string
	for _, e := range entries {
		full := filepath.Join(dir, e.Name())
		if e.IsDir() {
			if versionDirs && isVersionDirName(e.Name()) {
				files = append(files, collectNsrFiles(full)...)
			}
			continue
		}
		if !versionDirs && strings.HasSuffix(e.Name(), ".nsr") {
			files = append(files, full)
		}
	}
	return files
}

// isVersionDirName 判断目录名是否是版本号（数字与点组成且含点，如 1.0.0）。
func isVersionDirName(name string) bool {
	if name == "" {
		return false
	}
	hasDot := false
	for _, r := range name {
		if r == '.' {
			hasDot = true
			continue
		}
		if r < '0' || r > '9' {
			return false
		}
	}
	return hasDot
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

