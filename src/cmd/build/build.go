package build

import (
	"Nsoar/cli"
	hostplat "Nsoar/cmd/internal/hostplat"
	"Nsoar/codegen"
	"Nsoar/core"
	"Nsoar/lexer"
	"Nsoar/module"
	"Nsoar/nir"
	nirgen "Nsoar/nir/gen"
	nirinject "Nsoar/nir/inject"
	nirlower "Nsoar/nir/lower"
	niropt "Nsoar/nir/opt"
	nirstate "Nsoar/nir/state"
	"Nsoar/parser"
	runtimec "Nsoar/runtime/csrc"
	"Nsoar/runtime/nsr"
	"Nsoar/semantic"
	soartc "Nsoar/toolchain"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Command build 命令
type Command struct{}

func (c *Command) Name() string { return "build" }
func (c *Command) Usage() string {
	return "nsoar build [-o path] [--verbose] [--log stages] [--target platform] [--sysroot dir] [--debug] [--locked] [--backend states|fibers] [--asan] [--no-cell-param] [--no-region-direct] [--link-lib name] [source-file|project-dir]"
}
func (c *Command) Description() string { return "编译源文件或项目" }

// progressf / progressln 输出编译进度。
//
// 默认**安静**：与 go build / rustc 一致，正常构建不打印任何东西，成功即结束
// （错误由 Run 返回，由上层打印）。加 --verbose 才输出各阶段耗时与统计，
// 用于排查「卡在哪个阶段」「为什么这么慢」。
//
// 警告类信息不走这里——它们无论是否 --verbose 都应可见（见 fmt.Printf 调用）。
var buildVerbose bool

// diagnoseQuiet 为 true 时不向 stdout 打印阶段诊断（LSP 的 stdout 是 JSON-RPC）。
var diagnoseQuiet bool

func printDiagnostic(msg string) {
	if !diagnoseQuiet {
		fmt.Println("  " + msg)
	}
}

func progressf(format string, a ...any) {
	if buildVerbose {
		fmt.Printf(format, a...)
	}
}

func progressln(a ...any) {
	if buildVerbose {
		fmt.Println(a...)
	}
}

func (c *Command) Run(args []string) error {
	logStages := ""
	targetPlatform := ""
	sysroot := ""
	debugInfo := false
	backend := ""
	locked := false
	sanitize := ""
	// regionDirect / regionDirectOff：MAL §3.7.1 后端开关的命令行覆盖。
	// 默认由「构建模式 + 句柄有效性证书」决定（见 compileProgram）。
	regionDirect := false
	regionDirectOff := false
	cellParamOff := false
	buildVerbose = false
	outputPath := ""
	var linkLibs []string
	var extraObjs []string
	var filePath string

	// 解析参数
	for i := 0; i < len(args); i++ {
		if args[i] == "--help" || args[i] == "-h" {
			fmt.Println(c.Usage())
			return nil
		} else if args[i] == "--log" && i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
			logStages = args[i+1]
			i++
		} else if args[i] == "--target" && i+1 < len(args) {
			targetPlatform = args[i+1]
			i++
		} else if args[i] == "--sysroot" && i+1 < len(args) {
			sysroot = args[i+1]
			i++
		} else if args[i] == "--debug" {
			debugInfo = true
		} else if args[i] == "--verbose" || args[i] == "-v" {
			buildVerbose = true
		} else if (args[i] == "-o" || args[i] == "--output") && i+1 < len(args) {
			outputPath = args[i+1]
			i++
		} else if args[i] == "--locked" {
			locked = true
		} else if args[i] == "--backend" && i+1 < len(args) {
			backend = args[i+1]
			i++
		} else if args[i] == "--no-cell-param" {
			cellParamOff = true
		} else if args[i] == "--no-region-direct" {
			regionDirectOff = true
		} else if args[i] == "--region-direct" {
			regionDirect = true
		} else if args[i] == "--asan" {
			sanitize = "address"
		} else if args[i] == "--deny-unsafe" {
			// 已废弃（19_unsafe.md §9）：用户语法中已不存在 unsafe，本选项
			// 仍被接受以免破坏旧构建脚本，但不再产生任何效果。
		} else if args[i] == "--link-lib" && i+1 < len(args) {
			linkLibs = append(linkLibs, args[i+1])
			i++
		} else if args[i] == "--extra-obj" && i+1 < len(args) {
			extraObjs = append(extraObjs, args[i+1])
			i++
		} else if args[i] == "--sanitize" && i+1 < len(args) {
			sanitize = args[i+1]
			i++
		} else if args[i] == "--platforms" {
			// 列出所有支持的平台（普通输出：--platforms 本身就是请求，
			// 不应再被 --verbose 门控）。
			fmt.Println("支持的目标平台:")
			for _, name := range codegen.ListPlatforms() {
				p, _ := codegen.GetPlatform(name)
				fmt.Printf("  %-20s %s\n", name, p.Triple)
			}
			return nil
		} else if strings.HasPrefix(args[i], "-") && args[i] != "-" {
			return fmt.Errorf("未知选项 '%s'（--help 查看用法）", args[i])
		} else if filePath == "" {
			filePath = args[i]
		} else {
			return fmt.Errorf("多余的参数 '%s'（一次只能编译一个源文件或项目目录）", args[i])
		}
	}

	// 后端：默认无栈状态机（states）；--backend fibers 保留有栈 Fiber 回退
	if backend != "" && backend != "fibers" && backend != "states" {
		return fmt.Errorf("未知后端 %q（支持 states（默认）/ fibers）", backend)
	}

	opts := Options{
		LogStages:       logStages,
		TargetPlatform:  targetPlatform,
		Sysroot:         sysroot,
		DebugInfo:       debugInfo,
		Backend:         backend,
		Locked:          locked,
		Sanitize:        sanitize,
		RegionDirect:    regionDirect,
		RegionDirectOff: regionDirectOff,
		CellParamOff:    cellParamOff,
		LinkLibs:        linkLibs,
		ExtraObjs:       extraObjs,
		OutputPath:      outputPath,
	}

	// 项目模式：无参数（当前目录）或参数为目录时从该目录向上发现 nsoar.mod
	projectDir := ""
	if filePath == "" {
		cwd, err := os.Getwd()
		if err != nil {
			return fmt.Errorf("无法获取当前目录: %v", err)
		}
		projectDir = cwd
	} else if info, err := os.Stat(filePath); err == nil && info.IsDir() {
		projectDir = filePath
	}
	if projectDir != "" {
		result, err := CompileProject(projectDir, opts)
		if err != nil {
			return err
		}
		progressf("编译完成: %s\n", result.ExePath)
		return nil
	}

	// 单文件模式（注意：必须用 CompileWith 传完整 opts，否则 --asan 等新参数会被丢弃）
	result, err := CompileWith(filePath, opts)
	if err != nil {
		return err
	}

	progressf("编译完成: %s\n", result.ExePath)
	return nil
}

// withCrossHint 跨平台构建失败时附加 sysroot/工具链提示
// checkPlatformCapabilities 在语义分析之前拒绝目标平台尚未提供后端的标准库。
// 目标是杜绝「能编译、到目标机器上才报 libssl 缺失」这类伪成功。
// 只拦用户程序自己的 import：std 包自身在宿主上构建时不走这里。
func checkPlatformCapabilities(program *parser.Program, p *codegen.TargetPlatform) []string {
	if program == nil || p == nil {
		return nil
	}
	// 已确认没有 TLS 原生后端的移动目标：
	//   Android / HarmonyOS —— NDK 都不带 libssl，运行时也无法 dlopen；
	//   iOS —— SecureTransport **客户端**可用（rt_tls.inc Apple 段），
	//          因此不再拒绝，服务端单独报不支持。
	// macOS 虽有 POSIX dlopen 路径但依赖系统/用户安装的 libssl，
	// 保留可构建能力，由 tls.Available() 报告。
	switch p.OS {
	case "android", "harmonyos":
	default:
		return nil
	}
	blocked := map[string]string{
		"tls":  "该移动端 NDK 不带 libssl/libcrypto，运行时也没有可 dlopen 的实现（iOS 走 SecureTransport，不受此限）",
		"http": "HTTP 的 https 路径依赖 tls；该移动端请先用 net，或等待平台原生 TLS 后端",
	}
	var out []string
	for _, imp := range program.Imports {
		name := imp.Path
		if i := strings.LastIndexByte(name, '/'); i >= 0 {
			name = name[i+1:]
		}
		if why, ok := blocked[name]; ok {
			out = append(out, fmt.Sprintf("目标平台 %s 不支持标准库 '%s': %s", p.GetTriple(), imp.Path, why))
		}
	}
	return out
}

func withCrossHint(platform *codegen.TargetPlatform, err error) error {
	if platform == nil {
		return err
	}
	host := codegen.DetectHostPlatform()
	if host != nil && host.Triple != platform.Triple {
		return fmt.Errorf("%v（跨平台构建需要目标平台的 sysroot/交叉工具链；可用 --sysroot <path> 指定）", err)
	}
	return err
}

// CompileProject 编译项目（从 startDir 向上发现 nsoar.mod）。
// 入口目录内的所有 .nsr 文件属于同一个 main 包（共享命名空间）。
// DiagnoseProject 只做项目加载、解析与语义分析，返回结构化诊断。
// 供 LSP 等项目级工具使用；不进入 NIR/代码生成。
func DiagnoseProject(startDir string, opts Options) ([]core.Diagnostic, error) {
	diags, _, _, err := DiagnoseProjectFacts(startDir, opts)
	return diags, err
}

// DiagnoseProjectFacts 同 DiagnoseProject，额外返回表达式类型表与声明事实。
func DiagnoseProjectFacts(startDir string, opts Options) ([]core.Diagnostic, map[core.SourcePos]string, *semantic.DeclFacts, error) {
	opts.DiagnoseOnly = true
	opts.RecordTypes = true
	prevQuiet := diagnoseQuiet
	diagnoseQuiet = true
	defer func() { diagnoseQuiet = prevQuiet }()
	res, err := CompileProject(startDir, opts)
	if res == nil {
		return nil, nil, nil, err
	}
	return res.Diagnostics, res.ExprTypes, res.DeclFacts, err
}

// modValidationError 把 nsoar.mod 的诊断（module.ModDiagnostic）渲染成构建错误。
//
// 致命（非 warning）→ 返回带列表的错误；只有 warning → 打印后返回 nil。
// **项目模式与单文件模式共用**（此前单文件模式完全没有校验清单）。
func modValidationError(diags []module.ModDiagnostic) error {
	if len(diags) == 0 {
		return nil
	}
	var b strings.Builder
	fatal := false
	for _, d := range diags {
		if d.IsWarning() {
			progressf("  %s\n", d.String())
			continue
		}
		if !fatal {
			b.WriteString("nsoar.mod 校验失败:")
			fatal = true
		}
		b.WriteString("\n  - " + d.String())
	}
	if fatal {
		return fmt.Errorf("%s", b.String())
	}
	return nil
}

func CompileProject(startDir string, opts Options) (*CompileResult, error) {
	cfg := opts.config()
	// CompileSourcePackage 的语义就是「多文件合并成一个包编译单元」，
	loader, err := module.NewLoader(startDir, module.LoaderOptions{
		Target: targetFromPlatform(opts.TargetPlatform),
	})
	if err != nil {
		return nil, fmt.Errorf("未找到项目: %v", err)
	}
	proj := loader.Project
	if proj == nil {
		return nil, fmt.Errorf("未找到项目（nsoar.mod）")
	}
	if err := modValidationError(proj.Diags); err != nil {
		return nil, err
	}

	progressf("模块: %s (版本 %s)\n", proj.Mod.Name, proj.Mod.Version)

	entryDir, err := findEntryDir(startDir, proj.RootDir, loader)
	if err != nil {
		return nil, err
	}
	mainFiles, otherFiles, err := collectEntryFiles(entryDir, proj, loader)
	if err != nil {
		return nil, err
	}
	if len(otherFiles) > 0 {
		var names []string
		for _, f := range otherFiles {
			names = append(names, filepath.Base(f))
		}
		return nil, fmt.Errorf("入口目录 %s 中存在非 main 包文件: %s（主包文件必须全部声明 package main）",
			entryDir, strings.Join(names, ", "))
	}
	if len(mainFiles) == 0 {
		return nil, fmt.Errorf("入口目录 %s 中没有 package main 源文件", entryDir)
	}
	progressf("入口目录: %s（%d 个主包文件）\n", entryDir, len(mainFiles))

	logCfg := parseLogConfig(opts.LogStages, mainFiles[0])
	if logCfg.enabled {
		os.MkdirAll(logCfg.dir, 0755)
		progressf("  日志目录: %s\n", logCfg.dir)
	}

	// 增量编译：指纹 = 入口/项目源 + nsoar.mod/lock + std（全部）+ 编译选项 + 编译器自身。
	// 命中则直接复用上次产物（跳过全部前端与代码生成）。任何异常回退全量编译。
	if incrementalEnabled() && !logCfg.enabled && !opts.DiagnoseOnly {
		if key, exe, ok := incrementalFingerprintProject(proj, mainFiles, opts); ok {
			if rec, hit := incrementalLookup(key, exe); hit {
				progressf("增量编译命中缓存：%s\n", rec.ExePath)
				return &CompileResult{ExePath: rec.ExePath}, nil
			}
			_ = key
		}
	}
	program, parseErrCount, err := mergeMainFiles(mainFiles, logCfg)
	if err != nil {
		return nil, err
	}
	if len(program.Stmts) > 0 && !logCfg.enabled {
		progressf("  生成 AST: %d 条语句（已合并）\n", len(program.Stmts))
	}
	if logCfg.shouldLog("ast") {
		writeASTLog(logCfg.dir, program)
	}

	outputBase := projectOutputBase(entryDir, mainFiles, proj)
	startedAt := time.Now()
	res, err := compileProgram(program, parseErrCount, mainFiles[0], outputBase, cfg, loader, logCfg, true)
	if err == nil && res != nil && incrementalEnabled() && !logCfg.enabled && !opts.DiagnoseOnly {
		if key, _, ok := incrementalFingerprintProject(proj, mainFiles, opts); ok && res.ExePath != "" {
			incrementalStore(key, res.ExePath, len(mainFiles), time.Since(startedAt))
		}
	}
	return res, err
}

// targetFromPlatform 把 codegen 平台名（windows-amd64）映射为模块过滤目标。
func targetFromPlatform(name string) module.Target {
	if name == "" {
		return module.Target{}
	}
	parts := strings.Split(name, "-")
	if len(parts) < 2 {
		return module.Target{}
	}
	osName := parts[0]
	// 平台名可能是三段（windows-gnu-amd64 / linux-musl-arm64 /
	// linux-riscv64-musl）：末段通常是架构，但 ABI 后缀在最后时取前一段。
	arch := parts[len(parts)-1]
	switch arch {
	case "gnu", "musl", "msvc", "gnueabi", "gnueabihf", "eabi", "eabihf":
		if len(parts) >= 3 {
			arch = parts[len(parts)-2]
		}
	}
	switch osName {
	case "macos":
		osName = "darwin"
	}
	switch arch {
	case "x86_64", "x64":
		arch = "amd64"
	case "i386", "i686":
		arch = "386"
	}
	return module.Target{OS: osName, Arch: arch}
}

// findEntryDir 确定入口目录：起始目录 → 项目根 → 递归第一个含 package main 的目录。
func findEntryDir(startDir, rootDir string, loader *module.Loader) (string, error) {
	candidates := []string{startDir}
	if abs, err := filepath.Abs(startDir); err == nil && abs != startDir {
		candidates[0] = abs
	}
	rootAbs, _ := filepath.Abs(rootDir)
	if rootAbs != candidates[0] {
		candidates = append(candidates, rootAbs)
	}
	for _, dir := range candidates {
		files, err := module.CollectPackageFiles(dir, module.PackageFileFilter{
			Excludes: loader.Project.Excludes(),
			Target:   loader.Target,
			RootDir:  rootAbs,
		})
		if err != nil {
			continue
		}
		for _, f := range files {
			if packageClauseOf(f) == "main" {
				return dir, nil
			}
		}
	}
	// 递归查找
	var found string
	err := filepath.WalkDir(rootAbs, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if !d.IsDir() {
			return nil
		}
		name := d.Name()
		if path != rootAbs && (strings.HasPrefix(name, ".") || name == "pkg" || name == "build" || name == "bin") {
			return filepath.SkipDir
		}
		files, err := module.CollectPackageFiles(path, module.PackageFileFilter{
			Excludes: loader.Project.Excludes(),
			Target:   loader.Target,
			RootDir:  rootAbs,
		})
		if err != nil {
			return nil
		}
		for _, f := range files {
			if packageClauseOf(f) == "main" {
				found = path
				return filepath.SkipAll
			}
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if found == "" {
		return "", fmt.Errorf("项目中未找到 package main 源文件（从 %s 开始查找）", startDir)
	}
	return found, nil
}

// collectEntryFiles 收集入口目录的 main 包文件与非 main 文件（应用 excludes / //build:）。
func collectEntryFiles(dir string, proj *module.Project, loader *module.Loader) (mains, others []string, err error) {
	files, err := module.CollectPackageFiles(dir, module.PackageFileFilter{
		Excludes: proj.Excludes(),
		Target:   loader.Target,
		RootDir:  proj.RootDir,
	})
	if err != nil {
		return nil, nil, err
	}
	for _, f := range files {
		if packageClauseOf(f) == "main" {
			mains = append(mains, f)
		} else {
			others = append(others, f)
		}
	}
	return mains, others, nil
}

// packageClauseOf 读取文件头部的 package 声明（跳过注释/空行///build:）。
func packageClauseOf(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	for _, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "//") || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "package ") {
			return strings.TrimSpace(strings.TrimPrefix(line, "package "))
		}
		return ""
	}
	return ""
}

// mergeMainFiles 解析并合并主包多文件（共享命名空间）。
func mergeMainFiles(files []string, logCfg logConfig) (*parser.Program, int, error) {
	merged := &parser.Program{PackageName: "main"}
	parseErrCount := 0
	var errs []string
	seenImports := map[string]string{} // path\x00alias → path
	importVisible := map[string]string{}
	mainFnCount := 0

	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", f, err))
			continue
		}
		tokens := lexer.Tokenize(string(src), f)
		if logCfg.shouldLog("token") {
			writeTokenLog(logCfg.dir, tokens)
		}
		program, diags := parser.Parse(tokens, f)
		if diags.HasErrors() {
			parseErrCount += len(diags.Errors())
			for _, d := range diags.Errors() {
				printDiagnostic(d.String())
			}
		}
		if program == nil {
			continue
		}
		if program.PackageName != "main" {
			errs = append(errs, fmt.Sprintf("%s: 入口目录内的文件必须声明 package main（实际为 '%s'）",
				f, program.PackageName))
			continue
		}
		for _, imp := range program.Imports {
			visible := imp.Path
			if idx := strings.LastIndex(visible, "/"); idx >= 0 {
				visible = visible[idx+1:]
			}
			alias := ""
			if imp.Alias != nil {
				visible = imp.Alias.Value
				alias = imp.Alias.Value
			}
			key := imp.Path + "\x00" + alias
			if seenImports[key] != "" {
				continue
			}
			seenImports[key] = imp.Path
			if prev, ok := importVisible[visible]; ok && prev != imp.Path {
				errs = append(errs, fmt.Sprintf("%s: 导入名 '%s' 冲突（%s 与 %s）；请使用别名",
					f, visible, prev, imp.Path))
				continue
			}
			importVisible[visible] = imp.Path
			merged.Imports = append(merged.Imports, imp)
		}
		for _, stmt := range program.Stmts {
			if fn, ok := stmt.(*parser.FnStmt); ok && fn.Name != nil &&
				fn.Name.Value == "main" && fn.Receiver == nil {
				mainFnCount++
			}
			merged.Stmts = append(merged.Stmts, stmt)
		}
	}
	if len(errs) > 0 {
		return nil, parseErrCount, fmt.Errorf("%s", strings.Join(errs, "\n"))
	}
	if mainFnCount != 1 {
		return nil, parseErrCount, fmt.Errorf("项目入口必须恰好有一个 fn main（合并 %d 个文件后发现 %d 个）",
			len(files), mainFnCount)
	}
	return merged, parseErrCount, nil
}

// projectOutputBase 输出命名：main.nsr → main；否则首个主文件；最后回退模块名。
func projectOutputBase(entryDir string, mainFiles []string, proj *module.Project) string {
	for _, f := range mainFiles {
		if strings.EqualFold(filepath.Base(f), "main.nsr") {
			return strings.TrimSuffix(f, filepath.Ext(f))
		}
	}
	if len(mainFiles) > 0 {
		return strings.TrimSuffix(mainFiles[0], filepath.Ext(mainFiles[0]))
	}
	return filepath.Join(entryDir, proj.Mod.Name)
}

// resolveOutputBase 计算最终产物路径（不含平台扩展名）。
//
// 三件事：
//  1. -o 指定的路径优先；支持「文件路径」与「已存在的目录」两种写法
//     （目录写法与 go build -o dir/ 一致：保留入口名作文件名）
//  2. 未指定 -o 时沿用传统行为（与入口源文件同目录、同名）
//  3. 无论哪种情况，都保证父目录存在——否则 clang 链接时才报
//     "cannot open output file"，错误位置离真实原因很远
//
// 返回值不含扩展名：调用方用 platform.GetOutputExtension() 拼接（.exe / 空）。
func resolveOutputBase(defaultBase, outputPath, entryBase string, platform *codegen.TargetPlatform) (string, error) {
	base := defaultBase
	if outputPath != "" {
		p := outputPath
		// 目录形态：以分隔符结尾，或指向一个已存在的目录
		isDir := strings.HasSuffix(p, string(filepath.Separator)) ||
			strings.HasSuffix(p, "/")
		if fi, err := os.Stat(p); err == nil && fi.IsDir() {
			isDir = true
		}
		if isDir {
			// 保留入口名（main.nsr → main）；跨平台构建时扩展名由调用方补
			base = filepath.Join(p, entryBase)
		} else {
			// 文件形态：用户若显式写了目标平台的扩展名，去掉后再由调用方补，
			// 避免出现 app.exe.exe；写了别的扩展名则尊重用户（如 .bin）。
			ext := platform.GetOutputExtension()
			base = p
			// 非 Windows 目标 ext 为空：`-o hello.nsr` 会让链接器直接覆盖
			// 用户源文件。源扩展名永远是非法产物路径。
			if strings.EqualFold(filepath.Ext(p), ".nsr") {
				return "", fmt.Errorf("输出路径不能使用源文件扩展名 .nsr: %s", p)
			}
			if ext != "" && strings.EqualFold(filepath.Ext(p), ext) {
				base = strings.TrimSuffix(p, filepath.Ext(p))
			}
		}
	}
	if dir := filepath.Dir(base); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return "", fmt.Errorf("无法创建输出目录 %s: %v", dir, err)
		}
	}
	return base, nil
}

// CompileResult 编译结果
type CompileResult struct {
	ExePath   string
	LLFile    string
	NIRModule *nir.Module
	// ObjectPath 仅 EmitObject 模式非空：产出的目标文件路径。
	ObjectPath string
	// Diagnostics 仅 DiagnoseOnly 模式填充：语义分析诊断（含错误/警告）。
	Diagnostics []core.Diagnostic
	// ExprTypes 仅 RecordTypes 模式填充：表达式位置 → 类型串。
	ExprTypes map[core.SourcePos]string
	// DeclFacts 仅 RecordTypes 模式填充：语义声明事实（字段/签名）。
	DeclFacts *semantic.DeclFacts
}

// logConfig 日志配置
type logConfig struct {
	enabled bool
	dir     string
	stages  map[string]bool
}

// parseLogConfig 解析日志配置
// --log all        → 输出所有日志
// --log token,ast  → 只输出指定日志
// --log nir1,nir2  → 只输出指定 NIR 日志
func parseLogConfig(logStages string, sourceFile string) logConfig {
	// 未要求日志：**不创建任何目录**。空串与纯空白都按未开启处理
	// （避免 `--log ""` 这类误用在工作目录留下 build-log-* 空目录）。
	logStages = strings.TrimSpace(logStages)
	if logStages == "" {
		return logConfig{enabled: false}
	}
	// 误把下一个选项当成日志值（如 `--log --target linux`）时不启用，
	// 否则会建出一个名字以 "-" 开头的诡异目录。
	if strings.HasPrefix(logStages, "-") {
		return logConfig{enabled: false}
	}

	// 日志目录：源文件所在目录/build-log-<文件名>
	sourceDir := filepath.Dir(sourceFile)
	sourceName := strings.TrimSuffix(filepath.Base(sourceFile), filepath.Ext(sourceFile))
	logDir := filepath.Join(sourceDir, "build-log-"+sourceName)

	stages := make(map[string]bool)

	if logStages == "all" {
		stages["token"] = true
		stages["ast"] = true
		stages["semantic"] = true
		stages["nir1"] = true
		stages["nir2"] = true
		stages["nir3"] = true
		stages["core"] = true
		stages["llvm"] = true
	} else {
		for _, stage := range strings.Split(logStages, ",") {
			stages[strings.TrimSpace(stage)] = true
		}
	}

	return logConfig{
		enabled: true,
		dir:     logDir,
		stages:  stages,
	}
}

// shouldLog 检查是否需要输出指定阶段的日志
func (lc logConfig) shouldLog(stage string) bool {
	if !lc.enabled {
		return false
	}
	return lc.stages[stage]
}

// Compile 编译源文件
// Options 构建选项
type Options struct {
	LogStages      string // --log stages
	TargetPlatform string // --target
	Sysroot        string
	DebugInfo      bool
	Backend        string // "" = states（默认）, fibers
	Locked         bool   // --locked：严格校验 nsoar.lock，不自动写入
	// Sanitize 非空时启用地址消毒器（当前仅 "address"）：运行时与链接都用
	// -fsanitize=address -g -O1 重建，用于内存安全回归（悬垂/越界/双重释放）。
	// Windows 下同时把 asan 动态库复制到 exe 同目录，保证可直接运行。
	Sanitize string
	// RegionDirect MAL §3.7.1 后端配置：true = release（间接块表直寻址，
	// 热路径零查表）；false = debug（逐层查表 + 边界检查，非法句柄→nil）。
	// 两者语义相同——对合法句柄返回同一地址，只是诊断强度与指令数不同。
	RegionDirect bool
	// CellParamOff 关闭 `mut []T` 形参的身份单元伴生参数 ABI（--no-cell-param）。
	// 语义不变，只退回「每次数组访问重新解析句柄」的旧 ABI；用于快速回退/定位。
	CellParamOff bool
	// RegionDirectOff 强制使用 debug 后端（逐层判空），即使证书成立。
	// 对应 `--no-region-direct`。
	RegionDirectOff bool
	// LinkLibs（--link-lib <name>，可重复）为 extern fn 提供外部符号：
	// 每个名字追加 `-l<name>`（文档 01_语法/20_extern.md §4）。
	LinkLibs []string
	// ExtraObjs 直接追加到链接命令的目标文件（测试框架为 extern 用例
	// 编译同目录的 .c 后传入，让 extern fn / extern 变量能用到自定义符号）。
	ExtraObjs []string
	// EmitObject 非空时**只编译出目标文件**到该路径，跳过「编译运行时」
	// 与「链接」两个阶段，返回的 CompileResult.ObjectPath 指向它。
	//
	// 用于构建静态库（`nsoar std`）：标准库各包与运行时都是走**同一条
	// 正规编译管线**，只是终点从「可执行文件」换成「.o」——缓存、日志、
	// 平台选择、预编译复用、同包多文件合并等全部复用，不再需要 std 私下
	// 维护一套 compileFile 管线（历史上一堆符号重复/内联问题正源于那套）。
	EmitObject string
	// AllowIntrinsic 允许调用 `__` 前缀的内部函数与声明 intrinsic/linkname。
	//
	// 只有**标准库与运行时自身**在构建时需要打开：它们是编译器的受信任
	// 实现层，本来就按 ABI 符号名互相调用。普通用户代码必须保持关闭
	// （否则可绕过 unsafe 门禁直接调运行时内部函数，见 19_unsafe.md §7）。
	AllowIntrinsic bool
	// MergedPackage 表示本次编译的 Program 是**多个源文件合并**而成
	// （`CompileSourcePackage` 的用法：标准库包、运行时内核）。
	//
	// 合并后 AST 里各语句仍带各自的 Pos.File，但「同包跨文件访问本文件
	// 私有符号」这条规则在这里不适用——合并本来就是要把它们当一个整体
	// 编译单元处理（Go 的 go:embed 打包也是同理）。打开后语义层不再报
	// 文件私有可见性错误。
	MergedPackage bool
	// RuntimeKernel 声明本单元是运行时内核（src/runtime/nsr/）。
	// 内核函数不参与隐式 region 作用域记账：它实现 region 机制本身，
	// 入/出口 mark 会自递归，或在返回时释放刚交给调用方的 arena 对象。
	// 由 compileEmbeddedRuntime 设置。
	RuntimeKernel bool
	// OutputPath（-o <path>）指定输出位置，与 go build -o 对齐。
	//
	// 允许三种写法：
	//   - 带扩展名（out/app.exe）→ 精确路径，扩展名以用户写的为准
	//   - 不带扩展名（out/app）  → 按目标平台补 .exe（Windows）或不补
	//   - 以分隔符结尾（out/）   → 目录，文件名沿用入口名
	//
	// 空 = 传统行为（产物与入口源文件同目录、同名）。
	OutputPath string
	// DiagnoseOnly 语义分析结束后立即返回（不进入 NIR/LLVM/链接）。
	// 供 LSP 项目诊断使用；语义错误通过 CompileResult.Diagnostics 返回。
	DiagnoseOnly bool
	// RecordTypes 记录表达式类型（LSP 用）；正常编译关闭。
	RecordTypes bool
}

func (o Options) config() compileConfig {
	return compileConfig{
		targetPlatform:  o.TargetPlatform,
		sysroot:         o.Sysroot,
		debugInfo:       o.DebugInfo,
		backend:         o.Backend,
		locked:          o.Locked,
		sanitize:        o.Sanitize,
		regionDirect:    o.RegionDirect,
		regionDirectOff: o.RegionDirectOff,
		cellParamOff:    o.CellParamOff,
		linkLibs:        append([]string(nil), o.LinkLibs...),
		extraObjs:       append([]string(nil), o.ExtraObjs...),
		emitObject:      o.EmitObject,
		allowIntrinsic:  o.AllowIntrinsic,
		mergedPackage:   o.MergedPackage,
		runtimeKernel:   o.RuntimeKernel,
		outputPath:      o.OutputPath,
		diagnoseOnly:    o.DiagnoseOnly,
		recordTypes:     o.RecordTypes,
	}
}

// compileConfig 管线配置（内部）
type compileConfig struct {
	targetPlatform  string
	sysroot         string
	debugInfo       bool
	backend         string
	locked          bool
	regionDirectOff bool
	cellParamOff    bool
	sanitize        string
	// regionDirect MAL §3.7.1 后端配置（见 Options.RegionDirect）。
	regionDirect   bool
	linkLibs       []string
	extraObjs      []string
	emitObject     string
	allowIntrinsic bool
	mergedPackage  bool
	runtimeKernel  bool
	outputPath     string // -o：产物路径（空 = 沿用入口名同目录）
	diagnoseOnly   bool   // 仅语义诊断，不进入后端
	recordTypes    bool   // 记录表达式类型
}

// CompileWith 编译单个源文件（完整 Options，含 Sanitize 等）。
func CompileWith(filePath string, opts Options) (*CompileResult, error) {
	cfg := opts.config()

	// 包加载器：单文件编译沿用最近的 nsoar.mod（内部包/依赖/排除一致）；
	// 不在项目内时退化为独立加载器——`nsoar build /tmp/a.nsr` 是公开用法，
	// 不能因为找不到 nsoar.mod 就拒绝编译。
	startDir := filepath.Dir(filePath)
	loader, err := module.NewLoader(startDir, module.LoaderOptions{
		Target: targetFromPlatform(opts.TargetPlatform),
	})
	if err != nil {
		loader = module.NewStandaloneLoader(filePath, module.LoaderOptions{
			Target: targetFromPlatform(opts.TargetPlatform),
		})
	}
	// nsoar.mod 清单校验：**与项目模式同一口径**。
	//
	// 之前只有 `nsoar build`（项目目录模式）会校验清单，`nsoar build x.nsr` /
	// `nsoar run x.nsr`（单文件模式）完全跳过 → `nsoar = "9.9"` 这种非法
	// 版本声明照常编译通过（用户实测）。清单在单文件模式下同样被加载
	// （内部包/依赖/排除影响编译），诊断必须一起生效。
	if loader.Project != nil {
		if err := modValidationError(loader.Project.Diags); err != nil {
			return nil, err
		}
	}

	// 解析日志配置
	logCfg := parseLogConfig(opts.LogStages, filePath)
	if logCfg.enabled {
		os.MkdirAll(logCfg.dir, 0755)
		progressf("  日志目录: %s\n", logCfg.dir)
	}

	// 增量编译（单文件模式）：指纹 = 该文件 + 项目内源文件 + std + nsoar.mod/lock + 选项 + 编译器。
	if incrementalEnabled() && !logCfg.enabled && !opts.DiagnoseOnly {
		if key, exe, ok := incrementalFingerprintSingle(filePath, loader, opts); ok {
			if rec, hit := incrementalLookup(key, exe); hit {
				progressf("增量编译命中缓存：%s\n", rec.ExePath)
				return &CompileResult{ExePath: rec.ExePath}, nil
			}
		}
	}

	program, parseErrCount, err := parseSingleFile(filePath, logCfg)
	if err != nil {
		return nil, err
	}
	outputBase := strings.TrimSuffix(filePath, filepath.Ext(filePath))
	startedAt := time.Now()
	res, err := compileProgram(program, parseErrCount, filePath, outputBase, cfg, loader, logCfg, false)
	if err == nil && res != nil && incrementalEnabled() && !logCfg.enabled && !opts.DiagnoseOnly && res.ExePath != "" {
		if key, _, ok := incrementalFingerprintSingle(filePath, loader, opts); ok {
			incrementalStore(key, res.ExePath, 1, time.Since(startedAt))
		}
	}
	return res, err
}

// CompilePackage 把一个包的**全部源文件合并为一个编译单元**并编译，
// 走与普通程序完全相同的正规管线（Options.EmitObject 非空时只产出 .o）。
//
// 这是构建静态库（`nsoar std`）的入口：标准库各包与运行时都是「一个包 =
// 一个编译单元」，因此包内跨文件调用不会出现「被调方被内联进多个 .o」
// 导致的符号重复，也不需要按文件排序/预编译 .ll 之类的补丁。
//
// 与 CompileProject 的区别：后者要求入口目录里全是 package main 且有唯一
// main 函数；这里接受任意包名，且不要求 main。
func CompilePackage(pkgName string, files []string, opts Options) (*CompileResult, error) {
	if len(files) == 0 {
		return nil, fmt.Errorf("包 %s 没有源文件", pkgName)
	}
	cfg := opts.config()
	// 按 `//build:` 平台条件过滤（与项目构建同一条规则，module.PackageFileFilter）。
	// `nsoar std` 是把包目录下**全部** .nsr 交给这里合并的；不过滤的话
	// `//build: windows` 与 `//build: linux` 两套平台实现会被合并进同一编译
	// 单元 → `__soar_*` 重复定义（X11 迁移后实测）。
	target := targetFromPlatform(opts.TargetPlatform)
	if target.OS == "" {
		target = module.DefaultTarget()
	}
	kept := make([]string, 0, len(files))
	for _, f := range files {
		ok, _, err := module.FileMatchesTarget(f, target)
		if err != nil {
			return nil, err
		}
		if ok {
			kept = append(kept, f)
		}
	}
	if len(kept) == 0 {
		return nil, fmt.Errorf("包 %s 没有适用于目标平台 %s 的源文件", pkgName, target.String())
	}
	files = kept
	// CompileSourcePackage 的语义就是「多文件合并成一个包编译单元」，
	// 文件私有可见性规则不适用。在这里强制打开，调用方不必传。
	cfg.mergedPackage = true
	loader := module.NewStandaloneLoader(files[0], module.LoaderOptions{
		Target: target,
	})
	logCfg := parseLogConfig(opts.LogStages, files[0])
	if logCfg.enabled {
		os.MkdirAll(logCfg.dir, 0755)
		progressf("  日志目录: %s\n", logCfg.dir)
	}
	merged, parseErrCount, err := mergePackageSources(pkgName, files)
	if err != nil {
		return nil, err
	}
	outputBase := strings.TrimSuffix(files[0], filepath.Ext(files[0]))
	return compileProgram(merged, parseErrCount, files[0], outputBase, cfg, loader, logCfg, false)
}

// SourceFile 一份内存中的源文件（用于编译嵌入式源码，如 Go 的 go:embed 运行时）。
type SourceFile struct {
	// Name 文件名（参与诊断定位与符号名派生，如 "arena.nsr"）。
	Name string
	// Source 源码内容。
	Source []byte
}

// CompileSourcePackage 编译一组**内存中的源文件**（同一包）为单个目标文件，
// 走与 CompilePackage 完全相同的正规管线：解析 → 合并 → 语义 → NIR → codegen
// → clang -c。Options.EmitObject 必须非空。
//
// 用途：编译器内嵌的运行时源码（package rtembed）。这样运行时随 nsoar.exe
// 一起分发——不依赖安装目录里预先构建的 libruntime.a，也不可能出现
// 「exe 与运行时版本不一致」的错配（Go 的 runtime 走同样的思路）。
func CompileSourcePackage(pkgName string, files []SourceFile, opts Options) (*CompileResult, error) {
	if len(files) == 0 {
		return nil, fmt.Errorf("包 %s 没有源文件", pkgName)
	}
	if opts.EmitObject == "" {
		return nil, fmt.Errorf("CompileSourcePackage 需要 Options.EmitObject（只产出目标文件）")
	}
	cfg := opts.config()
	// CompileSourcePackage 的语义就是「多文件合并成一个包编译单元」，
	// 文件私有可见性规则不适用。在这里强制打开，调用方不必传。
	cfg.mergedPackage = true
	// 包加载器：内存源码没有真实路径，用一个稳定的虚拟路径作为 cwd 语义锚点，
	// 使 impt 解析落到可执行文件/源码树的目录上（运行时本身不 impt 用户包）。
	anchorPath := files[0].Name
	loader := module.NewStandaloneLoader(anchorPath, module.LoaderOptions{
		Target: targetFromPlatform(opts.TargetPlatform),
	})
	logCfg := parseLogConfig(opts.LogStages, anchorPath)
	if logCfg.enabled {
		os.MkdirAll(logCfg.dir, 0755)
		progressf("  日志目录: %s\n", logCfg.dir)
	}
	merged, parseErrCount, err := mergeSourcePackage(pkgName, files)
	if err != nil {
		return nil, err
	}
	// 中间产物（.ll）必须落在**唯一路径**：compileProgram 会把 .ll 写到
	// outputBase + ".ll"，若用源文件名（如 arena.ll）就会写到进程当前
	// 目录——并行测试时多个进程互相覆盖（实测 "user-mapped section open"
	// 且内嵌运行时编译失败）。放到 EmitObject 同目录、以它的名字为基。
	outputBase := strings.TrimSuffix(cfg.emitObject, filepath.Ext(cfg.emitObject))
	return compileProgram(merged, parseErrCount, anchorPath, outputBase, cfg, loader, logCfg, false)
}

// mergeSourcePackage 是 mergePackageSources 的内存版。
func mergeSourcePackage(pkgName string, files []SourceFile) (*parser.Program, int, error) {
	merged := &parser.Program{PackageName: pkgName}
	parseErrCount := 0
	var errs []string
	seenImports := map[string]string{}
	for _, f := range files {
		program, diags := parser.Parse(lexer.Tokenize(string(f.Source), f.Name), f.Name)
		if diags.HasErrors() {
			parseErrCount += len(diags.Errors())
			for _, d := range diags.Errors() {
				errs = append(errs, d.String())
			}
		}
		if program == nil {
			continue
		}
		if program.PackageName != pkgName {
			errs = append(errs, fmt.Sprintf("%s: 期望 package %s（实际为 %s）",
				f.Name, pkgName, program.PackageName))
			continue
		}
		for _, imp := range program.Imports {
			key := imp.Path
			if imp.Alias != nil {
				key += "\x00" + imp.Alias.Value
			}
			if seenImports[key] != "" {
				continue
			}
			seenImports[key] = imp.Path
			merged.Imports = append(merged.Imports, imp)
		}
		merged.Stmts = append(merged.Stmts, program.Stmts...)
	}
	if len(errs) > 0 {
		return nil, parseErrCount, fmt.Errorf("%s", strings.Join(errs, "\n"))
	}
	return merged, parseErrCount, nil
}

// mergePackageSources 把同一包的多个源文件合并成一个 Program（保留各自
// import，按出现顺序拼接语句）。与 mergeMainFiles 的区别：不要求 package main、
// 不要求唯一 main 函数。
func mergePackageSources(pkgName string, files []string) (*parser.Program, int, error) {
	merged := &parser.Program{PackageName: pkgName}
	parseErrCount := 0
	var errs []string
	seenImports := map[string]string{}
	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", f, err))
			continue
		}
		program, diags := parser.Parse(lexer.Tokenize(string(src), f), f)
		if diags.HasErrors() {
			parseErrCount += len(diags.Errors())
			for _, d := range diags.Errors() {
				errs = append(errs, d.String())
			}
		}
		if program == nil {
			continue
		}
		if program.PackageName != pkgName {
			errs = append(errs, fmt.Sprintf("%s: 期望 package %s（实际为 %s）",
				f, pkgName, program.PackageName))
			continue
		}
		for _, imp := range program.Imports {
			key := imp.Path
			if imp.Alias != nil {
				key += "\x00" + imp.Alias.Value
			}
			if seenImports[key] != "" {
				continue
			}
			seenImports[key] = imp.Path
			merged.Imports = append(merged.Imports, imp)
		}
		merged.Stmts = append(merged.Stmts, program.Stmts...)
	}
	if len(errs) > 0 {
		return nil, parseErrCount, fmt.Errorf("%s", strings.Join(errs, "\n"))
	}
	return merged, parseErrCount, nil
}

// parseSingleFile 读取、词法/语法分析并输出阶段日志。
func parseSingleFile(filePath string, logCfg logConfig) (*parser.Program, int, error) {
	src, err := os.ReadFile(filePath)
	if err != nil {
		return nil, 0, fmt.Errorf("无法读取文件 '%s': %v", filePath, err)
	}

	phaseT0 = time.Now()
	progressln("=== 阶段 1: 词法分析 ===")
	tokens := lexer.Tokenize(string(src), filePath)
	progressf("  生成 %d 个 Token\n", len(tokens))

	// 输出 Token 日志
	if logCfg.shouldLog("token") {
		writeTokenLog(logCfg.dir, tokens)
	}

	phaseMark("2: 语法分析")
	progressln("=== 阶段 2: 语法分析 ===")
	program, diags := parser.Parse(tokens, filePath)
	parseErrCount := 0
	if diags.HasErrors() {
		parseErrCount = len(diags.Errors())
		for _, d := range diags.Errors() {
			printDiagnostic(d.String())
		}
	}
	progressf("  生成 AST: %d 条语句\n", len(program.Stmts))

	// 输出 AST 日志
	if logCfg.shouldLog("ast") {
		writeASTLog(logCfg.dir, program)
	}
	return program, parseErrCount, nil
}

// compileProgram 对已解析（或已合并）的 AST 执行语义分析 → NIR → 链接。
// outputBase 决定 .ll / 可执行文件 / 临时目标的输出路径（不含扩展名）。
func compileProgram(program *parser.Program, parseErrCount int, filePath, outputBase string, cfg compileConfig, loader *module.Loader, logCfg logConfig, projectMode bool) (*CompileResult, error) {
	targetPlatform := cfg.targetPlatform
	// 绑定包在 nsoar.mod 里声明的 [link] libs：extern fn 需要的 C 库。
	// 用户不用手写 --link-lib（文档 20_extern.md §4）；命令行仍可追加。
	if loader != nil {
		if mod := loader.Mod(); mod != nil && len(mod.LinkLibs) > 0 {
			cfg.linkLibs = append(append([]string(nil), mod.LinkLibs...), cfg.linkLibs...)
		}
	}
	// 目标平台字长（D313）：`isize`/`usize` 按它解析成 int64/int32。
	// 必须在语义分析**之前**设置——ResolveTypeName 在分析期就被调用。
	p, err := codegen.GetPlatform(targetPlatform)
	if err != nil {
		// 未显式指定 --target：按宿主平台决定字长（32 位宿主不能按 64 位编译）。
		p = codegen.DetectHostPlatform()
	}
	if p != nil {
		switch p.Arch {
		case "arm", "386", "mips", "mipsle":
			core.SetTargetWordBits(32)
		default:
			core.SetTargetWordBits(64)
		}
	}
	if problems := checkPlatformCapabilities(program, p); len(problems) > 0 {
		var b strings.Builder
		b.WriteString("目标平台能力检查失败:\n")
		for _, s := range problems {
			b.WriteString("  - " + s + "\n")
		}
		return nil, fmt.Errorf("%s", strings.TrimRight(b.String(), "\n"))
	}
	sysroot := cfg.sysroot
	debugInfo := cfg.debugInfo
	backend := cfg.backend

	phaseMark("3: 语义分析")
	progressln("=== 阶段 3: 语义分析 ===")
	// 语义分析只在**语法完全正确**时进行：错误恢复会留下 nil 子节点
	// （如关键字被当变量名时的初始化表达式），而语义层的遍历按「完整 AST」
	// 设计（直线访问子节点）。在不完整 AST 上继续分析会 panic，且得到的
	// 语义诊断大多是解析错误的级联噪声。语法错误已单独打印，构建同样失败。
	var markers *semantic.MemoryMarkers
	var analyzer *semantic.Analyzer
	var semDiags *core.Diagnostics
	semErrCount := 0
	if program != nil && parseErrCount == 0 {
		analyzer = semantic.NewAnalyzer(filePath)
		analyzer.RecordTypes = cfg.recordTypes
		analyzer.SetPackageLoader(loader)
		if p != nil {
			analyzer.TargetOS = p.OS
		}
		// 标准库/运行时自身构建：允许 __ 内部函数与 intrinsic/linkname 声明。
		analyzer.AllowIntrinsic = cfg.allowIntrinsic
		// 多文件合并成一个编译单元（标准库包/运行时）：文件私有可见性
		// 规则不适用（合并本就是当一个整体处理）。
		analyzer.MergedPackage = cfg.mergedPackage
		program, markers, semDiags = analyzer.Analyze(program)
		if semDiags.HasErrors() {
			semErrCount = len(semDiags.Errors())
			if !cfg.diagnoseOnly {
				for _, d := range semDiags.Errors() {
					printDiagnostic(d.String())
				}
			}
		}
		progressf("  内存标记: %d 个节点\n", markers.Count())
	}

	// 仅诊断模式：语义分析后立即返回（不进入 NIR/LLVM/链接）。
	// 语法错误时 semDiags 为空，由 LSP 的单文件语法诊断覆盖。
	if cfg.diagnoseOnly {
		res := &CompileResult{}
		if semDiags != nil {
			res.Diagnostics = semDiags.All()
		}
		if analyzer != nil {
			res.ExprTypes = analyzer.ExprTypes()
			res.DeclFacts = analyzer.DeclFacts()
		}
		return res, nil
	}

	// 任一阶段有错即停止管线（尽可能多报后统一失败）
	if parseErrCount > 0 || semErrCount > 0 {
		switch {
		case parseErrCount > 0 && semErrCount > 0:
			return nil, fmt.Errorf("编译失败: 语法错误 %d 个 + 语义错误 %d 个", parseErrCount, semErrCount)
		case parseErrCount > 0:
			return nil, fmt.Errorf("语法分析失败（%d 个错误）", parseErrCount)
		default:
			return nil, fmt.Errorf("语义分析失败（%d 个错误）", semErrCount)
		}
	}

	// 可执行程序必须有 main：否则链接期才报 libmingw32 的 undefined reference，
	// 错误位置远离真实原因（空文件/只含包声明的文件）。
	if cfg.emitObject == "" && !cfg.mergedPackage && !cfg.runtimeKernel && program != nil {
		hasMain := false
		for _, s := range program.Stmts {
			if fn, ok := s.(*parser.FnStmt); ok && fn.Name != nil && fn.Name.Value == "main" {
				hasMain = true
				break
			}
		}
		if !hasMain {
			return nil, fmt.Errorf("程序缺少 main 函数")
		}
	}

	// 输出语义分析日志
	if logCfg.shouldLog("semantic") {
		writeSemanticLog(logCfg.dir, markers)
	}

	// 项目模式：--locked 在语义分析后严格校验锁文件
	if projectMode && loader != nil && cfg.locked {
		rep, err := loader.VerifyLock()
		if err != nil {
			return nil, cli.Errorf(cli.ExitLock, "锁文件校验失败: %v", err)
		}
		if !rep.OK() {
			return nil, cli.Errorf(cli.ExitLock, "--locked: %s", rep.Error())
		}
	}

	phaseMark("4.1: NIR 语义翻译")
	progressln("=== 阶段 4.1: NIR 语义翻译 ===")
	// 泛型单态化回调：为特化函数补语义分析（类型检查 + drop 标记）
	var specMarkers []*semantic.MemoryMarkers
	// 特化名 → 该特化专属的 marker 表（翻译器按函数名切换，见
	// nirgen.WithSpecMarkers）。map 是引用类型，回调里边翻译边填充即可。
	specMarkerByName := make(map[string]*semantic.MemoryMarkers)
	specErrCount := 0
	onSpecialize := func(fn *parser.FnStmt, typeParams map[string]string, sourceName string) {
		if analyzer == nil || semDiags == nil {
			return
		}
		prev := len(semDiags.Errors())
		if m := analyzer.AnalyzeSpecializedFunc(fn, typeParams, sourceName); m != nil {
			specMarkers = append(specMarkers, m)
			if fn != nil && fn.Name != nil && fn.Name.Value != "" {
				specMarkerByName[fn.Name.Value] = m
			}
			// assume 不依赖特化类型：并入主表，翻译器 translateCall 才能
			// 把 `assume(cond)` 发射成 AssumeInst（供 S5 静态证明）。
			// 特化体的 DropDesc 仍留在独立表里（由 Inject 消费）。
			m.CopyAssumeTo(markers)
		}
		for _, d := range semDiags.Errors()[prev:] {
			printDiagnostic(d.String())
			specErrCount++
		}
	}
	var readOnlyParam func(funcName string, index int) bool
	var mutParam func(funcName string, index int) bool
	var mutParamEscapes func(funcName string, index int) bool
	if analyzer != nil {
		readOnlyParam = analyzer.IsReadOnlyParam
		mutParam = analyzer.IsMutParam
		mutParamEscapes = analyzer.MutParamEscapes
	}
	// 运行时结构体偏移 → 编译期常量（见 offsetProbeValues）。
	// 探针失败不阻断构建：退回普通调用（发布构建仍由 ThinLTO 折叠）。
	opts := []nirgen.TranslateOption{
		nirgen.WithPackageLoader(loader),
		nirgen.WithPackageFileASTs(analyzer.PackageFileASTs()),
		// 特化体的内存标记（逃逸判定/Ownership/DropDesc）：不注入的话特化
		// 体内所有 marker 查询落空 → 全部按堆处理 → 栈本体结构体泄漏
		// （S8-A 误报「重绑覆盖仍存活的令牌」，实测 sort.sortBy_i64_dyn）。
		nirgen.WithSpecMarkers(specMarkerByName),
	}
	// 回滚开关：关闭 `mut []T` 的身份单元伴生参数 ABI（见设计文档
	// 设计-数组元素内联与可变形参ABI.md §A）。语义不变，只影响指令数。
	if cfg.cellParamOff {
		opts = append(opts, nirgen.WithCellParamDisabled())
	}
	if constFns := runtimeConstFns(cfg.targetPlatform); len(constFns) > 0 {
		opts = append(opts, nirgen.WithConstFns(constFns))
	}
	// MAL §6.1 单一判据：区域所有者表由语义层预计算，翻译层/lower/codegen
	// 共用同一份表（布局与所有权判定不得分叉）。
	ownerTable := analyzer.RegionOwnerNIRTable()
	opts = append(opts, nirgen.WithRegionOwnerTable(ownerTable))
	// P2b：区域所有者结构体句柄表示，默认开启（MAL §6.1/§6.3.1）。
	// `NSOAR_STRUCT_HANDLES=0` 回退到迁移期指针表示（std/runtime 必须同开关重建）。
	structHandles := os.Getenv("NSOAR_STRUCT_HANDLES") != "0"
	opts = append(opts, nirgen.WithStructHandles(structHandles))
	// P2b-2：纯值结构体字段内联，默认开启（MAL §6.1）。
	// `NSOAR_VALUE_INLINE=0` 回退指针表示（std/runtime 必须同开关重建）。
	valueInline := os.Getenv("NSOAR_VALUE_INLINE") != "0"
	opts = append(opts, nirgen.WithValueInline(valueInline))
	if cfg.runtimeKernel {
		opts = append(opts, nirgen.WithRuntimeKernel(true))
	}
	nir1, genErrs := nirgen.Translate(program, filePath, onSpecialize, readOnlyParam, mutParam, mutParamEscapes, markers, analyzer.IsFuncInherited, analyzer.ReturnOriginOf, analyzer.StringReturnFresh, analyzer.InheritedReturnTypes(), analyzer.StructDroppersGet, analyzer.StructClonersGet, backend != "fibers", analyzer.GlobalEnv(), opts...)
	// 用户析构/克隆 ID → 函数名：NIR 降级据此把 desc 的 'D' token 变成直接调用。
	if nir1 != nil {
		nir1.DropperFuncs = analyzer.DroppersByID()
		nir1.ClonerFuncs = analyzer.ClonersByID()
		nir1.OwnerStructs = ownerTable
		// P2b：区域所有者结构体句柄化（默认关闭，逐步迁移；开启后
		// std/runtime 必须用同一开关重建）。
		nir1.StructHandles = structHandles
		if !nir1.StructHandles {
			// 表示关闭：语义层的 Handle 标记不得泄漏到生成器（否则会按
			// i64 ABI 生成而实际槽里是指针）。
			nir.ClearDropTypeHandles(nir1)
		}
		if !valueInline {
			nir.ClearDropTypeInline(nir1)
		}
	}
	if len(genErrs) > 0 {
		for _, e := range genErrs {
			fmt.Println("  错误: " + e)
		}
		return nil, fmt.Errorf("NIR 翻译失败（%d 个错误）", len(genErrs))
	}
	progressf("  NIR1: %d 个函数\n", len(nir1.Functions))

	// 线性核心：恰好一次消费检查（设计-线性核心与隐式借用）。
	// 默认 strict（构建失败）；NSOAR_LINEAR=report 打印清单，=0 关闭。
	if env := os.Getenv("NSOAR_LINEAR"); env != "0" {
		mode := env
		if mode == "" {
			mode = "strict"
		}
		if vs := analyzer.LinearViolations(); len(vs) > 0 {
			var sb strings.Builder
			sb.WriteString("线性核心：以下 Linear 值未被恰好消费一次：")
			for _, v := range vs {
				sb.WriteString("\n  " + v)
			}
			if mode == "strict" {
				return nil, fmt.Errorf("%s", sb.String())
			}
			fmt.Fprintf(os.Stderr, "%s\n", sb.String())
		}
		// L3：NIR 级结构复核（ScopeEnd/DropInst 与 ValDecl 线性标记一致）。
		if vs := niropt.VerifyLinearOwnership(nir1); len(vs) > 0 {
			var sb strings.Builder
			sb.WriteString("线性核心 NIR 证明失败：")
			for _, v := range vs {
				sb.WriteString("\n  " + v.String())
			}
			if mode == "strict" {
				return nil, fmt.Errorf("%s", sb.String())
			}
			fmt.Fprintf(os.Stderr, "%s\n", sb.String())
		}
	}
	if specErrCount > 0 {
		return nil, fmt.Errorf("泛型特化语义错误 %d 个", specErrCount)
	}

	// 输出 NIR1 日志
	if logCfg.shouldLog("nir1") {
		writeNIRLog(logCfg.dir, "nir1", nir1)
	}

	// S6-1 元数据不变量：非法区间表说明翻译器有缺陷（后续包含证明会失准），
	// 直接阻断构建。O(作用域数)，构建期成本可忽略。
	for _, fn := range nir1.Functions {
		if len(fn.RegionPlan) == 0 {
			continue
		}
		if errs := niropt.ValidateRegionPlanFast(fn.RegionPlan); len(errs) > 0 {
			return nil, fmt.Errorf("内部错误：函数 %s 的 region 元数据不合法: %v", fn.Name, errs)
		}
	}

	// P2a：包含证明驱动的自动晋升消除（MAL §6.3/§9.2）。源 region 包含
	// 宿主的存储直接存对象/句柄，删除深拷贝；证不出的保留给 P3 诊断。
	persistElided := niropt.ElideContainedPromotions(nir1)

	// §9.2 P3/P4：持久化诊断。**默认 strict**（纯 region + 区间包含证明：
	// 证不出的拥有型存储 = 编译错误，不再自动深拷贝）。`report` 仅列清单
	// 并继续编译；`0`/`off` 回退迁移期自动晋升行为。
	persistMode := os.Getenv("NSOAR_PERSIST")
	if persistMode == "" {
		persistMode = "strict"
	}
	switch persistMode {
	case "report", "strict":
		type persistSite struct {
			fn, pos string
			kind    nir.PromoteKind
		}
		var sites []persistSite
		for _, fn := range nir1.Functions {
			for _, b := range fn.Blocks {
				for _, inst := range b.Instrs {
					if c, ok := inst.(*nir.CallInst); ok && c.AutoPromote &&
						c.PromoteKind == nir.PromoteStore {
						sites = append(sites, persistSite{fn.Name, c.PromotePos.String(), c.PromoteKind})
					}
				}
			}
		}
		fmt.Fprintf(os.Stderr, "[persist] elided=%d remaining=%d\n", persistElided, len(sites))
		for i, s := range sites {
			if i >= 50 {
				fmt.Fprintf(os.Stderr, "  ... 其余 %d 处\n", len(sites)-i)
				break
			}
			fmt.Fprintf(os.Stderr, "  %s fn=%s kind=%s\n", s.pos, s.fn, s.kind)
		}
		if os.Getenv("NSOAR_PERSIST_DETAIL") != "" {
			for _, line := range niropt.ExplainContainedPromotions(nir1) {
				fmt.Fprintln(os.Stderr, line)
			}
		}
		if persistMode == "strict" && len(sites) > 0 {
			return nil, fmt.Errorf("严格持久化：%d 处自动晋升。"+
				"按 MAL §9.2，需改为 region 区间包含或显式 .clone()"+
				"（NSOAR_PERSIST=report 查看清单）", len(sites))
		}
	}

	// S6-2 区间包含证明（MAL §9.2）：纯分析，不改变生成代码。
	// report：逐条打印依赖边判定；strict：仅对显式/借用零拷贝路径报错
	// （S6-2 尚无该标记，因此与 report 等价——留给 S6-3 接入）。
	switch os.Getenv("NSOAR_REGION_PROOF") {
	case "report", "strict":
		findings := niropt.AnalyzeRegionProof(nir1)
		proven, refuted, unknown := niropt.SummarizeRegionFindings(findings)
		fmt.Fprintf(os.Stderr, "[region] edges=%d proven=%d refuted=%d unknown=%d\n",
			len(findings), proven, refuted, unknown)
		if env := os.Getenv("NSOAR_REGION_PROOF_DETAIL"); env != "" {
			fmt.Fprint(os.Stderr, niropt.FormatRegionFindings(findings))
		}
	}

	// §8/S6-4：把语义 region 归属写到 ValDecl 元数据（纯标记，不改代码）。
	// 帧级收割分析（原 inject/liveness.go）已合并进 nir/opt，在下面执行。
	nirinject.MarkFrameRegions(nir1, markers, specMarkers)

	// S6-4a region 聚类分析（report-only）：统计可拆簇与保守回退原因，
	// 不改变生成代码。S6-4b 发射簇级 mark/release 前先用它评估收益。
	if os.Getenv("NSOAR_REGION_CLUSTER") == "report" {
		reps := niropt.AnalyzeRegionClusters(nir1)
		scopes, splits := niropt.SummarizeRegionClusters(reps)
		fmt.Fprintf(os.Stderr, "[region-cluster] scopes=%d splits=%d\n", scopes, splits)
		if env := os.Getenv("NSOAR_REGION_CLUSTER_DETAIL"); env != "" {
			fmt.Fprint(os.Stderr, niropt.FormatRegionClusters(reps))
		}
	}
	// S6-4b：保守子集的簇级 rewind（默认开启；=0 回滚）。
	if os.Getenv("NSOAR_REGION_CLUSTER") != "0" &&
		os.Getenv("NSOAR_REGION_CLUSTER") != "report" {
		n := niropt.InsertClusterRewinds(nir1)
		progressf("  region cluster: %d 个函数插入簇级 rewind\n", n)
	}
	// §8/S6-4：帧级 region 收割（被调方帧值最后使用后回滚水位）。
	// 独立于簇级开关——它承载的是内存峰值正确性（原 inject/liveness.go）。
	if n := niropt.InsertFrameRewinds(nir1); n > 0 {
		progressf("  region frame harvest: %d 个函数插入提前回滚\n", n)
	}

	// S6-3a 借用视图克隆候选分析（report-only）：统计可零拷贝的声明处
	// 视图克隆；不删除任何指令。S6-3b 发射前先看 proven 数量。
	if os.Getenv("NSOAR_REGION_ZEROCOPY") == "report" {
		fs := niropt.AnalyzeViewClones(nir1)
		cand, proven, refuted, unknown := niropt.SummarizeViewClones(fs)
		fmt.Fprintf(os.Stderr, "[region-zerocopy] candidates=%d proven=%d refuted=%d unknown=%d\n",
			cand, proven, refuted, unknown)
		if env := os.Getenv("NSOAR_REGION_ZEROCOPY_DETAIL"); env != "" {
			fmt.Fprint(os.Stderr, niropt.FormatViewClones(fs))
		}
	}
	// S6-3b：执行被证明安全的借用视图零拷贝（默认开启；=0 回滚）。
	if os.Getenv("NSOAR_REGION_ZEROCOPY") != "0" &&
		os.Getenv("NSOAR_REGION_ZEROCOPY") != "report" {
		n, elidedViews := niropt.ElideProvenViewClones(nir1)
		progressf("  region zero-copy: %d 个视图克隆改为零拷贝\n", n)
		// 标记同步：视图化后该绑定不拥有对象、不释放。不同步会让 S7-1
		// 释放覆盖复核把「标记需要释放但代码是视图」报成泄漏（实测
		// array/50_arena_elem_same_lifetime 的 `val p := zs[0]`）。
		if len(elidedViews) > 0 {
			syncElidedViewMarkers(markers, elidedViews)
			for _, mm := range specMarkers {
				syncElidedViewMarkers(mm, elidedViews)
			}
		}
	}

	// MAL §5.3/§9.7：析构段 slot 结构断言（注入前）。
	if os.Getenv("NSOAR_DROP_VERIFY") != "0" {
		if vs := niropt.VerifyScopeDropPlan(nir1); len(vs) > 0 {
			var sb strings.Builder
			sb.WriteString("MAL §5.3 析构段结构断言失败（ScopeEnd slot 表非法）：")
			for _, v := range vs {
				sb.WriteString("\n  " + v.String())
			}
			return nil, fmt.Errorf("%s", sb.String())
		}
	}

	phaseMark("4.2: NIR 内存注入")
	progressln("=== 阶段 4.2: NIR 内存注入 ===")
	// S6-2b 唯一所有者证明（纯分析）：默认 `needs` 模式下，区域继承值的
	// **容器/用户析构字段**释放仍要求唯一所有者证明（字符串字段是 ARC，
	// 不需要）。证不出 → 注入器跳过释放，S7 strict 报编译错误。
	//   NSOAR_OWNER_PROOF=report|strict  只报告
	var ownerProof *niropt.OwnerProof
	injMode := os.Getenv("NSOAR_INJECT_INCALLEE")
	ownProofEnv := os.Getenv("NSOAR_OWNER_PROOF")
	if injMode == "" || injMode == "needs" || injMode == "proven" ||
		ownProofEnv == "report" || ownProofEnv == "strict" {
		ownerProof = niropt.AnalyzeOwnerProof(nir1)
	}
	if env := os.Getenv("NSOAR_OWNER_PROOF"); env == "report" || env == "strict" {
		if ownerProof == nil {
			ownerProof = niropt.AnalyzeOwnerProof(nir1)
		}
		proven, refuted, unknown := ownerProof.Summary()
		fmt.Fprintf(os.Stderr, "[owner-proof] proven=%d refuted=%d unknown=%d\n", proven, refuted, unknown)
		if os.Getenv("NSOAR_OWNER_PROOF_DETAIL") != "" {
			fmt.Fprint(os.Stderr, niropt.FormatOwnerFindings(ownerProof.Findings()))
			fmt.Fprint(os.Stderr, niropt.FormatRegionSummaries(nir1))
		}
	}
	// 注入前快照：观察 region/零拷贝/尾段移交等 pass 对 NIR1 的改写
	// （尤其 ScopeEnd.Vars 与 ValDecl）。--log preinject 启用。
	if logCfg.shouldLog("preinject") {
		writeNIRLog(logCfg.dir, "preinject", nir1)
	}
	// 区域继承值作为**唯一克隆源**：克隆只复制字段，源本体随 arena 回滚，
	// 但字段里的静态/堆资源不随之释放 → 克隆后补 release_desc（默认开启；
	// NSOAR_CLONE_SRC_RELEASE=0 回滚）。
	if os.Getenv("NSOAR_CLONE_SRC_RELEASE") != "0" {
		if n := niropt.ReleaseInheritedCloneSources(nir1, markers, specMarkers); n > 0 {
			progressf("  clone-source release: %d 处\n", n)
		}
	}
	nir2 := nirinject.Inject(nir1, markers, specMarkers, ownerProof) // MAL §5.3/§9.7：析构段 slot 结构断言（注入后：逆注册序、无重复）。
	if os.Getenv("NSOAR_DROP_VERIFY") != "0" {
		if vs := niropt.VerifyInjectedDrops(nir2); len(vs) > 0 {
			var sb strings.Builder
			sb.WriteString("MAL §5.3 析构段结构断言失败（DropInst 段非法）：")
			for _, v := range vs {
				sb.WriteString("\n  " + v.String())
			}
			return nil, fmt.Errorf("%s", sb.String())
		}
	}
	if !structHandles {
		// 注入器新建的 DropInst/CancelDrop 直接引用语义层 DropType；
		// 表示关闭时必须再归一一次，否则生成器会按句柄 ABI 发射。
		nir.ClearDropTypeHandles(nir2)
	}
	// S7-1：拥有型值的「恰好一次释放」复核（注入后）。
	// **默认 strict**：用户代码的确证泄漏是编译错误（内存语义缺陷必须编译期
	// 报错）；`report` 只统计；`0` 关闭；`DETAIL=1` 逐条输出。
	//
	// 2026-11-27 起**不再豁免**标准库/运行时 .nsr 源码：实测 std 18 包与
	// 内嵌运行时内核在 strict 下违规为 0；把它们纳入门禁后，任何回归都会
	// 在 `nsoar std` / 用户构建时直接报错。C/汇编平台桩不经过 NIR，天然
	// 不在此验证范围内（见 S7 设计 §4）。
	ownVerify := os.Getenv("NSOAR_OWNERSHIP_VERIFY")
	if ownVerify == "" {
		ownVerify = "strict"
	}
	if ownVerify != "0" {
		if vs := niropt.VerifyOwnedAccounting(nir2, markers, specMarkers); len(vs) > 0 {
			if ownVerify == "strict" {
				var sb strings.Builder
				sb.WriteString("拥有型值未被释放（泄漏，S7-1）：")
				for _, v := range vs {
					sb.WriteString("\n  " + v.String())
				}
				return nil, fmt.Errorf("%s", sb.String())
			}
			fmt.Fprintf(os.Stderr, "[ownership] %d 个拥有型变量未释放\n", len(vs))
			if os.Getenv("NSOAR_OWNERSHIP_DETAIL") != "" {
				fmt.Fprint(os.Stderr, niropt.FormatOwnershipViolations(vs))
			}
		}
	}
	// S8-A：编译期泄漏闭合证明（所有权令牌，**不依赖语义标记**）。
	// 从分配点/形参契约出发，证明每个拥有型令牌都有归宿；证不出即报错。
	// **默认 strict**：证不出归宿 = 编译错误；`report` 只统计，`0/off` 关闭。
	// 2026-11-27 起 std/运行时 .nsr **不再作为 TCB 豁免**（实测 0 违规）；
	// C/汇编平台层不经过 NIR，不在本证明范围。
	leakProof := os.Getenv("NSOAR_LEAK_PROOF")
	if leakProof == "" {
		leakProof = "strict"
	}
	if leakProof != "0" && leakProof != "off" {
		inheritedFn := func(name string) bool { return analyzer != nil && analyzer.IsFuncInherited(name) }
		// S8-D：路径敏感出口释放合成。语义层的 move 标记是函数级静态的，
		// 某分支 `r>` 转移后注入器会去掉整条变量的作用域释放；其余路径上
		// 它仍存活 → 泄漏。这里在「分配支配出口且从未消费」的出口补 drop。
		if n := 0; os.Getenv("NSOAR_LEAK_SYNTH") != "0" && func() bool { n = niropt.SynthesizeExitDrops(nir2, markers, specMarkers, inheritedFn); return n > 0 }() {
			if os.Getenv("NSOAR_LEAK_SYNTH_TRACE") != "" {
				fmt.Fprintf(os.Stderr, "[leak-synth] 插入 %d 条路径敏感出口释放\n", n)
			}
		}
		if vs := niropt.VerifyLeakClosure(nir2, markers, specMarkers, inheritedFn); len(vs) > 0 {
			if leakProof == "strict" {
				var sb strings.Builder
				sb.WriteString("编译期泄漏闭合证明失败（S8-A：证不出归宿即拒绝编译）：")
				for _, v := range vs {
					sb.WriteString("\n  " + v.String())
				}
				return nil, fmt.Errorf("%s", sb.String())
			}
			fmt.Fprintf(os.Stderr, "[leak-proof] %d 项拥有型令牌未闭合\n", len(vs))
			if os.Getenv("NSOAR_LEAK_PROOF_DETAIL") != "" {
				for _, v := range vs {
					fmt.Fprintf(os.Stderr, "  %s\n", v.String())
				}
			}
		}
	}
	if !valueInline {
		nir.ClearDropTypeInline(nir2)
	}
	progressf("  NIR2: %d 个函数\n", len(nir2.Functions))

	// 输出 NIR2 日志
	if logCfg.shouldLog("nir2") {
		writeNIRLog(logCfg.dir, "nir2", nir2)
	}

	phaseMark("4.3: NIR 优化")
	progressln("=== 阶段 4.3: NIR 优化 ===")
	nir3 := niropt.Optimize(nir2)
	progressf("  NIR3: %d 个函数\n", len(nir3.Functions))

	// S8-A′：**优化后**再证一次泄漏闭合（交付给降级/代码生成的就是 nir3）。
	//
	// 上面的 VerifyLeakClosure 跑在 nir2（注入后、**优化前**）。Optimize 会
	// 内联（inlineCalls）、循环合并（mergeFillLoops/mergeAppendLoops）、
	// 删指令（DCE）、CSE val_ref、尾调用标记……其中任何一步都可能让
	// 「nir2 上闭合的令牌」在 nir3 上不再闭合（例如内联把被调方的 drop 搬进
	// 调用方、DCE 删掉一个 Def 无人用的 drop 指令、合并把 push 循环换成一次
	// runtime 调用）。
	//
	// 只在 nir2 上证明 = 证明的是「不是交付的那份程序」。这里对 nir3 再跑
	// 同一套必须性活性检查：两种可能的产出都是错——真泄漏（必须报错）
	// 或误报（说明 Optimize 不保所有权语义，必须修 Optimize）。
	//
	// 模式**跟随 NSOAR_LEAK_PROOF**（strict/report/0），与 nir2 同口径；
	// NSOAR_LEAK_PROOF_NIR3 可单独覆盖（=0 关闭）。
	if env := os.Getenv("NSOAR_LEAK_PROOF_NIR3"); env != "0" {
		mode := env
		if mode == "" {
			mode = os.Getenv("NSOAR_LEAK_PROOF")
			if mode == "" {
				mode = "strict"
			}
		}
		if mode != "0" && mode != "off" {
			inheritedFn3 := func(name string) bool { return analyzer != nil && analyzer.IsFuncInherited(name) }
			if vs := niropt.VerifyLeakClosure(nir3, markers, specMarkers, inheritedFn3); len(vs) > 0 {
				if mode == "strict" {
					var sb strings.Builder
					sb.WriteString("编译期泄漏闭合证明失败（S8-A′：优化后 NIR3 上证不出归宿）：")
					for _, v := range vs {
						sb.WriteString("\n  " + v.String())
					}
					return nil, fmt.Errorf("%s", sb.String())
				}
				fmt.Fprintf(os.Stderr, "[leak-proof-nir3] %d 项拥有型令牌未闭合\n", len(vs))
				if os.Getenv("NSOAR_LEAK_PROOF_DETAIL") != "" {
					for _, v := range vs {
						fmt.Fprintf(os.Stderr, "  %s\n", v.String())
					}
				}
			}
		}
	}

	// MAL §9.5：尾段移交 / 无洞证明（纯静态，零运行时代码）。
	// 默认强制；NSOAR_TAIL_VERIFY=report 只报告，=0 关闭（调试回滚）。
	if env := os.Getenv("NSOAR_TAIL_VERIFY"); env != "0" {
		if vs := niropt.VerifyTailTransfers(nir3); len(vs) > 0 {
			var sb strings.Builder
			sb.WriteString("MAL §9.5 尾段移交证明失败（编译器产生了非尾段 region 操作）：")
			for _, v := range vs {
				sb.WriteString("\n  " + v.String())
			}
			if env == "report" {
				fmt.Fprintf(os.Stderr, "%s\n", sb.String())
			} else {
				return nil, fmt.Errorf("%s", sb.String())
			}
		}
	}

	// S6-5a compact 安全点提示（默认开启；=0 回滚；report 只统计）。
	switch os.Getenv("NSOAR_REGION_COMPACT") {
	case "0":
		// 关闭
	case "report":
		pts := niropt.InsertCompactHints(nir3)
		fmt.Fprintf(os.Stderr, "[region-compact] points=%d\n", len(pts))
		if env := os.Getenv("NSOAR_REGION_COMPACT_DETAIL"); env != "" {
			fmt.Fprint(os.Stderr, niropt.FormatCompactPoints(pts))
		}
	default:
		n := niropt.ApplyCompactHints(nir3)
		progressf("  region compact: %d 个安全点提示\n", n)
	}

	// C：共享全局可变状态的隐藏同步（用户程序；std/runtime 是 TCB）。
	// 非 main 的用户库包保守地把导出/地址被取用的函数视为任务可达。
	// NSOAR_GLOBAL_SYNC=0 回滚。
	if !cfg.allowIntrinsic && program != nil && os.Getenv("NSOAR_GLOBAL_SYNC") != "0" {
		conservative := program.PackageName != "" && program.PackageName != "main"
		n, err := niropt.ApplyGlobalSync(nir3, niropt.GlobalSyncOptions{Conservative: conservative})
		if err != nil {
			return nil, err
		}
		if n > 0 {
			progressf("  global sync: %d 个事务\n", n)
		}
	}

	// 用户代码不得直接使用原子内存原语（mem.atomic*）：安全子集只能通过
	// sync.Atomic 的已证明 API 访问共享内存。std/运行时是 TCB（已由 S7/S8
	// 证明覆盖），豁免。这样用户自建无锁协议的每个共享访问都是原子 API 或
	// 隐藏锁事务 —— 数据竞争由构造排除；协议本身的线性一致性是算法问题，
	// 不是内存安全缺陷。
	if !cfg.allowIntrinsic {
		for _, fn := range nir3.Functions {
			if fn == nil || len(fn.Blocks) == 0 {
				continue
			}
			if loader != nil && loader.IsStdlibSource(fn.File) {
				continue
			}
			for _, b := range fn.Blocks {
				for _, inst := range b.Instrs {
					if _, ok := inst.(*nir.AtomicInst); ok {
						return nil, fmt.Errorf("用户代码不能直接使用原子内存原语（函数 %s）：请使用 sync.Atomic 的 API，共享可变全局由编译器自动加锁", fn.Name)
					}
				}
			}
		}
	}

	// 输出 NIR3 日志（放在 S5 检查之前：证不出时也能拿到现场）
	if logCfg.shouldLog("nir3") {
		writeNIRLog(logCfg.dir, "nir3", nir3)
	}

	// S5 静态边界（MAL §3.9）：用户代码的数组访问必须**编译期证明**在界内。
	// 证明来源：常量下标/字面量与切片长度、move/复制传播、直行 push、
	// 循环归纳变量、显式守卫、编译期契约 `assume(cond)`、只读形参 direct
	// ABI、闭包槽。
	//
	// **默认强制**（用户确认 assume 机制后提升为默认）：
	//   NSOAR_BOUNDS_STRICT=0  仅报告、不阻断（调试用回滚开关）
	//   NSOAR_BOUNDS_REPORT=1  逐条打印未证明访问
	//
	// 标准库是随编译器分发的信任计算基（TCB），其内部访问不进入门禁
	// （保留运行期边界检查，见 Loader.IsStdlibSource）；运行时源同样由
	// --allow-intrinsic 豁免。
	if vs := niropt.BoundsViolations(nir3); len(vs) > 0 {
		report := os.Getenv("NSOAR_BOUNDS_REPORT") != ""
		strict := os.Getenv("NSOAR_BOUNDS_STRICT") != "0"
		if report {
			fmt.Fprintf(os.Stderr, "[bounds] %d unproven accesses\n", len(vs))
			for _, v := range vs {
				fmt.Fprintf(os.Stderr, "[bounds]   %s:%d %s idx=%s\n", v.File, v.Line, v.Func, v.Index)
			}
		}
		if !cfg.allowIntrinsic && strict && !report {
			var sb strings.Builder
			gated := 0
			for _, v := range vs {
				if loader != nil && loader.IsStdlibSource(v.File) {
					continue // 标准库 TCB：保留运行期检查，不阻断构建
				}
				kind := "读取"
				if v.IsSet {
					kind = "写入"
				}
				if gated == 0 {
					sb.WriteString("S5 静态边界：以下数组访问无法在编译期证明在界内（MAL §3.9）：")
				}
				gated++
				sb.WriteString(fmt.Sprintf("\n  %s:%d %s %s idx=%s", v.File, v.Line, v.Func, kind, v.Index))
			}
			if gated > 0 {
				sb.WriteString("\n请在访问前加显式守卫（if i >= 0 { if i < xs.len() { … } }）、" +
					"编译期契约 assume(cond)，或改用可证明的下标范围；" +
					"越界必须是编译错误，不能留到运行时。")
				return nil, fmt.Errorf("%s", sb.String())
			}
		}
	}

	phaseMark("4.4: NIR 降级")
	progressln("=== 阶段 4.4: NIR 降级 ===")
	coreNIR := nirlower.Lower(nir3)
	progressf("  Core NIR: %d 个函数\n", len(coreNIR.Functions))

	// 输出 Core NIR 日志
	if logCfg.shouldLog("core") {
		writeNIRLog(logCfg.dir, "core", coreNIR)
	}

	// ESC 无栈状态机 lowering（默认启用；--backend fibers 使用有栈 Fiber 回退）
	if backend != "fibers" {
		progressln("=== 阶段 4.5: 无栈状态机 lowering ===")
		if err := nirstate.Transform(coreNIR, nirstate.Options{Enabled: true}); err != nil {
			return nil, err
		}
		n := 0
		for _, f := range coreNIR.Functions {
			if f.IsStateMachine {
				n++
			}
		}
		progressf("  状态机函数: %d 个\n", n)
	}

	phaseMark("5: 代码生成")
	progressln("=== 阶段 5: 代码生成 ===")
	// 工具链在代码生成前解析：随附 mingw-w64 系统根存在时，Windows 默认改用
	// windows-gnu 目标（不依赖 MSVC/Windows SDK，等价 Zig 的随附 libc 方案）。
	tc := soartc.Resolve()
	// 随附工具链是「版本确定」的：VERSION 与实际 clang 不符时直接失败，
	// 避免用户机器上的工具链漂移导致构建差异（Zig 同款约束）。
	if tc.Source == soartc.SourceBundled && tc.ManifestVersion != "" {
		if _, err := tc.Verify(); err != nil {
			return nil, fmt.Errorf("随附 LLVM 工具链校验失败: %v", err)
		}
	}
	platform, platErr := hostplat.Select(tc, targetPlatform)
	if platErr != nil {
		return nil, platErr
	}
	progressf("  目标平台: %s (%s)\n", platform.Triple, platform.Arch)

	// 多工具链单元选择（D317）：Windows 上的 LLVM 发行包按后端裁剪编译，
	// 没有哪个包覆盖全部架构（随附 llvm-mingw = x86/ARM + mingw 运行库，
	// 官方发行包 = x86/ARM/RISC-V + compiler-rt）。这里按**目标三元组**
	// 挑选能生成该后端的单元，并用该单元自己的 sysroot / resource-dir。
	// 选不到时立即报错并给指引，而不是编译到一半才在 clang 里撞
	// "unable to create target"。
	unit, unitSysroot := tc.SelectFor(platform.OS, platform.Triple)
	if unit == nil {
		return nil, withCrossHint(platform, fmt.Errorf(
			"随附工具链不支持目标 %s（clang %s 未启用该后端）。%s",
			targetPlatform, soartc.ShortClangVersion(tc.Version), soartc.MissingBackendHint()))
	}
	if unit.Clang != tc.Clang {
		progressf("  交叉工具链: %s（来源 %s）\n", unit.Clang, unit.Refs)
	}
	if sysroot == "" {
		sysroot = unitSysroot
	}
	// 需要用户提供 SDK 的平台（macOS/iOS/Android/HarmonyOS，D318）：
	// 随附工具链没有它们的头文件与运行库。这里先尝试**自动发现**——
	// 环境变量（NSOAR_* / ANDROID_NDK_HOME / SDKROOT…）与常见安装位置，
	// 找到就用；找不到才在阶段 5 之前明确报错并给出获取方式，
	// 而不是等编译 runtime.c 才报 "stdlib.h file not found"。
	if sysroot == "" && platform.SDKSysrootEnv != "" {
		if p, ok := hostplat.ResolveSDKSysroot(platform.OS, platform.Arch,
			platform.Triple, platform.SDKSysrootEnv); ok {
			sysroot = p
			progressf("  SDK 系统根: %s\n", p)
		} else {
			return nil, fmt.Errorf(
				"目标 %s 需要目标平台 SDK，但未找到：\n  %s\n"+
					"  也可用 --sysroot <path> 指定。",
				targetPlatform, platform.SDKSysrootHint)
		}
	}
	// 系统 glibc 的 Linux 目标（非 musl）：交叉编译同样需要目标系统的
	// 头文件与库。在 Linux 主机上原生编译时系统自带；在 Windows/macOS
	// 上交叉编译则需要 --sysroot 或把工具链放到目标机上。
	if sysroot == "" && platform.OS == "linux" && !strings.Contains(platform.Triple, "musl") &&
		runtime.GOOS != "linux" {
		return nil, fmt.Errorf(
			"目标 %s 使用系统 glibc，但当前是 %s 主机，没有它的头文件与库。\n"+
				"  推荐改用静态目标 %s-musl（随附 musl 系统根，开箱即用），\n"+
				"  或用 --sysroot <path> 指定目标系统的根目录。",
			targetPlatform, runtime.GOOS, strings.TrimSuffix(targetPlatform, "-"+platform.Arch))
	}
	// sysroot 可能在上面的 SDK 解析中才确定（unit 选择时还不知道）。
	// CompileFlagsFor/LinkFlagsFor 读的是 unit.Sysroot，这里必须同步回去，
	// 否则 C 侧运行时编译拿不到 --sysroot（报 "stdlib.h not found"）。
	if sysroot != "" && unit.Sysroot != sysroot {
		unit.Sysroot = sysroot
	}

	// -o 输出路径：到这一步才确定目标平台，扩展名要按平台补（D321）。
	// 覆盖 outputBase 后，后面的 .ll / _runtime.o / 可执行文件全部随之落到新位置。
	if cfg.outputPath != "" {
		entry := strings.TrimSuffix(filepath.Base(outputBase), filepath.Ext(outputBase))
		if entry == "" {
			entry = "main"
		}
		nb, err := resolveOutputBase(outputBase, cfg.outputPath, entry, platform)
		if err != nil {
			return nil, err
		}
		outputBase = nb
	}
	// 调试信息（--debug）：生成行号映射（!dbg 元数据）
	coreNIR.DebugInfo = debugInfo
	if debugInfo {
		progressln("  调试信息: 启用（行号映射到 .nsr 源文件）")
	}
	llIR, cgErr := codegen.GenerateWithConfig(coreNIR, platform, codegen.Config{
		RegionDirect: cfg.regionDirect,
		Debug:        cfg.debugInfo,
	})
	if cgErr != nil {
		return nil, cgErr
	}
	// MAL §3.3 / §3.7.1：后端选择 = 编译期常量 + 句柄有效性证书。
	//
	// §3.7.1 规定 release 后端声明的 `REGION_DIRECT` 为 true、debug 后端为
	// false，换后端 = 换编译参数。而「能不能用 release」的前提是 §3.3 的
	// 证明义务成立：每条 deref 的句柄在使用点都必然存活。
	//
	// 因此默认规则：
	//   · debug 构建 / 消毒器构建 → 一律 debug 后端（诊断优先）；
	//   · 普通构建且证书成立     → release 后端（省掉逐层判空）；
	//   · 普通构建但证书不成立   → debug 后端（宁可多几条检查）。
	//
	// `--region-direct` 可强制打开（跳过证书判定），`--no-region-direct`
	// 可强制关闭。release 路径仍保留 `h == 0` 守卫——「零值数组 = 空数组」
	// 是语言语义，不能交给静态证明（§0.1 的零值规则）。
	if !cfg.debugInfo && cfg.sanitize == "" && !cfg.regionDirectOff {
		if cfg.regionDirect || coreNIR.HandlesProven {
			cfg.regionDirect = true
			progressln("  句柄有效性证书: 通过 → 后端 = release（REGION_DIRECT=true）")
		} else {
			progressln("  句柄有效性证书: 不成立 → 后端 = debug（REGION_DIRECT=false）")
		}
	} else if cfg.debugInfo || cfg.sanitize != "" {
		progressln("  构建模式需要诊断 → 后端 = debug（REGION_DIRECT=false）")
	}
	progressf("  生成 LLVM IR: %d 字节\n", len(llIR))

	// 输出 .ll 文件
	llFile := outputBase + ".ll"
	if err := os.WriteFile(llFile, []byte(llIR), 0644); err != nil {
		return nil, fmt.Errorf("无法写入 LLVM IR 文件: %v", err)
	}
	progressf("  LLVM IR 文件: %s\n", llFile)

	// 输出 .ll 到日志目录
	if logCfg.shouldLog("llvm") {
		logLLFile := filepath.Join(logCfg.dir, filepath.Base(llFile))
		os.WriteFile(logLLFile, []byte(llIR), 0644)
	}

	// ---- 只产目标文件模式（构建静态库：nsoar std）----
	// 走完与普通程序完全相同的「词法→语法→语义→NIR→codegen」，
	// 到此把 .ll 编成 .o 就结束：不编译运行时、不链接。
	if cfg.emitObject != "" {
		objArgs := []string{"-c", "--target=" + platform.Triple, "-Wno-override-module", "-O2"}
		// LTO（D258）：Nsoar 侧运行时与 C 侧运行时是**两个编译单元**，
		// 而 Nsoar 代码里有大量对 C 导出偏移函数（nsoar_chan_off_* 等）的
		// 调用。没有 LTO 时每次字段访问都是一次真实的跨模块调用——目标文件
		// 里曾有 1275 处这样的重定位。开启后链接器把它们全部内联成常量，
		// channel 1M 从 ~36ms 回到 ~25ms。
		// 只在普通构建启用：-O0/-g 调试构建需要逐语句对应，ASan 亦有已知
		// 的 LTO 兼容问题，都会跳过；跨架构目标也不行（ThinLTO 后端跑在宿主上，
		// 见 hostplat.SupportsLTO，D317）。
		if canLTO(platform, debugInfo, cfg.sanitize) {
			objArgs = append(objArgs, ltoFlag)
		}
		objArgs = append(objArgs, sanitizeCompileFlags(cfg.sanitize)...)
		if debugInfo || cfg.sanitize != "" {
			objArgs = append(objArgs, "-g")
		}
		objArgs = append(objArgs, hostplat.CompileFlagsFor(unit, platform)...)
		objArgs = append(objArgs, llFile, "-o", cfg.emitObject)
		if extra := os.Getenv("NSOAR_CFLAGS"); extra != "" {
			objArgs = append(objArgs, strings.Fields(extra)...)
		}
		objCmd := exec.Command(unit.Clang, objArgs...)
		objCmd.Stdout = os.Stdout
		objCmd.Stderr = os.Stderr
		if err := objCmd.Run(); err != nil {
			return nil, fmt.Errorf("生成目标文件失败（%s）: %v", cfg.emitObject, err)
		}
		if !logCfg.shouldLog("llvm") {
			os.Remove(llFile)
		}
		return &CompileResult{LLFile: llFile, ObjectPath: cfg.emitObject, NIRModule: coreNIR}, nil
	}

	phaseMark("6: 编译运行时")
	progressln("=== 阶段 6: 编译运行时 ===")
	// 确定性 LLVM 工具链：随附 toolchain/ > NSOAR_TOOLCHAIN > CLANG_PATH > 系统 PATH。
	clangPath := unit.Clang
	// mingw-w64 目标：显式指定随附系统根，并优先用同目录 lld 链接。
	// 注意：不显式传 --sysroot。随附 llvm-mingw 的 clang 会按自身位置自动定位
	// <root>/x86_64-w64-mingw32 与 <root>/include；一旦显式传 --sysroot，clang 会
	// 退回通用 mingw 驱动并索要 -lgcc（随附工具链不含 libgcc，改用 compiler-rt）。
	if tc.Found && tc.Version != "" {
		progressf("  工具链: %s（clang %s，来源 %s）\n", clangPath, tc.Version, tc.Source)
	} else if tc.IsBundled() {
		progressf("  工具链: %s（来源 %s）\n", clangPath, tc.Source)
	} else {
		fmt.Printf("  警告: 未定位到随附 LLVM 工具链，回退到系统 clang；建议使用随附工具链或设置 NSOAR_TOOLCHAIN\n")
	}

	// 查找 runtime.c（相对于可执行文件或当前目录）
	runtimeC := findRuntimeC()
	runtimeO := outputBase + "_runtime.o"

	// 进度：运行时编译 / 链接参数在两处用到 debugInfo 与 sanitize
	sanitizeArgs := sanitizeCompileFlags(cfg.sanitize)

	runtimeFromCache := false
	prebuilt := findPrebuiltRuntime(platform, cfg, clangPath)
	if prebuilt != nil {
		// 预编译运行时包（<安装根>/lib/runtime/<triple>/）：直接链接，跳过编译。
		progressf("  预编译运行时: %s\n", filepath.Dir(prebuilt.cObj))
		runtimeO = prebuilt.cObj
		runtimeFromCache = true
	} else if runtimeC != "" {
		progressf("  运行时源码: %s\n", runtimeC)
		rtOpt := "-O2"
		if debugInfo || cfg.sanitize != "" {
			// 调试构建：运行时也 -O0 -g，保证断点/单步可进入运行时函数
			rtOpt = "-O0"
		}
		if cfg.sanitize != "" {
			rtOpt = "-O1" // ASan 推荐 -O1：既保留行号又不过度优化
		}
		// 函数/数据分段：链接时 --gc-sections 会丢弃未引用的运行时函数
		// （TLS、网络、子进程等）。Windows 上这些函数静态导入 WS2_32 /
		// CRYPT32 / Secur32，哪怕空程序也要加载它们——实测空程序启动
		// 22.8ms/100 → 21.5ms/100，接近 Rust。-ffunction-sections 不改变
		// 优化级别，也不影响被实际引用的函数（ld 保留其所在 section）。
		compileArgs := []string{"-c", "--target=" + platform.Triple, "-Wno-override-module", rtOpt,
			"-ffunction-sections", "-fdata-sections", "-o", runtimeO, runtimeC}
		if canLTO(platform, debugInfo, cfg.sanitize) {
			compileArgs = append(compileArgs, ltoFlag) // 见 D258：与 Nsoar 运行时一起 LTO
		}
		compileArgs = append(compileArgs, sanitizeArgs...)
		if extra := os.Getenv("NSOAR_CFLAGS"); extra != "" {
			compileArgs = append(compileArgs, strings.Fields(extra)...)
		}
		if debugInfo || cfg.sanitize != "" {
			compileArgs = append(compileArgs, "-g")
		}
		compileArgs = append(compileArgs, hostplat.CompileFlagsFor(unit, platform)...)
		// 调试：NSOAR_DEBUG_SCHED=1 时打开运行时调度日志（仅诊断用）
		if os.Getenv("NSOAR_DEBUG_SCHED") != "" {
			compileArgs = append(compileArgs, "-DNSOAR_DEBUG_SCHED")
		}
		// 缓存键 = 运行时全部源码内容 + 编译参数 + clang 身份（换 clang/改运行时即失效）
		// 缓存键还须包含 Nsoar 侧运行时实现（libruntime.a 里的 linkname 函数）：
		// 那些函数是同一批 ABI 符号的实现，改动它们必须让 runtime.o 缓存失效，
		// 否则新旧实现混用会堆损坏（实测 unsafe/34 崩溃）。
		// 缓存键只含 C 侧运行时源码（内嵌的 Nsoar 运行时有自己的缓存，
		// 见 compileEmbeddedRuntime）。
		rtExtra := runtimeSourceFiles(runtimeC)
		cachedO, hit := cacheObject(clangPath, compileArgs, runtimeC, rtExtra)
		if hit {
			progressf("  运行时目标文件命中缓存: %s\n", cachedO)
			runtimeO = cachedO
			runtimeFromCache = true
		} else {
			compileCmd := exec.Command(clangPath, withOutputPath(compileArgs, cachedO)...)
			compileCmd.Stdout = os.Stdout
			compileCmd.Stderr = os.Stderr
			if err := compileCmd.Run(); err != nil {
				return nil, withCrossHint(platform, fmt.Errorf("运行时编译失败: %v", err))
			}
			if final, ok := publishCache(cachedO); ok {
				runtimeO = final
				runtimeFromCache = true
				progressf("  运行时目标文件已缓存: %s\n", final)
			}
		}
	} else {
		fmt.Print("  警告: 未找到 runtime.c，跳过运行时编译")
	}

	// 平台桩（src/runtime/csrc/plat/<os>_<arch>.{s,c}）：睡眠、CPU 计数、线程 id、
	// 内核等待队列这些必须接触平台 ABI 的原语。与 runtime.c 同属运行时实现，
	// 单独编译成 .o 一起链接。找不到该平台的桩属正常（如尚未移植的目标）。
	var asmObjs []string
	var asmCleanup []string
	var extraCleanup []string
	if prebuilt != nil && prebuilt.platA != "" {
		asmObjs = []string{prebuilt.platA}
	} else if runtimeC != "" {
		asmSrcs := findRuntimeStubs(runtimeC, platform)
		for _, asmSrc := range asmSrcs {
			progressf("  平台桩: %s\n", asmSrc)
			asmObj := strings.TrimSuffix(asmSrc, filepath.Ext(asmSrc)) + ".o"
			asmArgs := []string{"-c", "--target=" + platform.Triple, "-o", asmObj, asmSrc}
			asmArgs = append(asmArgs, hostplat.CompileFlagsFor(unit, platform)...)
			cachedO, hit := cacheObject(clangPath, asmArgs, asmSrc, nil)
			if hit {
				asmObjs = append(asmObjs, cachedO)
				continue
			}
			asmCmd := exec.Command(clangPath, withOutputPath(asmArgs, cachedO)...)
			asmCmd.Stdout = os.Stdout
			asmCmd.Stderr = os.Stderr
			if err := asmCmd.Run(); err != nil {
				return nil, fmt.Errorf("平台桩编译失败（%s）: %v", filepath.Base(asmSrc), err)
			}
			if final, ok := publishCache(cachedO); ok {
				asmObjs = append(asmObjs, final)
			} else {
				asmObjs = append(asmObjs, asmObj)
				asmCleanup = append(asmCleanup, asmObj)
			}
		}
		// 平台桩必须**按需**取用：桩里的线程入口引用了 nsoar_worker_main，
		// 若直接把 .o 无条件塞进链接命令，任何程序（哪怕完全不用并发）都会被
		// 强制要求该符号 → 全部链接失败。打成静态归档后，链接器只从归档里
		// 抽取被真正引用的成员（与 libc 的按需抽取同理）。
		if len(asmObjs) > 0 {
			if ar := platformArchive(clangPath, asmObjs, platform); ar != "" {
				asmObjs = []string{ar}
			}
		}
	}

	phaseMark("7: 链接")
	progressln("=== 阶段 7: 链接 ===")
	exeFile := outputBase + platform.GetOutputExtension()
	// 链接也显式指定目标三元组（此前只有编译阶段传，跨架构时链接仍用宿主 ABI）。
	// 注意：跨架构链接仍需要对应 sysroot/交叉库；缺失时 clang 会给出明确错误。
	clangArgs := []string{"--target=" + platform.Triple, "-Wno-override-module", "-o", exeFile, llFile}
	// 丢弃未引用的运行时 section（与上面的 -ffunction-sections 配套）。
	// 只用于 GNU 风格链接（mingw/ELF）；MSVC 目标由 lld-link 自己管理，
	// 传 --gc-sections 会报错。NSOAR_GC_SECTIONS=0 可关闭（诊断用）。
	if !strings.Contains(platform.Triple, "msvc") && os.Getenv("NSOAR_GC_SECTIONS") != "0" {
		clangArgs = append(clangArgs, "-Wl,--gc-sections")
		// 自递归函数的布局填充段永不调用，--gc-sections 会把它回收。
		// codegen 用外部符号 + llvm.compiler.used 生成它，这里再显式
		// --undefined=<pad> 钉住；否则 fib 失去 64B 布局收益（慢 ~15%）。
		seenPad := map[string]bool{}
		for _, m := range regexp.MustCompile(`@(__nsoar_align_pad_[A-Za-z0-9_]+)`).FindAllStringSubmatch(llIR, -1) {
			if len(m) > 1 && !seenPad[m[1]] {
				seenPad[m[1]] = true
				clangArgs = append(clangArgs, "-Wl,--undefined="+m[1])
			}
		}
	}
	if extra := os.Getenv("NSOAR_CFLAGS"); extra != "" {
		clangArgs = append(clangArgs, strings.Fields(extra)...)
	}
	// 随附工具链所需的链接参数（windows-gnu/musl 用 lld；musl 走静态链接）。
	clangArgs = append(clangArgs, hostplat.LinkFlagsFor(unit, platform)...)
	if runtimeC != "" {
		clangArgs = append(clangArgs, runtimeO)
		// 平台汇编桩（线程创建/系统调用等）
		clangArgs = append(clangArgs, asmObjs...)
		if len(asmObjs) > 0 {
			// 平台桩引用的导入库（Windows：WaitOnAddress 在 synchronization，
			// 其余内核/进程/同步原语在 kernel32。按需追加，随附工具链自带）。
			clangArgs = append(clangArgs, hostplat.PlatformLinkLibs(platform)...)
		}
		// Nsoar 侧运行时实现（linkname 函数，如 nsoar_string_new）。
		// 它提供与 runtime.o 同名的 ABI 符号；C 侧对应实现已删除，因此
		// 必须链接进来（D218）。
		//
		// 优先用安装目录里的预编译运行时包（<安装根>/lib/runtime/<triple>/）；
		// 没有匹配的（交叉/调试/ASan/clang 版本不符）则编译内嵌源码（D246）。
		if prebuilt != nil {
			clangArgs = append(clangArgs, prebuilt.nsrObj)
		} else if rtObj := compileEmbeddedRuntime(clangPath, platform, sysroot, cfg); rtObj != "" {
			clangArgs = append(clangArgs, rtObj)
		}
	}
	// 优化级别：默认 -O2（clang 默认 -O0，与 Go 等优化型语言对比严重失真）；
	// --debug 时用 -O0 + -g（生成 CodeView/DWARF 调试段，行为与源码逐语句对应）；
	// --sanitize=address 时用 -O1 + -g + ASan 运行库（内存安全回归）。
	if cfg.sanitize != "" {
		clangArgs = append(clangArgs, sanitizeArgs...)
		clangArgs = append(clangArgs, "-g", "-O1")
	} else if debugInfo {
		clangArgs = append(clangArgs, "-g", "-O0")
	} else {
		clangArgs = append(clangArgs, "-O3")
		// 宿主本机构建按本机 CPU 调优（可分发产物应显式 --target 交叉编译）。
		// Rust 的 `-O` 默认 generic x86-64；要让计算/哈希类基准全面不慢于
		// 它，本机热点循环需要新指令集与正确的调度模型。NSOAR_NATIVE=0
		// 可关闭（CI/可分发构建）。
		if host := codegen.DetectHostPlatform(); host != nil &&
			host.Triple == platform.Triple && os.Getenv("NSOAR_NATIVE") != "0" {
			clangArgs = append(clangArgs, "-march=native", "-mtune=native")
		}
		// 分支目标 64B 对齐（2026-11-27）：热点循环首指令落在新的 64B 行
		// 时，Raptor Lake 上实测快 1–6%（trees 从 0.97x 到 1.03x vs Rust）。
		// 只对齐「没有 fallthrough 前驱」的块：这类块的填充 NOP 位于跳转
		// 之后、不在任何热路径上；有 fallthrough 的块（如递归改写出的
		// fib 尾循环）不在此列，由 codegen 的前置填充函数处理。
		//   NSOAR_ALIGN_BLOCKS=0 关闭。
		if strings.Contains(platform.Triple, "x86_64") && os.Getenv("NSOAR_ALIGN_BLOCKS") != "0" {
			clangArgs = append(clangArgs, "-mllvm", "-align-all-nofallthru-blocks=6")
		}
		// 与前两处一致：普通构建走 LTO，让链接器跨编译单元内联
		// （偏移函数、运行时小函数）。见 D258；跨架构目标关闭（D317）。
		if canLTO(platform, debugInfo, cfg.sanitize) {
			clangArgs = append(clangArgs, ltoFlag)
			// ThinLTO 默认只 import 较小函数（import-instr-limit=100 默认）。
			// 运行时热路径函数（arenaAllocIn/structArenaNz/handleToPtr/
			// arrayPushH）都超过该阈值 → 跨模块不内联 → 每节点付一次真实
			// 调用。实测 trees 7000 万节点因此比 Rust 慢 1.6x。
			clangArgs = append(clangArgs, "-Wl,-mllvm,-import-instr-limit=1200")
		}
		// ThinLTO 缓存（D260）：运行时两个模块（runtime.o + nsr-runtime.o）
		// 每次都是**完全相同**的输入，没有缓存时每个程序都要重新做一遍
		// ThinLTO 优化（实测 750ms，占单次构建的 88%）。启用缓存后
		// 首次 800ms、之后 150ms——单文件构建从 ~0.85s 回到 ~0.25s。
		// 只对 lld（GNU 式命令行）追加缓存参数：MSVC 目标用 lld-link，
		// 两者开关不同（`--thinlto-cache-dir` vs `/lldltocache:`），
		// 且给 msvc 目标传 GNU 形式会让 clang 报「LTO requires -fuse-ld=lld」。
		if dir := ltoCacheDir(); dir != "" && canLTO(platform, debugInfo, cfg.sanitize) && !strings.Contains(platform.Triple, "msvc") {
			clangArgs = append(clangArgs, "-Wl,--thinlto-cache-dir="+dir)
		}
	}
	// 可复现构建（2026-12-05）：lld-link 默认把链接时间写进 PE 头，
	// 并由其派生 PDB GUID/调试目录签名——同一源码两次构建字节不同
	// （实测仅 2 字节差，.text 相同）。/Brepro 让这些字段取确定性值。
	if platform.IsWindows {
		clangArgs = append(clangArgs, "-Wl,/Brepro")
	}
	// 系统 clang 在 Linux 上默认调用 GNU ld，它不认识 LTO 缓存/对齐用的
	// `-Wl,-mllvm,...`（会报 "unrecognised emulation mode: llvm"）。
	// 只要系统里有 ld.lld 就显式切过去；随附工具链本身已默认用 lld，
	// 重复传这个开关也是无害的。
	if platform.OS == "linux" || platform.OS == "freebsd" || platform.OS == "netbsd" {
		if _, err := exec.LookPath("ld.lld"); err == nil {
			clangArgs = append(clangArgs, "-fuse-ld=lld")
		}
	}
	// Windows MSVC ABI：同上。link.exe 无法消费 ThinLTO 位码对象，改用
	// lld-link（CI 的 LLVM 发行包自带）。找不到时 canLTO 已返回 false。
	if platform.IsWindows && strings.Contains(platform.Triple, "msvc") {
		if _, err := exec.LookPath("lld-link"); err == nil {
			clangArgs = append(clangArgs, "-fuse-ld=lld")
		}
	}
	clangArgs = append(clangArgs, platform.GetLinkerFlags()...)
	// extern fn 的外部符号：--link-lib <name> → -l<name>（文档 20_extern.md §4）
	for _, lib := range cfg.linkLibs {
		// Windows（MSVC ABI）没有独立的 libm/libpthread/libdl：数学函数、
		// 线程与动态库加载都在 CRT/Kernel32 里。可移植代码常写 -lm，
		// 直接透传给 lld-link 会得到 "could not open 'm.lib'"。
		if platform.OS == "windows" && (lib == "m" || lib == "pthread" || lib == "dl") {
			continue
		}
		clangArgs = append(clangArgs, "-l"+lib)
	}
	// 测试框架传入的额外目标文件（extern 用例的自定义符号）。
	// 若给的是 .c 源，这里就地编译成 .o（用同一 clang 与目标三元组），
	// 让用例目录只需放一个 .c 就能提供 C 侧的 extern 符号（函数/全局变量）。
	for _, obj := range cfg.extraObjs {
		if strings.HasSuffix(obj, ".c") {
			objO := strings.TrimSuffix(obj, ".c") + ".obj.o"
			cArgs := []string{"-c", "--target=" + platform.Triple, "-O2", "-w", "-o", objO, obj}
			if sysroot != "" {
				cArgs = append(cArgs, "--sysroot="+sysroot)
			}
			cCmd := exec.Command(clangPath, cArgs...)
			cCmd.Stdout = os.Stdout
			cCmd.Stderr = os.Stderr
			if err := cCmd.Run(); err != nil {
				return nil, fmt.Errorf("额外 C 源编译失败（%s）: %v", filepath.Base(obj), err)
			}
			clangArgs = append(clangArgs, objO)
			extraCleanup = append(extraCleanup, objO)
			progressf("  额外C源: %s\n", obj)
		} else {
			clangArgs = append(clangArgs, obj)
		}
	}

	// 编译预编译的 .ll 文件为 .o 并加入链接
	var precompiledObjs []string

	for _, preLL := range coreNIR.PrecompiledFiles {
		preO := strings.TrimSuffix(preLL, ".ll") + ".o"
		preArgs := []string{"-c", "--target=" + platform.Triple, "-O2", "-o", preO, preLL}
		preArgs = append(preArgs, hostplat.CompileFlagsFor(unit, platform)...)
		cachedO, hit := cacheObject(clangPath, preArgs, preLL, nil)
		if hit {
			clangArgs = append(clangArgs, cachedO)
			continue
		}
		preCmd := exec.Command(clangPath, withOutputPath(preArgs, cachedO)...)
		preCmd.Stdout = os.Stdout
		preCmd.Stderr = os.Stderr
		if err := preCmd.Run(); err != nil {
			fmt.Printf("  警告: 预编译文件 %s 编译失败: %v\n", filepath.Base(preLL), err)
			continue
		}
		if final, ok := publishCache(cachedO); ok {
			preO = final
		} else {
			precompiledObjs = append(precompiledObjs, preO)
		}
		clangArgs = append(clangArgs, preO)
	}

	// 链接重试：Windows 上杀软/索引器或刚退出的测试进程可能短暂持有输出
	// 文件（lld-link: failed to write output ... permission denied）。
	// 这是环境竞态而非编译错误，短暂退避后重试，最多 5 次。
	var linkErr error
	var linkOut []byte
	for attempt := 0; attempt < 5; attempt++ {
		cmd := exec.Command(clangPath, clangArgs...)
		linkOut, linkErr = cmd.CombinedOutput()
		if linkErr == nil {
			break
		}
		low := strings.ToLower(string(linkOut))
		if !strings.Contains(low, "permission denied") && !strings.Contains(low, "failed to write output") {
			break
		}
		time.Sleep(time.Duration(150*(attempt+1)) * time.Millisecond)
	}
	if len(linkOut) > 0 {
		os.Stderr.Write(linkOut)
	}
	if linkErr != nil {
		// clang 在**输入 IR 本身非法**时给出的也是非零退出码；这类失败是
		// 编译器缺陷，不应伪装成「链接失败/需要 sysroot」。
		if out := string(linkOut); strings.Contains(out, ".ll:") && strings.Contains(out, "error:") {
			return nil, fmt.Errorf("生成的 LLVM IR 无效（编译器缺陷，请报告）: %v", linkErr)
		}
		return nil, withCrossHint(platform, fmt.Errorf("链接失败: %v", linkErr))
	}

	// ASan：Windows 的动态运行库是 DLL，必须与 exe 同目录才能启动。
	// 该 DLL 自身还依赖 llvm-mingw 的 libc++/libunwind/libwinpthread，同样要一起放过去，
	// 否则 exe 启动即 0xc0000135（DLL_NOT_FOUND）。
	// 复制失败不致命（用户可用 PATH 自行解决），但要提示。
	if cfg.sanitize != "" {
		for _, src := range asanRuntimeFiles(clangPath) {
			dst := filepath.Join(filepath.Dir(exeFile), filepath.Base(src))
			if data, err := os.ReadFile(src); err == nil {
				if werr := os.WriteFile(dst, data, 0755); werr != nil {
					fmt.Printf("  警告: 无法复制 ASan 运行库到 %s: %v\n", dst, werr)
				} else {
					progressf("  ASan 运行库: %s\n", dst)
				}
			}
		}
	}

	// 清理临时文件（缓存中的目标文件保留复用；命中缓存时 runtimeO 指向缓存）
	if runtimeC != "" && !runtimeFromCache {
		os.Remove(runtimeO)
	}
	for _, asmO := range asmCleanup {
		os.Remove(asmO)
	}
	for _, eo := range extraCleanup {
		os.Remove(eo)
	}
	for _, preO := range precompiledObjs {
		os.Remove(preO)
	}

	// 如果没有指定 --log llvm，清理 .ll 文件
	if !logCfg.shouldLog("llvm") {
		os.Remove(llFile)
	}

	// 项目模式：成功构建后原子写入 nsoar.lock（--locked 时不改写）
	if projectMode && loader != nil && !cfg.locked {
		if err := loader.WriteLock(); err != nil {
			return nil, cli.Errorf(cli.ExitLock, "写入 nsoar.lock 失败: %v", err)
		}
	}

	res := &CompileResult{
		ExePath:   exeFile,
		LLFile:    llFile,
		NIRModule: coreNIR,
	}
	if analyzer != nil && cfg.recordTypes {
		res.ExprTypes = analyzer.ExprTypes()
		res.DeclFacts = analyzer.DeclFacts()
	}
	return res, nil
}

// writeNIRLog 输出 NIR 日志（只输出用户代码，不输出标准库）
func writeNIRLog(logDir, name string, module *nir.Module) {
	// 空目录名说明调用方未启用日志：直接返回，绝不在此处建目录。
	// （历史问题：无条件 MkdirAll 会在用户源码目录里留下 build-log-* 空壳。）
	if logDir == "" {
		return
	}
	os.MkdirAll(logDir, 0755)
	logFile := filepath.Join(logDir, name+".nir")

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("; NIR 模块: %s\n", module.Name))

	// 统计用户代码函数数量
	userFuncCount := 0
	for _, fn := range module.Functions {
		if !isStdlibFunc(fn.Name) {
			userFuncCount++
		}
	}
	sb.WriteString(fmt.Sprintf("; 用户函数: %d, 全局变量: %d, 字符串: %d\n\n", userFuncCount, len(module.Globals), len(module.Strings)))

	for _, fn := range module.Functions {
		// 跳过标准库函数（NSOAR_NIR_LOG_ALL=1 用于运行时/标准库调试）
		if isStdlibFunc(fn.Name) && os.Getenv("NSOAR_NIR_LOG_ALL") == "" {
			continue
		}

		sb.WriteString(fmt.Sprintf("define %s @%s(", fn.ReturnType, fn.Name))
		for i, p := range fn.Params {
			if i > 0 {
				sb.WriteString(", ")
			}
			sb.WriteString(fmt.Sprintf("%s %%%s", p.Type, p.Name))
			if p.IsReadOnly {
				sb.WriteString(" [ro]")
			}
		}
		sb.WriteString(") {\n")

		for _, block := range fn.Blocks {
			sb.WriteString(fmt.Sprintf("  bb%d:", block.ID))
			if block.Label != "" {
				sb.WriteString(fmt.Sprintf(" [%s]", block.Label))
			}
			sb.WriteString("\n")

			for _, inst := range block.Instrs {
				sb.WriteString(fmt.Sprintf("    %s\n", inst.String()))
			}
			if block.Terminator != nil {
				sb.WriteString(fmt.Sprintf("    %s\n", block.Terminator.String()))
			}
		}
		sb.WriteString("}\n\n")
	}

	os.WriteFile(logFile, []byte(sb.String()), 0644)
	progressf("  NIR 日志: %s\n", logFile)
}

// isStdlibFunc 判断是否是标准库函数
// 标准库函数名格式：包名.函数名（如 fmt.Println）
// 用户代码函数名不包含点（如 main、add）
func isStdlibFunc(name string) bool {
	// 包含点的函数名是标准库函数
	return strings.Contains(name, ".")
}

// platformArchive 把编译好的平台桩目标文件打成静态归档，供链接器按需抽取。
//
// 为什么必须归档：桩里的 `nsoar_plat_thread_entry` 无条件 `call
// nsoar_worker_main`。若把 .o 直接放进链接命令行，链接器会把它当作
// 「必须满足全部符号」的输入——即使程序完全不用并发，也会因缺少
// nsoar_worker_main 而链接失败。静态归档的语义是「只在有人引用其中符号时
// 才抽取该成员」，于是「不用并发 → 不抽取 → 不需要 worker_main」。
//
// 归档路径进缓存目录（与 runtime.o 同机制），多次构建复用。
func platformArchive(clangPath string, objs []string, p *codegen.TargetPlatform) string {
	ar := "llvm-ar"
	// macOS：/usr/bin/llvm-ar 是 xcrun shim（无 CLT 时 exit 72），而 Xcode 的
	// clang 同目录也没有 llvm-ar。系统 /usr/bin/ar 能归档 Mach-O 对象，直接用。
	if runtime.GOOS == "darwin" {
		if _, err := os.Stat("/usr/bin/ar"); err == nil {
			ar = "/usr/bin/ar"
		}
	} else {
		if sib, err := exec.LookPath("llvm-ar"); err == nil {
			ar = sib
		}
		// 优先用 clang 同目录的 llvm-ar（随附工具链）
		if dir := filepath.Dir(clangPath); dir != "" && dir != "." {
			cand := filepath.Join(dir, "llvm-ar")
			if st, err := os.Stat(cand); err == nil && !st.IsDir() {
				ar = cand
			} else if st, err := os.Stat(cand + ".exe"); err == nil && !st.IsDir() {
				ar = cand + ".exe"
			}
		}
	}
	base := os.Getenv("NSOAR_CACHE_DIR")
	if base == "" {
		if uc, err := os.UserCacheDir(); err == nil && uc != "" {
			base = filepath.Join(uc, "nsoar", "obj")
		} else {
			base = os.TempDir()
		}
	}
	if err := os.MkdirAll(base, 0o755); err != nil {
		return ""
	}
	// 归档名按「目标平台 + 成员内容」派生：不同平台/不同桩内容不得复用。
	h := sha256.New()
	h.Write([]byte("plat-archive-v1\x00"))
	h.Write([]byte(p.Triple))
	for _, o := range objs {
		if b, err := os.ReadFile(o); err == nil {
			h.Write(b)
		}
		h.Write([]byte{0})
	}
	out := filepath.Join(base, "plat-"+hex.EncodeToString(h.Sum(nil))[:16]+".a")
	if st, err := os.Stat(out); err == nil && st.Size() > 0 {
		return out
	}
	tmp := out + fmt.Sprintf(".%d.tmp", os.Getpid())
	args := append([]string{"rcs", tmp}, objs...)
	cmd := exec.Command(ar, args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		fmt.Printf("  警告: 平台桩归档失败: %v\n", err)
		os.Remove(tmp)
		return ""
	}
	if err := os.Rename(tmp, out); err != nil {
		os.Remove(tmp)
		return ""
	}
	return out
}

// findRuntimeStubs 返回 runtime.c 同目录 plat/ 下适用于目标平台的平台桩。
//
// 命名约定 `<os>_<arch>.{s,c}`（与 Go 的 GOOS_GOARCH 一致）：
//
//	plat/windows_amd64.s、plat/linux_amd64.s、plat/linux_arm64.c …
//
// **两种扩展名都支持**（D308）：桩里真正非汇编不可的只有「裸 syscall +
// 精确寄存器传参」这一小撮（futex / nanosleep / gettid）。历史上这些桩还
// 包含线程创建（Linux 的 clone 换栈、Windows 的 CreateThread 影子空间），
// 那部分已确认是**死代码**（真正的线程创建在 rt_sched.inc 的 C 侧）并删除。
// 剩下的原语用 C 完全写得了，新平台优先用 .c——成本比写汇编低一个量级。
//
// 目标三元组带 -gnu/-msvc 后缀不影响桩的选择：桩只依赖 OS+Arch 的 ABI，
// 不依赖 C 运行库实现。

// runtimeConstFns 返回「运行时偏移函数名 → 立即数」表（带进程内缓存）。
//
// 自行定位 clang 与 runtime.c，不依赖调用处的局部变量——翻译阶段早于
// 运行时编译阶段，那里拿不到 clangPath。探针只需一次性结果，
// 同一进程内复用。
var (
	runtimeConstFnsMu  sync.Mutex
	runtimeConstFnsVal map[string]int64
	runtimeConstFnsKey string
)

// runtimeConstFns 按目标平台返回「偏移函数名 → 立即数」表（进程内按平台缓存）。
//
// 必须用**与主构建相同的 clang 单元与三元组**：宿主 clang 的默认三元组
// （如 x86_64-pc-windows-msvc）与随附 mingw 工具链（x86_64-w64-windows-gnu）
// 不同，用错会直接预处理失败。因此这里走 hostplat.Select，与主流程同源。
func runtimeConstFns(targetPlatform string) map[string]int64 {
	runtimeConstFnsMu.Lock()
	defer runtimeConstFnsMu.Unlock()
	if runtimeConstFnsKey == targetPlatform && runtimeConstFnsVal != nil {
		return runtimeConstFnsVal
	}
	runtimeConstFnsKey = targetPlatform
	runtimeConstFnsVal = nil

	runtimeC := findRuntimeC()
	if runtimeC == "" {
		return nil
	}
	tc := soartc.Resolve()
	platform, err := hostplat.Select(tc, targetPlatform)
	if err != nil || platform == nil {
		return nil
	}
	unit, _ := tc.SelectFor(platform.OS, platform.Triple)
	clangPath := ""
	if unit != nil {
		clangPath = unit.Clang
	}
	if clangPath == "" {
		clangPath = tc.Clang
	}
	if clangPath == "" {
		return nil
	}
	// 探针不传 --sysroot：这里只做预处理与常量求值，不需要链接期系统库；
	// 传了反而可能因 sysroot 布局差异预处理失败（实测 mingw sysroot 下 -E 报错）。
	names := offsetProbeNames(clangPath, runtimeC, platform, "")
	runtimeConstFnsVal = offsetProbeValues(clangPath, runtimeC, platform, "", names)
	// 运行时源码里的调用名是 `__task_off_block_kind`（intrinsic 短名），
	// 探针拿到的是 C 侧的 `nsoar_task_off_block_kind`。两种形式都登记：
	// 翻译器按源码里写的标识符查表，所以必须用短名。
	if len(runtimeConstFnsVal) > 0 {
		expanded := make(map[string]int64, len(runtimeConstFnsVal)*2)
		for k, v := range runtimeConstFnsVal {
			expanded[k] = v
			// nsoar_task_off_x → __task_off_x；nsoar_frame_size_off → __frame_size_off
			if strings.HasPrefix(k, "nsoar_") {
				short := "__" + strings.TrimPrefix(k, "nsoar_")
				expanded[short] = v
			}
		}
		runtimeConstFnsVal = expanded
	}
	if os.Getenv("NSOAR_VERBOSE") != "" {
		progressf("  偏移探针: %d 个名字 → %d 个常量\n", len(names), len(runtimeConstFnsVal))
	}
	return runtimeConstFnsVal
}

// ============================================================================
// 运行时结构体偏移的编译期常量表
//
// 为什么需要：Nsoar 侧运行时用 `intrinsic fn __task_off_block_kind() : int`
// 之类的声明读取任务/作用域对象的字段偏移。这些偏移**全是编译期常量**
// （offsetof 的结果），但若当作普通函数调用，每次字段访问都是一次真实
// 调用——热路径上每个任务几十次。
//
// 发布构建有 ThinLTO，跨单元常量传播会把它们折成立即数；但 debug / ASan /
// 跨架构构建禁用 LTO（见 canLTO），那时调用真实存在（实测 debug 构建
// 有 604 处 call）。
//
// 这里在构建期跑一次探针：让 clang 编译一个只含 offsetof 的小文件，
// 从汇编里读出立即数，注入翻译器的常量表（WithConstFns）。
// 于是**任何构建配置**下偏移都是立即数，与 LTO 无关。
//
// 缓存：探针输出只依赖 runtime.c 及其 include 的内容 + clang 身份 +
// 目标三元组，与主构建的缓存键同源，命中即复用。
// ============================================================================

// offsetProbeNames 需要折成常量的偏移函数名（与 rt_sched.inc 的
// NSOAR_TASK_OFF / NSOAR_SCOPE_OFF / NSOAR_TIMER_OFF 及若干单例一致）。
// 从 runtime.c 的预处理输出里自动发现，避免手工维护两份清单。
func offsetProbeNames(clangPath, runtimeC string, platform *codegen.TargetPlatform, sysroot string) []string {
	args := []string{"-E", "--target=" + platform.Triple, "-w", runtimeC}
	if sysroot != "" {
		args = append(args, "--sysroot="+sysroot)
	}
	out, err := exec.Command(clangPath, args...).Output()
	if err != nil {
		if os.Getenv("NSOAR_VERBOSE") != "" {
			progressf("  偏移探针 -E 失败: %v（args=%v）\n", err, args)
		}
		return nil
	}
	// 宏展开后每个偏移函数形如：
	//   long long nsoar_task_off_block_kind(void) { return (long long)offsetof(NsoarTask, block_kind); }
	// 只要函数声明形式（`long long nsoar_task_off_x(void)`），
	// 避免把调用点/注释里的名字也算进来。
	// 覆盖全部「编译期常量」类导出：字段偏移、sizeof、以及各种 *_ptr 地址常量。
	// 共同特征：无参、返回 long long、结果只依赖 C 结构体布局或静态地址。
	re := regexp.MustCompile(`long long (nsoar_[A-Za-z0-9_]*(?:_off_[A-Za-z0-9_]+|_sizeof|_ptr|_max))\s*\(\s*void\s*\)`)
	seen := map[string]bool{}
	var names []string
	for _, m := range re.FindAllStringSubmatch(string(out), -1) {
		n := m[1]
		if !seen[n] {
			seen[n] = true
			names = append(names, n)
		}
	}
	sort.Strings(names)
	return names
}

// offsetProbeValues 编译探针并解析出「偏移函数名 → 立即数」。
// 探针只对每个名字生成一个 `long long probe(void){return <常量>;}`，
// clang -O0 会直接生成 `movl $N, %eax; retq`，正则取 N 即可。
// offsetProbeCachePath 返回偏移探针结果的缓存文件路径。
//
// 探针每次都要把整份 runtime.c 交给 clang -O2 -S 编译；整套 conformance
// 用例串行/并行跑下来等于重复编译同样多次同一份运行时源码（实测是测试
// 启动阶段的主要 CPU 来源，32 核并发时会造成明显的系统负载）。偏移常量
// 只由运行时源码 + clang + 目标三元组/sysroot + 探针名单决定，可以安全缓存。
func offsetProbeCachePath(clangPath, runtimeC string, platform *codegen.TargetPlatform, sysroot string, names []string) string {
	h := sha256.New()
	h.Write([]byte("offprobe-v1\x00"))
	h.Write([]byte(clangIdentity(clangPath)))
	h.Write([]byte{0})
	h.Write([]byte(platform.Triple))
	h.Write([]byte{0})
	h.Write([]byte(sysroot))
	h.Write([]byte{0})
	// 运行时源码 + 同目录所有 .c/.inc/.h（include 的头文件分散在这些文件里）
	dir := filepath.Dir(runtimeC)
	if entries, err := os.ReadDir(dir); err == nil {
		var files []string
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			n := e.Name()
			if strings.HasSuffix(n, ".c") || strings.HasSuffix(n, ".inc") || strings.HasSuffix(n, ".h") {
				files = append(files, n)
			}
		}
		sort.Strings(files)
		for _, n := range files {
			b, err := os.ReadFile(filepath.Join(dir, n))
			if err != nil {
				continue
			}
			h.Write([]byte(n))
			h.Write([]byte{0})
			h.Write(b)
			h.Write([]byte{0})
		}
	} else {
		return ""
	}
	sortedNames := append([]string(nil), names...)
	sort.Strings(sortedNames)
	for _, n := range sortedNames {
		h.Write([]byte(n))
		h.Write([]byte{0})
	}
	key := hex.EncodeToString(h.Sum(nil))[:16]
	base := os.Getenv("NSOAR_CACHE_DIR")
	if base == "" {
		uc, err := os.UserCacheDir()
		if err != nil || uc == "" {
			uc = os.TempDir()
		}
		base = filepath.Join(uc, "nsoar", "obj")
	}
	if err := os.MkdirAll(base, 0o755); err != nil {
		return ""
	}
	return filepath.Join(base, "offprobe-"+key+".txt")
}

func readOffsetProbeCache(path string) map[string]int64 {
	if path == "" {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	vals := make(map[string]int64)
	for _, ln := range strings.Split(string(data), "\n") {
		ln = strings.TrimSpace(ln)
		if ln == "" {
			continue
		}
		parts := strings.SplitN(ln, "\t", 2)
		if len(parts) != 2 {
			continue
		}
		if v, err := strconv.ParseInt(parts[1], 10, 64); err == nil {
			vals[parts[0]] = v
		}
	}
	if len(vals) == 0 {
		return nil
	}
	return vals
}

func writeOffsetProbeCache(path string, names []string, vals map[string]int64) {
	if path == "" || len(vals) == 0 {
		return
	}
	var sb strings.Builder
	for _, n := range names {
		if v, ok := vals[n]; ok {
			fmt.Fprintf(&sb, "%s\t%d\n", n, v)
		}
	}
	tmp := path + ".tmp" + strconv.Itoa(os.Getpid())
	if err := os.WriteFile(tmp, []byte(sb.String()), 0o644); err != nil {
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
	}
}

func offsetProbeValues(clangPath, runtimeC string, platform *codegen.TargetPlatform, sysroot string, names []string) map[string]int64 {
	if len(names) == 0 {
		return nil
	}
	cachePath := offsetProbeCachePath(clangPath, runtimeC, platform, sysroot, names)
	if vals := readOffsetProbeCache(cachePath); vals != nil {
		return vals
	}
	dir, err := os.MkdirTemp("", "nsoar-offprobe-*")
	if err != nil {
		return nil
	}
	defer os.RemoveAll(dir)

	var src strings.Builder
	// 包含 runtime.c 本体：偏移常量与结构体定义必须来自同一份源码。
	// 用绝对路径 include，避免依赖 cwd。
	src.WriteString("#include \"" + filepath.ToSlash(runtimeC) + "\"\n")
	for _, n := range names {
		src.WriteString("long long probe_" + n + "(void) { return (long long)" + n + "(); }\n")
	}
	cPath := filepath.Join(dir, "probe.c")
	if err := os.WriteFile(cPath, []byte(src.String()), 0o644); err != nil {
		return nil
	}
	sPath := filepath.Join(dir, "probe.s")
	// -O2 是必需的：-O0 下探针函数不会被内联展开成立即数，
	// 会生成 `callq nsoar_task_off_x`，解析不出常量。
	args := []string{"-S", "--target=" + platform.Triple, "-O2", "-w", "-o", sPath, cPath}
	if sysroot != "" {
		args = append(args, "--sysroot="+sysroot)
	}
	if out, err := exec.Command(clangPath, args...).CombinedOutput(); err != nil {
		progressf("  偏移探针编译失败（退回运行时调用）: %v\n", err)
		_ = out
		return nil
	}
	asm, err := os.ReadFile(sPath)
	if err != nil {
		progressf("  偏移探针读汇编失败（退回运行时调用）: %v\n", err)
		return nil
	}
	// 每个 probe_<name> 标签后的第一条结果指令给出返回值：
	//   偏移 0   → `xorl %eax, %eax`（没有立即数！必须显式识别，否则漏掉）
	//   偏移 N   → `movl $N, %eax`
	// 漏掉 0 会让该偏移退回「运行时调用」，而 offsetof 为 0 的字段恰好是
	// 结构体首字段（next），错误值会静默破坏整条链表。
	labelRe := regexp.MustCompile(`(?m)^probe_(nsoar_[a-z0-9_]+):`)
	immRe := regexp.MustCompile(`\$(0x[0-9a-fA-F]+|-?[0-9]+), %[er]ax`)
	zeroRe := regexp.MustCompile(`(?i)^\s*xorl\s+%eax,\s*%eax`)
	lines := strings.Split(string(asm), "\n")
	vals := make(map[string]int64, len(names))
	cur := ""
	for _, ln := range lines {
		if m := labelRe.FindStringSubmatch(ln); m != nil {
			cur = m[1]
			continue
		}
		if cur == "" {
			continue
		}
		if zeroRe.MatchString(ln) {
			vals[cur] = 0
			cur = ""
			continue
		}
		if m := immRe.FindStringSubmatch(ln); m != nil {
			if v, err := strconv.ParseInt(m[1], 0, 64); err == nil {
				vals[cur] = v
			}
			cur = ""
		}
	}
	if len(vals) == 0 {
		return nil
	}
	writeOffsetProbeCache(cachePath, names, vals)
	return vals
}

func findRuntimeStubs(runtimeC string, platform *codegen.TargetPlatform) []string {
	dir := filepath.Join(filepath.Dir(runtimeC), "plat")
	osName := platform.OS
	// Platform.OS 对 macOS 是 "darwin"，而平台桩文件按 "macos_*.c" 命名；
	// 不映射会退回 posix_common.c（全局 mutex + pthread condvar），
	// 既慢（每次 park 5ms 轮询）又没用上 `__ulock_wait` 快速路径。
	if osName == "darwin" {
		osName = "macos"
	}
	arch := platform.Arch
	switch arch {
	case "x86_64":
		arch = "amd64"
	case "aarch64":
		arch = "arm64"
	}
	base := filepath.Join(dir, osName+"_"+arch)
	var out []string
	for _, ext := range []string{".s", ".c"} {
		if st, err := os.Stat(base + ext); err == nil && !st.IsDir() {
			out = append(out, base+ext)
		}
	}
	if len(out) > 0 {
		return out
	}
	// 通用桩（D316）：没有专门实现的平台退回 POSIX 实现。
	// 顺序：
	//   1. linux_<arch>.c（Linux 各架构共用 futex，架构差异只在系统调用号，
	//      由内联汇编处理）——但 futex 号因架构而异，所以不通用；
	//   2. posix_common.c（pthread 条件变量，任何 POSIX 平台都能编）。
	// 通用桩保证「能编译、语义正确」；各平台的原生快速路径是后续独立步骤。
	generic := []string{"posix_common.c", "posix_common.s"}
	if osName == "linux" {
		// Linux 系优先用 linux_amd64.c 的通用结构（futex），但系统调用号
		// 按架构不同——只有 amd64/arm64/arm 有专门文件，其余退回 POSIX。
		generic = append([]string{"linux_generic.c"}, generic...)
	}
	for _, g := range generic {
		p := filepath.Join(dir, g)
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			out = append(out, p)
			break
		}
	}
	return out
}

// runtimeSourceFiles 返回 runtime.c 及其同目录下被 unity build 包含的 .inc 文件
// （运行时拆分为 rt_*.inc 后，只哈希 runtime.c 会漏掉实际正文的改动）。
func runtimeSourceFiles(runtimeC string) []string {
	dir := filepath.Dir(runtimeC)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var files []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if strings.HasSuffix(name, ".inc") || strings.HasSuffix(name, ".h") {
			files = append(files, filepath.Join(dir, name))
		}
	}
	sort.Strings(files)
	return files
}

// ltoCacheDir 返回 ThinLTO 缓存目录（D260）。
//
// 为什么需要：运行时被拆成两个编译单元（C 侧 runtime.o + Nsoar 侧
// nsr-runtime.o），内容对任何程序都相同。没有缓存时，每次构建都要对这两个
// 模块重跑一遍 ThinLTO 优化 —— 实测 750ms，占单文件构建 0.85s 的 88%。
// lld 的 ThinLTO 缓存按「模块内容 + 优化选项」哈希，命中后跳过优化。
//
// 放在与目标文件缓存同一目录下，随 NSOAR_CACHE_DIR 一起可重定向。
func ltoCacheDir() string {
	base := os.Getenv("NSOAR_CACHE_DIR")
	if base == "" {
		if uc, err := os.UserCacheDir(); err == nil && uc != "" {
			base = filepath.Join(uc, "nsoar", "obj")
		} else {
			base = os.TempDir()
		}
	}
	dir := filepath.Join(base, "lto")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return ""
	}
	return dir
}

// clangIdentity 用 clang 可执行文件的大小+修改时间标识其身份（避免调用 --version 的开销）
func clangIdentity(clangPath string) string {
	p, err := exec.LookPath(clangPath)
	if err != nil {
		return clangPath
	}
	st, err := os.Stat(p)
	if err != nil {
		return p
	}
	return fmt.Sprintf("%s|%d|%d", p, st.Size(), st.ModTime().UnixNano())
}

// cacheObject 返回（缓存中的目标文件路径, 是否命中）。
// 键 = clang 身份 + 全部编译参数 + 源文件内容（+ 附带的 .inc 源）。
// 命中则调用方直接链接它；未命中则调用方自行编译到 args 里的 -o 路径，
// 然后把产物 Rename 到返回的缓存路径（先写临时再改名，避免并发构建互相踩）。
func cacheObject(clangPath string, args []string, srcPath string, extraSrcs []string) (string, bool) {
	h := sha256.New()
	h.Write([]byte("v2\x00"))
	h.Write([]byte(clangIdentity(clangPath)))
	/* 键里**剔除 -o 目标路径**：它由「被构建的源文件路径」派生（<src>_runtime.o），
	 * 与产物内容无关。带上它会让每个程序各存一份运行时目标文件
	 * （95 个测试 → 95 份），跨程序完全无法复用。 */
	for i := 0; i < len(args); i++ {
		if args[i] == "-o" {
			i++
			continue
		}
		h.Write([]byte(args[i]))
		h.Write([]byte{0})
	}
	/* 源文件只以**内容**参与哈希（不含路径）：内容相同的文件可共享同一目标文件 */
	writeFileDigest := func(p string) {
		b, err := os.ReadFile(p)
		if err != nil {
			h.Write([]byte("MISSING"))
			h.Write([]byte{0})
			return
		}
		h.Write(b)
		h.Write([]byte{0})
	}
	writeFileDigest(srcPath)
	for _, p := range extraSrcs {
		writeFileDigest(p)
	}
	key := hex.EncodeToString(h.Sum(nil))[:16]

	base := os.Getenv("NSOAR_CACHE_DIR")
	if base == "" {
		uc, err := os.UserCacheDir()
		if err != nil || uc == "" {
			uc = os.TempDir()
		}
		base = filepath.Join(uc, "nsoar", "obj")
	}
	if err := os.MkdirAll(base, 0o755); err != nil {
		return "", false
	}
	name := strings.TrimSuffix(filepath.Base(srcPath), filepath.Ext(srcPath)) + "-" + key + ".o"
	dst := filepath.Join(base, name)
	if st, err := os.Stat(dst); err == nil && st.Size() > 0 {
		return dst, true
	}
	// 未命中：返回**缓存目录内**的临时名（同盘，编译完可直接 Rename 收尾；
	// 若先编到项目盘再跨盘 Rename，Windows 上会直接失败——踩过）。
	return dst + ".tmp" + fmt.Sprint(os.Getpid()), false
}

// withOutputPath 把 cc 参数里的 -o 目标改写为 out（未命中缓存时就地编到缓存目录）
func withOutputPath(args []string, out string) []string {
	if out == "" {
		return args
	}
	res := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		if args[i] == "-o" && i+1 < len(args) {
			res = append(res, "-o", out)
			i++
			continue
		}
		res = append(res, args[i])
	}
	return res
}

// publishCache 把编好的临时目标文件改名为最终缓存名；返回（最终路径, 是否成功）。
// 并发构建下若他人已先落盘，直接采用既有产物（Rename 失败即视为这种情况）。
func publishCache(tmp string) (string, bool) {
	if tmp == "" {
		return "", false
	}
	final := tmp
	if i := strings.LastIndex(tmp, ".tmp"); i > 0 {
		final = tmp[:i]
	}
	if st, err := os.Stat(tmp); err == nil && st.Size() > 0 {
		if err := os.Rename(tmp, final); err == nil {
			return final, true
		}
		os.Remove(tmp)
	}
	if st, err := os.Stat(final); err == nil && st.Size() > 0 {
		return final, true
	}
	return "", false
}

// sanitizeCompileFlags 把 --sanitize 值翻译为 clang 参数（编译与链接共用）。
// 目前只支持 "address"（也接受 "asan"）。
func sanitizeCompileFlags(sanitize string) []string {
	switch sanitize {
	case "", "none", "off":
		return nil
	case "address", "asan":
		return []string{"-fsanitize=address"}
	default:
		return []string{"-fsanitize=" + sanitize}
	}
}

// asanRuntimeFiles 返回 ASan 运行所需的全部 Windows DLL（ASan 本体 + 其依赖的
// llvm-mingw C++ 运行时）。它们必须与 exe 同目录，否则启动即 DLL_NOT_FOUND。
// 非 Windows 目标/找不到时返回空切片。
func asanRuntimeFiles(clangPath string) []string {
	names := []string{
		"libclang_rt.asan_dynamic-x86_64.dll",
		"libc++.dll",
		"libunwind.dll",
		"libwinpthread-1.dll",
	}
	tc := soartc.Resolve()
	var dirs []string
	if tc != nil && tc.Root != "" {
		dirs = append(dirs,
			filepath.Join(tc.Root, "x86_64-w64-mingw32", "bin"),
			filepath.Join(tc.Root, "bin"),
		)
	}
	if clangPath != "" {
		clangDir := filepath.Dir(clangPath)
		dirs = append(dirs,
			clangDir,
			filepath.Join(clangDir, "..", "x86_64-w64-mingw32", "bin"),
		)
	}
	seen := map[string]bool{}
	var out []string
	for _, name := range names {
		for _, d := range dirs {
			p := filepath.Join(d, name)
			if seen[name] {
				break
			}
			if st, err := os.Stat(p); err == nil && st.Size() > 0 {
				seen[name] = true
				out = append(out, p)
			}
		}
	}
	return out
}

// findRuntimeC 查找 C 运行时源码 runtime.c 的路径。
//
// 运行时是**编译器的实现细节**（`nsoar build` 读取它、用 clang 编成 .o 再链进
// 用户程序）：源码在 `src/runtime/csrc/`，经 go:embed 内嵌进编译器，首次需要
// 时按内容哈希落到用户缓存目录；发布包与安装目录里没有运行时源码。
func findRuntimeC() string {
	// 1. 环境变量（调试/替换运行时源码用）
	if env := os.Getenv("NSOAR_RUNTIME"); env != "" {
		candidate := filepath.Join(env, "runtime.c")
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}

	// 2. 内嵌的 C 运行时源码（编译器自包含）：按内容哈希落到用户缓存目录。
	//    发布包不再携带 lib/runtime/，安装目录里也就没有运行时源码。
	if p := embeddedRuntimeC(); p != "" {
		return p
	}

	// 3. 兜底：源码树或旧安装布局里的 runtime.c。
	if exePath, err := os.Executable(); err == nil {
		exeDir := filepath.Dir(exePath)
		cands := []string{
			filepath.Join(exeDir, "runtime", "runtime.c"), // <根>/bin/../runtime
			filepath.Join(exeDir, "..", "src", "runtime", "csrc", "data", "runtime.c"),
			filepath.Join(exeDir, "src", "runtime", "csrc", "data", "runtime.c"),
			filepath.Join(exeDir, "..", "..", "src", "runtime", "csrc", "data", "runtime.c"),
			filepath.Join(exeDir, "..", "runtime", "runtime.c"),
			filepath.Join(exeDir, "..", "lib", "runtime", "runtime.c"),
		}
		for _, c := range cands {
			if _, err := os.Stat(c); err == nil {
				return c
			}
		}
	}

	// 4. 相对于当前工作目录（向上查找）
	if cwd, err := os.Getwd(); err == nil {
		dir := cwd
		for i := 0; i < 6; i++ {
			cands := []string{
				filepath.Join(dir, "src", "runtime", "csrc", "data", "runtime.c"),
				filepath.Join(dir, "runtime", "runtime.c"),
			}
			for _, c := range cands {
				if _, err := os.Stat(c); err == nil {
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

// embeddedRuntimeC 把内嵌的 C 运行时源码落到用户缓存目录，返回 runtime.c 路径。
func embeddedRuntimeC() string {
	base := os.Getenv("NSOAR_CACHE_DIR")
	if base == "" {
		if uc, err := os.UserCacheDir(); err == nil && uc != "" {
			base = filepath.Join(uc, "nsoar", "obj")
		} else {
			base = os.TempDir()
		}
	}
	rc, err := runtimec.Materialize(base)
	if err != nil || rc == "" {
		return ""
	}
	return rc
}

// writeTokenLog 输出 Token 日志
func writeTokenLog(logDir string, tokens []lexer.Token) {
	if logDir == "" {
		return
	}
	logFile := filepath.Join(logDir, "tokens.log")

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("; Token 列表: %d 个\n\n", len(tokens)))

	for i, tok := range tokens {
		sb.WriteString(fmt.Sprintf("%3d: Type=%-15s Literal=%-20s Pos=%s\n",
			i, tokenTypeName(tok.Type), quoteString(tok.Literal), tok.Pos.String()))
	}

	os.WriteFile(logFile, []byte(sb.String()), 0644)
	progressf("  Token 日志: %s\n", logFile)
}

// writeASTLog 输出 AST 日志
func writeASTLog(logDir string, program *parser.Program) {
	if logDir == "" {
		return
	}
	logFile := filepath.Join(logDir, "ast.log")

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("; AST 结构\n"))
	sb.WriteString(fmt.Sprintf("; 包名: %s\n", program.PackageName))
	sb.WriteString(fmt.Sprintf("; 导入: %d 个\n", len(program.Imports)))
	sb.WriteString(fmt.Sprintf("; 语句: %d 条\n\n", len(program.Stmts)))

	// 输出导入
	for _, imp := range program.Imports {
		if imp.Alias != nil {
			sb.WriteString(fmt.Sprintf("impt %s \"%s\"\n", imp.Alias.Value, imp.Path))
		} else {
			sb.WriteString(fmt.Sprintf("impt \"%s\"\n", imp.Path))
		}
	}

	if len(program.Imports) > 0 {
		sb.WriteString("\n")
	}

	// 输出语句摘要
	for i, stmt := range program.Stmts {
		sb.WriteString(fmt.Sprintf("[%d] %T\n", i, stmt))
	}

	os.WriteFile(logFile, []byte(sb.String()), 0644)
	progressf("  AST 日志: %s\n", logFile)
}

// writeSemanticLog 输出语义分析日志
// syncElidedViewMarkers 把 S6-3b 零拷贝重写过的绑定标记同步成视图语义。
//
// 重写后该绑定直接引用宿主存储（不再深拷贝、也不释放）；语义标记若仍按
// 「拥有型副本」保留 NeedDrop，就会与生成代码矛盾——S7-1 会把这种矛盾
// 报成泄漏（实测 array/50 的 `val p := zs[0]`）。
func syncElidedViewMarkers(mm *semantic.MemoryMarkers, views []niropt.ElidedView) {
	if mm == nil || len(views) == 0 {
		return
	}
	byVar := make(map[string][]string, len(views))
	for _, v := range views {
		byVar[v.Var] = append(byVar[v.Var], v.Func)
	}
	for _, m := range mm.All() {
		if m == nil || m.VarName == "" {
			continue
		}
		funcs := byVar[m.VarName]
		if len(funcs) == 0 {
			continue
		}
		matched := false
		for _, f := range funcs {
			if m.FuncName == f || strings.HasSuffix(f, "."+m.FuncName) {
				matched = true
				break
			}
		}
		if !matched {
			continue
		}
		m.NeedDrop = false
		m.Ownership = semantic.OwnAsBorrow
		m.OwnershipSet = true
		m.LocalAlloc = false
		m.DropperFn = ""
	}
}

func writeSemanticLog(logDir string, markers *semantic.MemoryMarkers) {
	if logDir == "" {
		return
	}
	logFile := filepath.Join(logDir, "semantic.log")

	var sb strings.Builder
	sb.WriteString("; 语义分析结果\n")
	sb.WriteString(fmt.Sprintf("; 内存标记: %d 个节点\n\n", markers.Count()))

	for id, marker := range markers.All() {
		sb.WriteString(fmt.Sprintf("NodeID=%d", id))
		if marker.VarName != "" {
			sb.WriteString(fmt.Sprintf(" VarName=%s", marker.VarName))
		}
		if marker.FuncName != "" {
			sb.WriteString(fmt.Sprintf(" Fn=%s", marker.FuncName))
		}
		if marker.DropKind != "" {
			sb.WriteString(fmt.Sprintf(" Kind=%s", marker.DropKind))
		}
		if marker.NeedAlloc {
			if marker.OwnershipSet {
				sb.WriteString(fmt.Sprintf(" Own=%s", marker.Ownership))
			} else {
				sb.WriteString(" Own=unset")
			}
		}
		if marker.NeedDrop {
			sb.WriteString(fmt.Sprintf(" Drop=%s", marker.DropPos.String()))
			sb.WriteString(fmt.Sprintf(" Reason=%d", marker.DropReason))
		}
		if marker.Captured {
			sb.WriteString(" Captured=1")
		}
		if marker.IsMoved {
			sb.WriteString(fmt.Sprintf(" Moved=%s", marker.MovePos.String()))
		}
		if marker.IsBorrowed {
			sb.WriteString(fmt.Sprintf(" Borrow=%s", borrowKindName(marker.BorrowKind)))
		}
		// 副本省略/借用视图决策（翻译器按这两个标志决定是否物化副本）。
		if marker.BorrowView {
			sb.WriteString(" View=1")
		}
		if marker.ValueNoClone {
			sb.WriteString(" NoClone=1")
		}
		if marker.InCalleeRegion() {
			sb.WriteString(" CalleeRegion=1")
		}
		if marker.ClosureNodeID != core.InvalidNodeID && marker.ClosureNodeID != 0 {
			sb.WriteString(fmt.Sprintf(" Closure=%d", marker.ClosureNodeID))
		}
		sb.WriteString("\n")
	}

	os.WriteFile(logFile, []byte(sb.String()), 0644)
	progressf("  语义分析日志: %s\n", logFile)
}

// tokenTypeName 返回 Token 类型名称
func tokenTypeName(t lexer.TokenType) string {
	return lexer.TokenTypeName(t)
}

// quoteString 给字符串加引号
func quoteString(s string) string {
	if s == "" {
		return "\"\""
	}
	return fmt.Sprintf("\"%s\"", s)
}

// borrowKindName 返回借用类型名称
func borrowKindName(kind semantic.BorrowKind) string {
	switch kind {
	case semantic.BorrowNone:
		return "none"
	case semantic.BorrowImmutable:
		return "immutable"
	case semantic.BorrowMutable:
		return "mutable"
	default:
		return "unknown"
	}
}

// 阶段耗时诊断（NSOAR_PHASE_TIMING=1）
var ltoFlag = "-flto=thin" // thin LTO：比 full LTO 快得多，收益几乎相同（D258）

// canLTO 统一判断本次构建能否启用 ThinLTO（D317）。
// 三条互斥理由：调试/ASan 构建需要逐语句对应；跨架构目标的 LTO 后端
// 跑在宿主上（见 hostplat.SupportsLTO）。
func canLTO(p *codegen.TargetPlatform, debugInfo bool, sanitize string) bool {
	if os.Getenv("NSOAR_NO_LTO") != "" {
		// 关闭 LTO（CI 一致性/快速门禁、排障）。语义不变，仅链接期优化。
		return false
	}
	if debugInfo || sanitize != "" {
		return false
	}
	// Windows MSVC ABI：系统 clang 默认调用 link.exe，它读不了 ThinLTO
	// 位码对象（LNK1107）。只有存在 lld-link 时才启用 LTO（调用点同时
	// 会加 -fuse-ld=lld）。
	if p.IsWindows && strings.Contains(p.Triple, "msvc") {
		if _, err := exec.LookPath("lld-link"); err != nil {
			return false
		}
	}
	return hostplat.SupportsLTO(p)
}

var phaseT0 = time.Now()
var phaseLast = time.Now()
var phaseMarked bool

func phaseMark(name string) {
	if os.Getenv("NSOAR_PHASE_TIMING") == "" {
		return
	}
	now := time.Now()
	if !phaseMarked {
		fmt.Fprintln(os.Stderr, "[timing] start")
		phaseMarked = true
	}
	fmt.Fprintf(os.Stderr, "[timing] %-24s %6.1fms\n", name, float64(now.Sub(phaseLast).Microseconds())/1000.0)
	phaseLast = now
}

// ============================================================================
// 内嵌运行时（D246）
//
// 用 Nsoar 写的运行时源码通过 go:embed 打包进编译器（package nsr）。
// 首次需要时编译成目标文件，产物按**内容哈希**缓存；之后直接命中。
// 与 Go 的 runtime 做法一致（源码随工具链、按需编译并缓存）。
//
// 这样 nsoar.exe 自包含：不依赖安装目录里的 libruntime.a，也不会出现
// 「exe 与运行时版本不一致」。运行时的任何改动都会改变缓存键。
// ============================================================================

var (
	// 按「内容哈希」缓存的已编译运行时目标文件（同一进程内可含多个
	// sanitize/调试变体 —— 用 sync.Once 会错误地固化首次结果）。
	embeddedRuntimeMu     sync.Mutex
	embeddedRuntimeByKey  = map[string]string{}
	embeddedRuntimeTmpSeq uint64
)

// applyRegionDirectBackend 按构建配置改写运行时里的 MAL §3.7.1 后端常量。
//
// 「换后端 = 换编译参数，语义不变」——源码里只有一个 `val regionDirect := ...`，
// 这里把它替换成目标取值。与 C 的 `#ifdef` / Go 的 build tag 同构：
// 不需要维护两份运行时源码，也不可能出现「两份实现走样」。
func applyRegionDirectBackend(src []byte, direct bool) []byte {
	const guarded = "val regionDirect := false"
	const fast = "val regionDirect := true"
	from, to := guarded, fast
	if !direct {
		from, to = fast, guarded
	}
	if bytes.Contains(src, []byte(from)) {
		return bytes.Replace(src, []byte(from), []byte(to), 1)
	}
	// 已经是目标形态（或常量被改名）：原样返回，不制造半个替换。
	if bytes.Contains(src, []byte(to)) {
		return src
	}
	return src
}

// compileEmbeddedRuntime 返回内嵌运行时的目标文件路径（失败返回 ""）。
//
// 缓存策略：键 = 全部内嵌源码内容 + 目标平台 + 优化/消毒参数 + clang 身份。
// 命中直接复用；未命中则编译到缓存目录后原子改名。
func compileEmbeddedRuntime(clangPath string, platform *codegen.TargetPlatform, sysroot string, cfg compileConfig) string {
	srcs := nsr.Sources()
	if len(srcs) == 0 {
		fmt.Print("  警告: 编译器未内嵌运行时源码")
		return ""
	}

	// 缓存键：源码内容 + 平台 + 编译参数 + clang 身份
	h := sha256.New()
	h.Write([]byte("nsoar-runtime-v1\x00"))
	// 编译器自身身份必须进缓存键：运行时源码不变、但代码生成改变时，
	// 旧缓存目标文件会掩盖新编译器对运行时内核的误编译（实测 S4 的隐式
	// fn mark 让 nsoar_region_mark 自递归，因缓存未失效而长期未发现）。
	// 用可执行文件的大小+修改时间作为身份——每次重建编译器都会改变。
	if exe, err := os.Executable(); err == nil {
		if st, err := os.Stat(exe); err == nil {
			fmt.Fprintf(h, "compiler:%d:%d\x00", st.Size(), st.ModTime().UnixNano())
		}
	}
	// LTO 会改变产物的内联结果，必须进缓存键：否则旧的 -O2 目标文件
	// 会被复用，LTO 收益静默消失（D258）。跨架构目标关闭 LTO（D317），
	// 键里必须同步体现——否则会复用到之前用 LTO 编出的位码对象。
	if canLTO(platform, cfg.debugInfo, cfg.sanitize) {
		h.Write([]byte(ltoFlag + "\x00"))
	} else {
		h.Write([]byte("no-lto\x00"))
	}
	h.Write([]byte(platform.Triple))
	h.Write([]byte(clangIdentity(clangPath)))
	if cfg.sanitize != "" {
		h.Write([]byte("san:" + cfg.sanitize))
	}
	if cfg.debugInfo {
		h.Write([]byte("debug"))
	}
	// MAL §3.7.1 后端配置进缓存键：换后端必须重编运行时，否则旧的
	// 目标文件（另一种 deref 实现）会被复用，「换后端 = 换编译参数」失效。
	if cfg.regionDirect {
		h.Write([]byte("region-direct\x00"))
	} else {
		h.Write([]byte("region-guarded\x00"))
	}
	// 表示层开关（D377/D378）：运行时对象是用同一组开关翻译的，必须进键。
	// 否则先普通构建、再 `NSOAR_VALUE_INLINE=0` 构建会复用手柄/内联布局的
	// 旧运行时对象，用户代码与运行时的结构体表示不一致。
	if os.Getenv("NSOAR_STRUCT_HANDLES") == "0" {
		h.Write([]byte("no-struct-handles\x00"))
	} else {
		h.Write([]byte("struct-handles\x00"))
	}
	if os.Getenv("NSOAR_VALUE_INLINE") == "0" {
		h.Write([]byte("no-value-inline\x00"))
	} else {
		h.Write([]byte("value-inline\x00"))
	}
	if cfg.cellParamOff {
		h.Write([]byte("no-cell-param\x00"))
	}
	// 外部 CFLAGS 进缓存键：iOS 的 -femulated-tls、arm64 的 --rtlib 等
	// 会改变运行时目标文件，不包含会让上一次构建的 .o 被误复用。
	if extra := os.Getenv("NSOAR_CFLAGS"); extra != "" {
		h.Write([]byte("cflags:" + extra + "\x00"))
	}
	// C 运行时布局（runtime.c / rt_*.inc）通过 offsetof 探针注入翻译成
	// 立即数；只改 C 布局而不动 .nsr 时，运行时对象必须重建，否则旧偏移
	// 与新的 C 结构体错位（静默内存损坏）。
	if runtimeC := findRuntimeC(); runtimeC != "" {
		root := filepath.Dir(runtimeC)
		var layoutFiles []string
		filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			switch strings.ToLower(filepath.Ext(path)) {
			case ".c", ".h", ".inc":
				layoutFiles = append(layoutFiles, path)
			}
			return nil
		})
		sort.Strings(layoutFiles)
		for _, path := range layoutFiles {
			if data, err := os.ReadFile(path); err == nil {
				rel, _ := filepath.Rel(root, path)
				h.Write([]byte("c:" + filepath.ToSlash(rel) + "\x00"))
				h.Write(data)
				h.Write([]byte{0})
			}
		}
	}
	for _, f := range srcs {
		h.Write(f.Source)
		h.Write([]byte{0})
	}
	key := hex.EncodeToString(h.Sum(nil))[:16]

	embeddedRuntimeMu.Lock()
	if p, ok := embeddedRuntimeByKey[key]; ok {
		embeddedRuntimeMu.Unlock()
		return p
	}
	embeddedRuntimeMu.Unlock()

	{

		files := make([]SourceFile, 0, len(srcs))
		for _, f := range srcs {
			src := f.Source
			// MAL §3.7.1：后端配置是**编译期常量**。这里按构建参数改写
			// 运行时源码里的那一个常量，源码本身保持单一版本——与 Go 的
			// build tag、C 的 #ifdef 同构，不需要维护两份运行时。
			if f.Name == "arena.nsr" {
				src = applyRegionDirectBackend(src, cfg.regionDirect)
			}
			files = append(files, SourceFile{Name: f.Name, Source: src})
		}

		base := os.Getenv("NSOAR_CACHE_DIR")
		if base == "" {
			if uc, err := os.UserCacheDir(); err == nil && uc != "" {
				base = filepath.Join(uc, "nsoar", "obj")
			} else {
				base = os.TempDir()
			}
		}
		if err := os.MkdirAll(base, 0o755); err != nil {
			fmt.Printf("  警告: 无法创建缓存目录: %v\n", err)
			return ""
		}
		out := filepath.Join(base, "nsr-runtime-"+key+".o")
		if st, err := os.Stat(out); err == nil && st.Size() > 0 {
			embeddedRuntimeMu.Lock()
			embeddedRuntimeByKey[key] = out
			embeddedRuntimeMu.Unlock()
			return out
		}

		// 编译到**唯一**临时文件后原子改名：并行测试时同一进程/多进程
		// 可能同时首编译同一份运行时，共用一个 .tmp 会互相踩（实测冷缓存
		// 并行跑全量时约 30 个用例因此链接失败）。pid 不够——同一进程内的
		// 并发构建共享 pid，必须再叠加 counter+随机数（D317）。
		tmp := fmt.Sprintf("%s.%d.%d.tmp", out, os.Getpid(), atomic.AddUint64(&embeddedRuntimeTmpSeq, 1))
		_, err := CompileSourcePackage("runtime", files, Options{
			TargetPlatform: platformName(platform),
			Sysroot:        sysroot,
			Sanitize:       cfg.sanitize,
			DebugInfo:      cfg.debugInfo,
			AllowIntrinsic: true,
			RuntimeKernel:  true,
			EmitObject:     tmp,
			CellParamOff:   cfg.cellParamOff,
		})
		if err != nil {
			fmt.Printf("  警告: 编译内嵌运行时失败: %v\n", err)
			os.Remove(tmp)
			return ""
		}
		if err := os.Rename(tmp, out); err != nil {
			// 并行构建时多个进程可能都在首编译同一份运行时；Windows 上
			// rename 到已存在的目标会失败（Access is denied）。此时说明
			// 别的进程已经把它建好了——直接用那个就行，不算错误。
			if st, statErr := os.Stat(out); statErr == nil && st.Size() > 0 {
				os.Remove(tmp)
			} else {
				fmt.Printf("  警告: 缓存内嵌运行时失败: %v\n", err)
				os.Remove(tmp)
				return ""
			}
		}
		embeddedRuntimeMu.Lock()
		embeddedRuntimeByKey[key] = out
		embeddedRuntimeMu.Unlock()
		return out
	}
}

// platformName 反查平台名（CompileSourcePackage 需要 --target 的名字形式）。
func platformName(p *codegen.TargetPlatform) string {
	for name, cand := range codegen.Platforms {
		if cand == p {
			return name
		}
	}
	return ""
}
