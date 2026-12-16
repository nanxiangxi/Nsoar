package test

import (
	"Nsoar/cmd/build"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ============================================================================
// test 命令 — 回归测试运行器
//
// 支持两种布局：
//   A. 平铺：<dir>/<name>.nsr + <name>.expected ...
//   B. 用例目录（符合性套件）：<dir>/<case>/main.nsr + main.expected ...
//      每个用例独立子目录，构建产物（main.exe）不会互相污染。
//
// 伴随文件：
//   <base>.nsr          测试源文件
//   <base>.expected     期望的标准输出（精确比对，换行归一化）
//   <base>.stdin        可选：标准输入内容
//   <base>.expect_error 可选：编译必须失败；非空行内容需在编译诊断中出现
//   <base>.expect_panic 可选：编译必须成功、运行必须失败（非零退出）；非空行需出现在 stdout/stderr
//   <base>.args         可选：运行参数（空白分隔，追加到命令行）
//   <base>.env          可选：环境变量（每行 NAME=VALUE，# 开头为注释）
//   <base>.backend      可选：编译后端列表（逗号/空白分隔）
//   <base>.deny_unsafe  可选：存在即用 --deny-unsafe 构建（已废弃：用户语法无 unsafe，该选项无效果）
//   <base>.link_lib     可选：extern fn 需要的库名（空白分隔 → -l<name>）
//   <base>.skip_target  可选：该用例在这些目标平台上不适用（每行一个子串，
//                       匹配 --target 名或宿主 GOOS）。用于「断言依赖某个
//                       平台后端，而该后端在目标平台客观上不存在」的用例
//                       （如 AES-GCM 需要 dlopen libcrypto，静态 musl 产物
//                       根本不能 dlopen）。跳过会如实计数，不改期望输出。
//   <base>.mismatch     可选：偏差说明（不参与运行，仅供人工阅读）
//
// 用法：
//   nsoar test [目录]     默认目录 examples/test/conformance
// ============================================================================

// Command test 命令
type Command struct{}

func (c *Command) Name() string  { return "test" }
func (c *Command) Usage() string { return "nsoar test [--keep] [--verbose] [--asan] [目录]" }
func (c *Command) Description() string {
	return "运行回归测试（.nsr + .expected/.stdin/.expect_error）"
}

// options 测试运行选项。
type options struct {
	dir     string
	keep    bool   // 保留构建产物（exe/ll），默认清理
	verbose bool   // 输出每个用例的编译/运行证据
	asan    bool   // 启用地址消毒器（运行时与链接 -fsanitize=address），内存安全门禁
	unit    bool   // 用户项目单元测试模式（发现 *_test.nsr）
	target  string // --target：交叉构建目标（如 linux-musl-arm64）
	sysroot string // --sysroot：交叉构建的系统根
}

var testOpts = options{dir: "examples/test/conformance"}

// runMu 串行化「运行被测程序」这一步。
//
// 编译可以完全并行（独立子进程），但**运行**不能让多个用例同时进行：
// ① 部分用例内置计时断言（如「5 万次 Sprintf 必须 < 300ms」），并发跑会
//
//	因 CPU 争用而假失败（实测 ASan 下出现过）；
//
// ② 运行通常只有几十毫秒，串行代价远小于编译。
// 于是并行度集中在真正重的编译阶段。
var runMu sync.Mutex

// selfExe 是当前编译器自身路径（子进程编译用；D240）。
var selfExe = ""

// runInfo 单个后端一次的编译/运行证据（--verbose 输出）。
type runInfo struct {
	backend string
	kind    string // run / panic / expect_error
	exe     string
	detail  string
}

// testCase 单个测试用例
type testCase struct {
	name        string // 测试名（不含扩展名）
	src         string // .nsr 路径
	expected    string // .expected 路径
	stdin       string // .stdin 路径（可空）
	expectErr   string // .expect_error 路径（可空）
	expectPanic string // .expect_panic 路径（可空）
	// expectStderr .expected_stderr 路径（可空，D314）：存在时**只比对 stderr**，
	// stdout 不参与比对。用于验证「诊断走 stderr、程序输出走 stdout」的分流。
	expectStderr string
	args         []string // 运行参数（来自 .args，可空）
	env          []string // 环境变量（来自 .env，可空）
	backends     []string // 编译后端列表（来自 .backend，逗号/空白分隔；空 = 默认 fibers）
	projDir      string   // 非空：项目模式用例（目录含 nsoar.mod）
	hadLock      bool     // 运行前是否已存在 nsoar.lock（用于清理自动生成的锁）
	lockOriginal []byte   // 已存在锁的原始内容（测试后原样写回，避免改仓库文件）
	denyUnsafe   bool     // 存在 <base>.deny_unsafe：用 --deny-unsafe 构建
	debugInfo    bool     // 存在 <base>.debug：用 --debug 构建（D315）
	linkLibs     []string // 来自 <base>.link_lib：extern fn 的 -l 参数
	extraSources []string // 用例目录下的 .c 源：编译后以 --extra-obj 链接（extern 自定义符号）
	// skipTargets 来自 <base>.skip_target：命中 --target 名或宿主 GOOS 时跳过。
	skipTargets []string
}

func (c *Command) Run(args []string) error {
	opts := options{dir: "examples/test/conformance"}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--keep" || arg == "-k":
			opts.keep = true
		case arg == "--verbose" || arg == "-v":
			opts.verbose = true
		case arg == "--asan":
			opts.asan = true
		case arg == "--unit":
			opts.unit = true
		case arg == "--target" || strings.HasPrefix(arg, "--target="):
			v := strings.TrimPrefix(arg, "--target=")
			if v == "--target" {
				if i+1 >= len(args) {
					return fmt.Errorf("--target 需要一个平台名")
				}
				i++
				v = args[i]
			}
			opts.target = v
		case arg == "--sysroot" || strings.HasPrefix(arg, "--sysroot="):
			v := strings.TrimPrefix(arg, "--sysroot=")
			if v == "--sysroot" {
				if i+1 >= len(args) {
					return fmt.Errorf("--sysroot 需要一个目录")
				}
				i++
				v = args[i]
			}
			opts.sysroot = v
		case arg == "--help" || arg == "-h":
			fmt.Println("用法: nsoar test [--keep] [--verbose] [--asan] [--unit] [--target 平台] [--sysroot 目录] [目录]")
			fmt.Println("  --keep     保留每个用例生成的 main.exe / main.ll，便于人工检查")
			fmt.Println("  --verbose  输出每个用例的编译/运行证据（exe 路径、退出状态、输出行数）")
			fmt.Println("  --unit     用户项目单元测试：发现 *_test.nsr 中的 TestXxx() : bool")
			fmt.Println("  --asan     用地址消毒器构建（-fsanitize=address -g -O1），")
			fmt.Println("             运行时发现悬垂/越界/双重释放即非零退出，属内存安全门禁")
			fmt.Println("  --target   交叉构建目标平台（如 linux-musl-arm64）；运行需配")
			fmt.Println("             NSOAR_TEST_EXEC_PREFIX（如 qemu-aarch64-static）")
			fmt.Println("  --sysroot  交叉构建的目标系统根")
			return nil
		default:
			if strings.HasPrefix(arg, "-") {
				return fmt.Errorf("未知的 test 参数 '%s'（支持 --keep、--verbose、--asan、--unit、--target、--sysroot）", arg)
			}
			opts.dir = arg
		}
	}
	testOpts = opts
	// 环境开关与 --asan 等价：构建子进程、ASAN_OPTIONS 与运行库清理
	// 必须看同一个标志，否则「构建了 ASan 可执行文件但没关泄漏检测/
	// 没清运行库」。
	if os.Getenv("NSOAR_TEST_ASAN") == "1" {
		testOpts.asan = true
	}
	dir := opts.dir
	if exe, err := os.Executable(); err == nil {
		selfExe = exe
	} else {
		selfExe = "nsoar"
	}

	if opts.unit {
		return runUnitTests(dir, opts)
	}

	tests, err := discoverTests(dir)
	if err != nil {
		return err
	}
	if len(tests) == 0 {
		return fmt.Errorf("目录 %s 中未找到测试用例（*.nsr 或 <case>/main.nsr）", dir)
	}

	fmt.Printf("=== Nsoar 回归测试 (%s) ===\n", dir)
	if opts.keep {
		fmt.Println("（--keep：保留 main.exe / main.ll；--verbose 可查看路径）")
	}
	passed, failed := 0, 0
	start := time.Now()

	// 并行执行用例：单用例约 1.2s，瓶颈是各自的编译管线（解析/语义/翻译/
	// codegen 都只操作本用例的 AST）。每个用例有独立目录、编译器进程内无
	// 全局可变状态、对象缓存用「临时文件 + 原子改名」，因此并发安全。
	// 1125 个用例串行要 20+ 分钟，32 核并行后 1–2 分钟。
	workers := runtime.NumCPU()
	if workers < 2 {
		workers = 2
	}
	if workers > 32 {
		workers = 32
	}
	if v := os.Getenv("NSOAR_TEST_JOBS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			workers = n
		}
	}
	// ASan 构建的编译与运行都显著更耗 CPU（插桩后通常慢 2–5 倍）。
	// 满核并行会让用户态计时断言（如「5 万次 Sprintf < 300ms」）因
	// CPU 争用而假失败，因此 ASan 下把并行度压到一半。
	if opts.asan {
		workers = (workers + 1) / 2
	}
	if workers > len(tests) {
		workers = len(tests)
	}

	type testResult struct {
		ok      bool
		skipped bool
		msg     string
		infos   []runInfo
	}
	skipList := splitSkip(os.Getenv("NSOAR_TEST_SKIP"))
	// 当前目标的匹配串集合：显式 --target 时用目标名；否则用宿主 GOOS。
	// 用于 <base>.skip_target 的按平台跳过。
	targetKeys := []string{runtime.GOOS}
	if testOpts.target != "" {
		targetKeys = append(targetKeys, testOpts.target)
	}
	results := make([]testResult, len(tests))
	jobs := make(chan int, len(tests))
	for i := range tests {
		jobs <- i
	}
	close(jobs)
	var wg sync.WaitGroup
	var mu sync.Mutex // 只保护进度行输出，避免多行交错
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				t := tests[i]
				if skipMatch(t.name, skipList) {
					results[i] = testResult{ok: true, skipped: true}
					mu.Lock()
					fmt.Printf("SKIP %-22s (NSOAR_TEST_SKIP)\n", t.name)
					mu.Unlock()
					continue
				}
				if hit, why := skipTargetMatch(t.skipTargets, targetKeys); hit {
					results[i] = testResult{ok: true, skipped: true}
					mu.Lock()
					fmt.Printf("SKIP %-22s (%s)\n", t.name, why)
					mu.Unlock()
					continue
				}
				t0 := time.Now()
				ok, msg, infos := runTest(t)
				results[i] = testResult{ok: ok, msg: msg, infos: infos}
				mu.Lock()
				if ok {
					fmt.Printf("PASS %-22s (%.2fs)\n", t.name, time.Since(t0).Seconds())
				} else {
					fmt.Printf("FAIL %-22s (%.2fs)\n", t.name, time.Since(t0).Seconds())
				}
				mu.Unlock()
			}
		}()
	}
	wg.Wait()

	// 汇总（失败详情在全部进度行之后统一打印，避免与并发输出交错）
	skipped := 0
	for i := range results {
		r := results[i]
		if r.skipped {
			skipped++
			continue
		}
		if r.ok {
			passed++
			if opts.verbose {
				for _, info := range r.infos {
					label := ""
					if info.backend != "" && len(tests[i].backends) > 1 {
						label = " [backend=" + info.backend + "]"
					}
					fmt.Printf("     %s%s %s\n", info.kind, label, info.detail)
					if info.exe != "" {
						fmt.Printf("     exe: %s\n", info.exe)
					}
				}
			}
		} else {
			failed++
			fmt.Printf("\n=== FAIL: %s ===\n%s\n", tests[i].name, r.msg)
		}
	}
	if skipped > 0 {
		fmt.Printf("---\n%d/%d 通过, %d 跳过, %d 失败 (%.1fs)\n", passed, passed+failed, skipped, failed, time.Since(start).Seconds())
	} else {
		fmt.Printf("---\n%d/%d 通过, %d 失败 (%.1fs)\n", passed, passed+failed, failed, time.Since(start).Seconds())
	}

	// --keep 时要保留可执行文件，其 ASan 运行库 DLL 必须一起保留，
	// 否则保留下来的 exe 无法运行（0xc0000135）。
	if testOpts.asan && !testOpts.keep {
		cleanAllAsanRuntimes(tests)
	}

	if failed > 0 {
		return fmt.Errorf("回归测试失败")
	}
	return nil
}

// discoverTests 扫描测试目录。
//
// 支持两种布局：
//   - 平铺：<dir>/<name>.nsr + <name>.expected
//   - 用例目录：<dir>/<case>/main.nsr + main.expected（符合性套件，
//     每个用例独立子目录，构建产物不会互相污染）
//
// 子目录若含 main.nsr 即视为一个用例；否则视为分类目录并递归扫描
// （跳过 .开头 与 build-log-* 目录）。
func discoverTests(dir string) ([]testCase, error) {
	return discoverTestsIn(dir, dir)
}

// discoverTestsIn 是 discoverTests 的递归实现。root 用于生成用例显示名
// （相对路径，如 "for/08_continue_three_part"），避免跨分类重名。
func discoverTestsIn(dir, root string) ([]testCase, error) {
	// 项目用例（目录自带 nsoar.mod）整体算一个用例：包目录里的库文件
	// （如 lib/lib.nsr）不是独立可执行程序，不能再当作用例递归发现。
	if _, err := os.Stat(filepath.Join(dir, "nsoar.mod")); err == nil {
		if _, err := os.Stat(filepath.Join(dir, "main.nsr")); err == nil {
			display := filepath.Base(dir)
			if rel, relErr := filepath.Rel(root, dir); relErr == nil && rel != "." {
				display = filepath.ToSlash(rel)
			}
			return []testCase{newTestCase(dir, "main", display)}, nil
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("无法读取测试目录 %s: %v", dir, err)
	}
	var tests []testCase
	for _, e := range entries {
		if e.IsDir() {
			name := e.Name()
			if strings.HasPrefix(name, ".") || strings.HasPrefix(name, "build-log-") {
				continue
			}
			sub := filepath.Join(dir, name)
			if _, statErr := os.Stat(filepath.Join(sub, "main.nsr")); statErr == nil {
				display := name
				if rel, relErr := filepath.Rel(root, sub); relErr == nil {
					display = filepath.ToSlash(rel)
				}
				tests = append(tests, newTestCase(sub, "main", display))
				continue
			}
			subTests, subErr := discoverTestsIn(sub, root)
			if subErr == nil {
				tests = append(tests, subTests...)
			}
			continue
		}
		if !strings.HasSuffix(e.Name(), ".nsr") {
			continue
		}
		base := strings.TrimSuffix(e.Name(), ".nsr")
		tests = append(tests, newTestCase(dir, base, base))
	}
	sort.Slice(tests, func(i, j int) bool { return tests[i].name < tests[j].name })
	return tests, nil
}

// newTestCase 按 <dir>/<base>.nsr 与同名伴随文件构造用例。
// name 只用于报告（用例目录布局下取目录名）。
func newTestCase(dir, base, name string) testCase {
	t := testCase{
		name:         name,
		src:          filepath.Join(dir, base+".nsr"),
		expected:     filepath.Join(dir, base+".expected"),
		stdin:        filepath.Join(dir, base+".stdin"),
		expectErr:    filepath.Join(dir, base+".expect_error"),
		expectPanic:  filepath.Join(dir, base+".expect_panic"),
		expectStderr: filepath.Join(dir, base+".expected_stderr"),
	}
	if _, err := os.Stat(t.expected); err != nil {
		t.expected = ""
	}
	if _, err := os.Stat(t.stdin); err != nil {
		t.stdin = ""
	}
	if _, err := os.Stat(t.expectErr); err != nil {
		t.expectErr = ""
	}
	if _, err := os.Stat(t.expectPanic); err != nil {
		t.expectPanic = ""
	}
	if _, err := os.Stat(t.expectStderr); err != nil {
		t.expectStderr = ""
	}
	if data, err := os.ReadFile(filepath.Join(dir, base+".args")); err == nil {
		t.args = strings.Fields(string(data))
	}
	if data, err := os.ReadFile(filepath.Join(dir, base+".backend")); err == nil {
		for _, f := range strings.FieldsFunc(normalizeNL(string(data)), func(r rune) bool {
			return r == ',' || r == ' ' || r == '\t' || r == '\n' || r == '\r'
		}) {
			t.backends = append(t.backends, f)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, base+".deny_unsafe")); err == nil {
		t.denyUnsafe = true
	}
	if _, err := os.Stat(filepath.Join(dir, base+".debug")); err == nil {
		t.debugInfo = true
	}
	if data, err := os.ReadFile(filepath.Join(dir, base+".link_lib")); err == nil {
		t.linkLibs = strings.Fields(string(data))
	}
	// <base>.skip_target：断言依赖某平台后端（如 dlopen libcrypto 的
	// AES-GCM）时，该后端在目标平台客观不存在的场合跳过。只影响被点名
	// 的目标，其余平台照常全量执行。
	if data, err := os.ReadFile(filepath.Join(dir, base+".skip_target")); err == nil {
		for _, line := range strings.Split(normalizeNL(string(data)), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			t.skipTargets = append(t.skipTargets, line)
		}
	}
	// extern 用例的自定义 C 符号：用例目录里与 main 同名的 .c（如 main.c）
	// 或任意 *.c，编译后以 --extra-obj 链接，让 extern fn / extern 变量能
	// 用到非 libc 的符号（文档 20_extern.md）。
	if entries, derr := os.ReadDir(dir); derr == nil {
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".c") {
				abs, aerr := filepath.Abs(filepath.Join(dir, e.Name()))
				if aerr != nil {
					abs = filepath.Join(dir, e.Name())
				}
				t.extraSources = append(t.extraSources, abs)
			}
		}
	}
	if data, err := os.ReadFile(filepath.Join(dir, base+".env")); err == nil {
		for _, line := range strings.Split(normalizeNL(string(data)), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			t.env = append(t.env, line)
		}
	}
	// 项目用例：用例目录自带 nsoar.mod 时按项目模式构建（多文件 main、
	// 内部包、依赖与锁处理全部走 CompileProject）。
	if _, err := os.Stat(filepath.Join(dir, "nsoar.mod")); err == nil {
		t.projDir = dir
		if _, err := os.Stat(filepath.Join(dir, "nsoar.lock")); err == nil {
			t.hadLock = true
			// 构建可能重写锁文件；保留原始内容，用例结束后恢复。
			if data, err := os.ReadFile(filepath.Join(dir, "nsoar.lock")); err == nil {
				t.lockOriginal = data
			}
		}
	}
	return t
}

// cleanBuildArtifacts 删除测试源对应的旧构建产物（exe / ll / pdb）。
// 在每次编译前调用：失败用例不产生新产物，旧产物必须清掉。
func cleanBuildArtifacts(src string) {
	base := strings.TrimSuffix(src, ".nsr")
	for _, p := range []string{base, base + ".exe", base + ".ll", base + ".pdb"} {
		_ = os.Remove(p) // 不存在时忽略
	}
	// 注意：**不要**在这里删 ASan 运行库 DLL。
	// 它们被复制到用例目录，但其他用例可能正在并发**运行**（需要这些 DLL）。
	// 用例结束时删掉会让同时在跑的用例启动失败（实测 fork/exec 找不到模块）。
	// 改为整个套件结束后统一清理（cleanAllAsanRuntimes）。
}

// normalizeNL 换行归一化（Windows exe 输出 \r\n）
func normalizeNL(s string) string {
	return strings.ReplaceAll(s, "\r\n", "\n")
}

// runTest 运行单个测试（.backend 可列多个后端，逐个编译+运行验证）
func runTest(t testCase) (bool, string, []runInfo) {
	backends := t.backends
	// fibers 后端依赖 Windows Fiber API；POSIX 平台桩只提供无栈状态机后端。
	// 非 Windows 上跳过该后端，避免把「平台不支持」误报成挂死/超时。
	if runtime.GOOS != "windows" {
		filtered := backends[:0]
		for _, b := range backends {
			if b != "fibers" {
				filtered = append(filtered, b)
			}
		}
		backends = filtered
	}
	if len(backends) == 0 {
		backends = []string{""}
	}
	var infos []runInfo
	for _, backend := range backends {
		ok, msg, info := runTestBackend(t, backend)
		label := backend
		if label == "" {
			label = "fibers"
		}
		info.backend = label
		infos = append(infos, info)
		if !ok {
			if len(backends) > 1 {
				msg = fmt.Sprintf("  [backend=%s]\n%s", label, msg)
			}
			return false, msg, infos
		}
	}
	return true, "", infos
}

// runTestBackend 用指定后端运行一次测试
func runTestBackend(t testCase, backend string) (bool, string, runInfo) {
	info := runInfo{}
	// 先清理上次的构建产物。期望编译失败的用例不会生成新 exe；
	// 若不清掉旧 exe，会留下「编译不通过却有二进制」的误导文件，
	// 也可能让后续步骤误用陈旧二进制。
	cleanBuildArtifacts(t.src)
	// 默认用例结束后清掉本次生成的 exe/ll/pdb：测试目录只保留 .nsr 与伴随
	// 文件，避免源码树里堆积构建产物（失败用例同样清理，诊断信息已在输出中）。
	// --keep 保留产物供人工检查。
	if !testOpts.keep {
		defer cleanBuildArtifacts(t.src)
	}

	// 项目用例自动生成的锁文件在用例结束后清理（用例自身未提供时）
	if t.projDir != "" && !t.hadLock && !testOpts.keep {
		defer os.Remove(filepath.Join(t.projDir, "nsoar.lock"))
	}
	// 仓库里已提交的锁文件属于用户文件：测试构建后必须原样恢复。
	if t.projDir != "" && t.hadLock && t.lockOriginal != nil {
		defer os.WriteFile(filepath.Join(t.projDir, "nsoar.lock"), t.lockOriginal, 0o644)
	}

	// 编译（输出捕获，失败时展示）；--keep 时保留 .ll
	logStages := ""
	if testOpts.keep {
		logStages = "llvm"
	}
	sanitize := ""
	if testOpts.asan {
		sanitize = "address"
	}
	// 编译：**以子进程方式**调用本编译器的 build 命令（D240）。
	//
	// 为什么不在进程内调用 build.CompileWith：
	//   ① 编译管线大量写进程 stdout/stderr（进度、诊断），进程内并行需要
	//      逐个改成可注入 writer；子进程天然有独立 stdout，零改动。
	//   ② codegen/translator 里仍有若干包级状态，进程隔离是零风险的做法。
	//   ③ 并行的是「编译」本身（占单用例 95% 时间），进程启动 ~20ms 可接受。
	// 每个用例有独立目录与独立产物，不共享可写状态；对象缓存用原子改名。
	var compErr error
	var result *build.CompileResult
	buildArgs := []string{"build"}
	if testOpts.target != "" {
		buildArgs = append(buildArgs, "--target", testOpts.target)
	}
	if testOpts.sysroot != "" {
		buildArgs = append(buildArgs, "--sysroot", testOpts.sysroot)
	}
	if logStages != "" {
		buildArgs = append(buildArgs, "--log", logStages)
	}
	if backend != "" {
		buildArgs = append(buildArgs, "--backend", backend)
	}
	if os.Getenv("NSOAR_TEST_ASAN") == "1" || sanitize == "address" {
		buildArgs = append(buildArgs, "--asan")
	}
	if t.denyUnsafe {
		buildArgs = append(buildArgs, "--deny-unsafe")
	}
	if t.debugInfo {
		buildArgs = append(buildArgs, "--debug")
	}
	for _, lib := range t.linkLibs {
		buildArgs = append(buildArgs, "--link-lib", lib)
	}
	for _, src := range t.extraSources {
		buildArgs = append(buildArgs, "--extra-obj", src)
	}
	// 传绝对路径：子进程的 cwd 是测试运行器自己的 cwd，
	// 相对路径在并发 + 不同 cwd 下不可靠。
	srcAbs, absErr := filepath.Abs(t.src)
	if absErr != nil {
		srcAbs = t.src
	}
	if t.projDir != "" {
		projAbs, _ := filepath.Abs(t.projDir)
		buildArgs = append(buildArgs, projAbs)
	} else {
		buildArgs = append(buildArgs, srcAbs)
	}
	exePath := strings.TrimSuffix(srcAbs, filepath.Ext(srcAbs))
	cmd := exec.Command(selfExe, buildArgs...)
	outBytes, err := cmd.CombinedOutput()
	compOut := string(outBytes)
	// 编译器自身崩溃（Go panic / 运行时致命错误 / 访问违例）必须单独判定：
	// expect_error 只要求「编译失败」——崩溃也满足，若不拦截会被当成正常负例。
	if crash := compilerCrash(compOut, err); crash != "" {
		return false, fmt.Sprintf("  编译器崩溃（%s）\n%s", crash, indent(compOut)), info
	}
	if err != nil {
		compErr = err
	} else {
		// 成功：产物与 src 同目录、同名、平台扩展名
		for _, ext := range []string{".exe", ""} {
			if _, statErr := os.Stat(exePath + ext); statErr == nil {
				exePath = exePath + ext
				break
			}
		}
		result = &build.CompileResult{ExePath: exePath}
	}

	// 期望编译失败的用例
	if t.expectErr != "" {
		if compErr == nil {
			return false, fmt.Sprintf("  期望编译失败，但编译成功了\n%s", indent(compOut)), info
		}
		// build.Compile 返回的最终错误由 CLI 层打印，测试框架也要匹配它
		if !strings.Contains(compOut, compErr.Error()) {
			compOut += compErr.Error() + "\n"
		}
		// 校验期望的错误子串
		if content, err := os.ReadFile(t.expectErr); err == nil {
			for _, line := range strings.Split(string(content), "\n") {
				line = strings.TrimSpace(line)
				if line == "" || strings.HasPrefix(line, "#") {
					continue
				}
				if !strings.Contains(compOut, line) {
					return false, fmt.Sprintf("  编译失败但缺少期望的错误信息: %q\n%s", line, indent(compOut)), info
				}
			}
		}
		info.kind = "expect_error"
		info.detail = "编译按预期失败，诊断匹配"
		return true, "", info
	}

	// 正常用例：编译必须成功
	if compErr != nil {
		// NSOAR_TEST_SKIP_CAPABILITY=1：把「被平台能力门禁拒绝」记为跳过。
		// 用于移动端全量门禁——那里 tls/http/进程 API 本就不可用，
		// 拒绝是**正确行为**，不该算回归。只在诊断明确是平台能力限制时
		// 跳过；其它编译错误仍然失败（不能用它掩盖真实缺陷）。
		if os.Getenv("NSOAR_TEST_SKIP_CAPABILITY") == "1" &&
			(strings.Contains(compOut, "目标平台能力检查失败") ||
				strings.Contains(compOut, "目标平台") && strings.Contains(compOut, "不可用")) {
			info.kind = "capability_skip"
			info.detail = "平台能力门禁拒绝（按预期跳过）"
			return true, "", info
		}
		return false, fmt.Sprintf("  编译失败: %v\n%s", compErr, indent(compOut)), info
	}

	// panic 用例：编译必须成功，运行必须失败（非零退出），消息出现在 stdout/stderr
	if t.expectPanic != "" {
		// 只构建模式：无法执行，退化为「编译通过即可」（panic 断言无法验证）。
		if os.Getenv("NSOAR_TEST_BUILD_ONLY") == "1" {
			info.kind = "build_only"
			info.exe = result.ExePath
			info.detail = "编译成功（NSOAR_TEST_BUILD_ONLY，panic 断言未验证）"
			return true, "", info
		}
		runOut, _, runErr := runProgram(t, result)
		if runErr == nil {
			return false, fmt.Sprintf("  期望运行时 panic，但程序正常退出\n%s", indent(string(runOut))), info
		}
		// **soundness 硬约束**：受控 panic 必须是**定义良好的终止**（除零、
		// 移位越界、未处理错误、契约违反…），绝不能是内存错误或信号崩溃。
		// 此前这里只检查「非零退出 + 子串匹配」——若某个 panic 用例实际上是
		// use-after-free / 越界写，它同样非零退出、也可能含期望子串，于是被
		// 当作合法 panic 放行，把「编译通过 ⇒ 安全」这条性质撕开一个洞。
		// 出现 ASan 报告或信号退出即判定为 soundness 违例。
		if marker := memoryUnsoundness(string(runOut)); marker != "" {
			return false, fmt.Sprintf(
				"  运行失败原因不是受控 panic，而是内存不安全（%s）——编译通过却产生内存错误\n%s",
				marker, indent(string(runOut))), info
		}
		if content, err := os.ReadFile(t.expectPanic); err == nil {
			for _, line := range strings.Split(string(content), "\n") {
				line = strings.TrimSpace(line)
				if line == "" || strings.HasPrefix(line, "#") {
					continue
				}
				if !strings.Contains(string(runOut), line) {
					return false, fmt.Sprintf("  运行失败但缺少期望的 panic 信息: %q\n%s", line, indent(string(runOut))), info
				}
			}
		}
		info.kind = "panic"
		info.exe = result.ExePath
		info.detail = fmt.Sprintf("编译成功并执行，退出状态=%v，输出 %d 行", runErr, countLines(runOut))
		return true, "", info
	}

	// 运行（stdout 比对）
	// NSOAR_TEST_BUILD_ONLY=1：只验证交叉构建是否成功，不执行产物。
	// 用于「目标平台没有设备/模拟器」的验证（如 HarmonyOS 交叉构建门禁）。
	// 必须显式开启：默认仍要求执行，否则本机用例会漏掉运行期缺陷。
	if os.Getenv("NSOAR_TEST_BUILD_ONLY") == "1" {
		info.kind = "build_only"
		info.exe = result.ExePath
		info.detail = "编译成功（NSOAR_TEST_BUILD_ONLY，未执行）"
		return true, "", info
	}
	runOut, runErrOut, err := runProgram(t, result)
	if err != nil {
		// soundness：正常用例的失败也必须区分「内存不安全」与「普通运行错误」。
		if marker := memoryUnsoundness(string(runOut) + string(runErrOut)); marker != "" {
			return false, fmt.Sprintf(
				"  内存不安全（%s）——编译通过却产生内存错误\n%s",
				marker, indent(string(runOut))), info
		}
		return false, fmt.Sprintf("  运行失败: %v\n%s", err, indent(string(runOut))), info
	}

	info.kind = "run"
	info.exe = result.ExePath
	info.detail = fmt.Sprintf("编译成功并执行，退出=0，stdout %d 行", countLines(runOut))

	// 比对输出（D314）：带 .expected_stderr 时只比 stderr，stdout 不参与。
	if t.expectStderr != "" {
		wantS, err := os.ReadFile(t.expectStderr)
		if err != nil {
			return false, fmt.Sprintf("  无法读取 %s: %v", t.expectStderr, err), info
		}
		gotS := normalizeNL(runErrOut)
		expS := normalizeNL(string(wantS))
		if strings.TrimRight(gotS, "\n") != strings.TrimRight(expS, "\n") {
			return false, fmt.Sprintf("  stderr 不匹配\n  --- 期望 ---\n%s  --- 实际 ---\n%s", indent(expS), indent(gotS)), info
		}
		return true, "", info
	}
	if t.expected == "" {
		return true, "", info // 无 .expected：只要求编译+运行成功
	}
	want, err := os.ReadFile(t.expected)
	if err != nil {
		return false, fmt.Sprintf("  无法读取 %s: %v", t.expected, err), info
	}
	got := normalizeNL(string(runOut))
	exp := normalizeNL(string(want))
	if strings.TrimRight(got, "\n") != strings.TrimRight(exp, "\n") {
		return false, fmt.Sprintf("  输出不匹配\n  --- 期望 ---\n%s  --- 实际 ---\n%s", indent(exp), indent(got)), info
	}
	return true, "", info
}

// countLines 统计输出行数（--verbose 证据展示用）。
func countLines(b []byte) int {
	if len(b) == 0 {
		return 0
	}
	n := strings.Count(string(b), "\n")
	if b[len(b)-1] != '\n' {
		n++
	}
	return n
}

// runProgram 运行编译产物，返回合并的 stdout+stderr。
// 默认 10 秒超时（NSOAR_TEST_TIMEOUT 秒可调）——死循环/挂死用例必须失败而不是
// 拖住整个套件；符合性测试会故意包含这类用例（如三段式 for 的 continue 缺陷）。
func runProgram(t testCase, result *build.CompileResult) ([]byte, string, error) {
	runMu.Lock()
	defer runMu.Unlock()
	timeout := 10 * time.Second
	if v := os.Getenv("NSOAR_TEST_TIMEOUT"); v != "" {
		if secs, err := strconv.Atoi(v); err == nil && secs > 0 {
			timeout = time.Duration(secs) * time.Second
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	// 用例目录可能是相对路径（如 `nsoar test .`）：exec 不搜索当前目录，
	// 先解析成绝对路径再运行。
	exePath := result.ExePath
	if abs, err := filepath.Abs(exePath); err == nil {
		exePath = abs
	}
	// 交叉目标（如 linux-musl-arm64）不能直接执行：用
	// NSOAR_TEST_EXEC_PREFIX 指定运行器（如 qemu-aarch64-static）。
	var cmd *exec.Cmd
	if prefix := strings.Fields(os.Getenv("NSOAR_TEST_EXEC_PREFIX")); len(prefix) > 0 {
		args := append(append([]string{}, prefix[1:]...), exePath)
		args = append(args, t.args...)
		cmd = exec.CommandContext(ctx, prefix[0], args...)
	} else {
		cmd = exec.CommandContext(ctx, exePath, t.args...)
	}
	// 注意：cmd.Env 一旦非 nil 就是「完整环境变量」，不会再继承 os.Environ()。
	// 所以任何注入都必须以 os.Environ() 为底，否则 Windows 会丢掉 SystemRoot/PATH，
	// 加载 DLL 失败（0xc0000135 DLL_NOT_FOUND，ASan 运行库正是靠它找的）。
	cmd.Env = append(os.Environ(), t.env...)
	if testOpts.asan {
		// Nsoar 故意保留一部分泄漏（泄漏优先于悬垂），LeakSanitizer 会把它们
		// 报成错误并让进程非零退出，掩盖我们真正关心的悬垂/越界/双重释放。
		// 默认关掉泄漏检测；用例自己给了 ASAN_OPTIONS 则完全尊重用例。
		hasAsanOpts := false
		for _, e := range t.env {
			if strings.HasPrefix(e, "ASAN_OPTIONS=") {
				hasAsanOpts = true
				break
			}
		}
		if !hasAsanOpts {
			cmd.Env = append(cmd.Env, "ASAN_OPTIONS=detect_leaks=0")
		}
	}
	if t.stdin != "" {
		f, err := os.Open(t.stdin)
		if err != nil {
			return nil, "", fmt.Errorf("无法打开 %s: %v", t.stdin, err)
		}
		defer f.Close()
		cmd.Stdin = f
	}
	// 分流捕获（D314）：stdout 用于常规比对，stderr 单独留给 .expected_stderr。
	// 默认仍合并（历史行为），只有用例显式要 stderr 时才分开。
	var stdoutBuf, stderrBuf strings.Builder
	if t.expectStderr != "" {
		cmd.Stdout = &stdoutBuf
		cmd.Stderr = &stderrBuf
	} else {
		cmd.Stdout = &stdoutBuf
		cmd.Stderr = &stdoutBuf
	}
	err := cmd.Run()
	out := []byte(stdoutBuf.String())
	stderrText := stderrBuf.String()
	if testOpts.asan {
		// ASan 对跨 Fiber 的 longjmp 会打印 __asan_handle_no_return 的
		// 已知误报横幅（sanitizers issue #189）。它不是程序输出，也不是
		// 真实内存错误；过滤这三行，避免污染 stdout/stderr 比对。
		out = []byte(filterAsanFiberNoise(string(out)))
		stderrText = filterAsanFiberNoise(stderrText)
	}
	if ctx.Err() == context.DeadlineExceeded {
		return out, stderrText, fmt.Errorf("运行超时（%s，可能是死循环；NSOAR_TEST_TIMEOUT 秒可调）", timeout)
	}
	return out, stderrText, err
}

// filterAsanFiberNoise 去掉 ASan 对 Fiber longjmp 的已知误报横幅。
// memoryUnsoundness 识别「不是受控 panic，而是内存不安全」的运行失败。
//
// 这是「编译通过 ⇒ 安全」这条性质的检验点：panic 用例只允许**定义良好的
// 终止**（运行时主动打印 `[Nsoar Panic]` / `unhandled error:` 并退出 1）。
// 若输出里出现 ASan 报告或信号退出痕迹，说明编译器接受了某个程序、却生成
// 了会破坏内存的代码——这是 soundness 违例，必须让门禁失败，不能被
// 「非零退出 + 子串匹配」蒙混过关。
//
// 返回空串表示「不是内存错误」。
func memoryUnsoundness(out string) string {
	for _, marker := range []string{
		"ERROR: AddressSanitizer",
		"AddressSanitizer: heap-use-after-free",
		"AddressSanitizer: heap-buffer-overflow",
		"AddressSanitizer: stack-buffer-overflow",
		"AddressSanitizer: global-buffer-overflow",
		"AddressSanitizer: double-free",
		"AddressSanitizer: attempting free on address which was not malloc",
		"AddressSanitizer: SEGV",
		"AddressSanitizer: stack-overflow",
		"LeakSanitizer: detected memory leaks",
	} {
		if strings.Contains(out, marker) {
			return marker
		}
	}
	// 信号退出（Windows 下表现为 0xC0000005 访问违例等）。
	for _, marker := range []string{
		"EXCEPTION_ACCESS_VIOLATION",
		"0xc0000005",
		"0xC0000005",
		"SIGSEGV",
		"Segmentation fault",
	} {
		if strings.Contains(out, marker) {
			return marker
		}
	}
	return ""
}

func filterAsanFiberNoise(s string) string {
	if !strings.Contains(s, "__asan_handle_no_return") {
		return s
	}
	lines := strings.Split(s, "\n")
	kept := lines[:0]
	skipBanner := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.Contains(trimmed, "WARNING: ASan is ignoring requested __asan_handle_no_return") {
			skipBanner = true
			continue
		}
		if skipBanner && (strings.HasPrefix(trimmed, "False positive error reports may follow") ||
			strings.HasPrefix(trimmed, "For details see https://github.com/google/sanitizers/issues/189")) {
			continue
		}
		skipBanner = false
		kept = append(kept, line)
	}
	return strings.Join(kept, "\n")
}

// indent 每行加两个空格（测试报告排版）
// compilerCrash 识别编译器子进程的崩溃痕迹。返回空串表示正常（失败也是正常诊断）。
// 负例用例的 expect_error 只检查「编译失败 + 诊断子串」；若不单独拦截，
// 编译器 panic/段错误会被误当作合法负例。
func compilerCrash(out string, err error) string {
	for _, marker := range []string{
		"panic: ",
		"runtime: out of memory",
		"runtime: goroutine stack exceeds",
	} {
		if strings.Contains(out, marker) {
			return strings.TrimSpace(marker)
		}
	}
	if strings.Contains(out, "goroutine ") && strings.Contains(out, "[running]") {
		return "Go panic 栈"
	}
	if err != nil {
		// Windows：0xC0000005 访问违例 / 0xC00000FD 栈溢出，Go 以十进制打印。
		for _, status := range []string{
			"exit status 3221225477",
			"exit status 3221225725",
			"exit status -1073741819",
			"exit status -1073741571",
		} {
			if strings.Contains(err.Error(), status) {
				return status
			}
		}
	}
	return ""
}

func indent(s string) string {
	s = strings.TrimRight(s, "\n")
	if s == "" {
		return ""
	}
	lines := strings.Split(s, "\n")
	for i := range lines {
		lines[i] = "  " + lines[i]
	}
	return strings.Join(lines, "\n") + "\n"
}

// cleanAllAsanRuntimes 在整套测试结束后统一清理各用例目录里的 ASan 运行库。
// 必须等所有用例运行完毕才能删（运行期需要它们），因此不能放在单用例的
// defer 里（并发时会误删正在被其他用例加载的 DLL）。
func cleanAllAsanRuntimes(tests []testCase) {
	patterns := []string{"libclang_rt.asan_dynamic-*.dll", "libc++.dll",
		"libunwind.dll", "libwinpthread-1.dll"}
	seen := map[string]bool{}
	for _, t := range tests {
		dir := filepath.Dir(t.src)
		if seen[dir] {
			continue
		}
		seen[dir] = true
		for _, pat := range patterns {
			if m, err := filepath.Glob(filepath.Join(dir, pat)); err == nil {
				for _, p := range m {
					_ = os.Remove(p)
				}
			}
		}
	}
}

// ============================================================================
// 单元测试模式（--unit）：发现 *_test.nsr 中的 TestXxx() : bool
// ============================================================================

// parseUnitTestFuncs 从源码中提取 `fn TestXxx(...) : bool` 的测试函数名。
func parseUnitTestFuncs(src string) []string {
	var out []string
	seen := map[string]bool{}
	for _, line := range strings.Split(src, "\n") {
		t := strings.TrimSpace(line)
		if !strings.HasPrefix(t, "fn ") {
			continue
		}
		rest := strings.TrimPrefix(t, "fn ")
		i := strings.Index(rest, "(")
		if i <= 0 {
			continue
		}
		name := rest[:i]
		if !strings.HasPrefix(name, "Test") || !strings.Contains(t, ": bool") {
			continue
		}
		if seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	return out
}

func discoverUnitTests(root string) (map[string][]string, error) {
	dirs := map[string][]string{}
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() || !strings.HasSuffix(info.Name(), "_test.nsr") {
			return nil
		}
		data, rerr := os.ReadFile(path)
		if rerr != nil {
			return rerr
		}
		names := parseUnitTestFuncs(string(data))
		if len(names) == 0 {
			return nil
		}
		d := filepath.Dir(path)
		dirs[d] = append(dirs[d], names...)
		return nil
	})
	return dirs, err
}

func generateUnitTestMain(names []string) string {
	var body strings.Builder
	body.WriteString("// 由 `nsoar test --unit` 自动生成，测试结束即删除。\n")
	body.WriteString("package main\n\nimpt \"testing\"\nimpt \"os\"\n\nfn main()\n{\n")
	for _, n := range names {
		body.WriteString("\ttesting.Begin(\"" + n + "\")\n")
		body.WriteString("\tif " + n + "()\n\t{\n\t\ttesting.Pass(\"" + n + "\")\n\t}\n\telse\n\t{\n\t\ttesting.Fail(\"" + n + "\")\n\t}\n")
	}
	body.WriteString("\tos.Exit(testing.Finish())\n}\n")
	return body.String()
}

func runUnitTests(root string, opts options) error {
	groups, err := discoverUnitTests(root)
	if err != nil {
		return err
	}
	if len(groups) == 0 {
		return fmt.Errorf("目录 %s 中未找到单元测试（*_test.nsr 且含 `fn TestXxx() : bool`）", root)
	}
	var dirs []string
	for d := range groups {
		dirs = append(dirs, d)
	}
	sort.Strings(dirs)
	total, passed, failedDirs := 0, 0, 0
	for _, dir := range dirs {
		names := groups[dir]
		sort.Strings(names)
		uniq := names[:0]
		for i, n := range names {
			if i == 0 || n != names[i-1] {
				uniq = append(uniq, n)
			}
		}
		names = uniq
		total += len(names)
		genPath := filepath.Join(dir, "zz_nsoar_testmain.nsr")
		if werr := os.WriteFile(genPath, []byte(generateUnitTestMain(names)), 0644); werr != nil {
			return werr
		}
		dirAbs, _ := filepath.Abs(dir)
		exePath := filepath.Join(os.TempDir(), fmt.Sprintf("nsoar-unit-%d-%s.exe", time.Now().UnixNano(), filepath.Base(dirAbs)))
		args := []string{"build"}
		if opts.asan {
			args = append(args, "--asan")
		}
		args = append(args, dirAbs, "-o", exePath)
		cc := exec.Command(selfExe, args...)
		cout, cerr := cc.CombinedOutput()
		os.Remove(genPath)
		if cerr != nil {
			failedDirs++
			fmt.Printf("--- FAIL: %s（编译失败）\n%s\n", dir, indent(string(cout)))
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
		rc := exec.CommandContext(ctx, exePath)
		rout, rerr := rc.CombinedOutput()
		cancel()
		out := string(rout)
		fmt.Print(out)
		os.Remove(exePath)
		for _, n := range names {
			if strings.Contains(out, "--- PASS: "+n) {
				passed++
			}
		}
		if rerr != nil {
			failedDirs++
			if !strings.Contains(out, "--- FAIL:") {
				fmt.Printf("--- FAIL: %s（测试进程退出异常: %v）\n", dir, rerr)
			}
		}
	}
	fmt.Printf("===== unit: %d/%d 通过, %d 个目录失败 =====\n", passed, total, failedDirs)
	if passed != total || failedDirs > 0 {
		return fmt.Errorf("单元测试失败")
	}
	return nil
}

// splitSkip 解析 NSOAR_TEST_SKIP（逗号分隔的用例名子串）。
func splitSkip(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// skipMatch 判断用例名是否命中跳过列表（子串匹配，便于按目录跳过）。
//
// 另接受「分类前缀」写法：用例显示名是相对**本次扫描根目录**的路径，
// 所以 `nsoar test examples/test/conformance/esc` 时用例名是
// `90_cancel_in_cpu_loop`，而 CI 里按全量套件写的跳过项是
// `esc/90_cancel_in_cpu_loop`。若只做子串匹配，这种跳过在**按分类分别
// 调用**的场景（run_android_verify.sh / mobile 分片）会静默失效——实测
// android-full-2 明明设了 NSOAR_TEST_SKIP=esc/90_cancel_in_cpu_loop，
// 仍然去跑了该用例并超时失败。这里额外允许「pattern 以 /<用例名> 结尾」，
// 既是精确匹配最后一个路径段，又不会误伤同名前缀的其它用例。
func skipMatch(name string, patterns []string) bool {
	for _, p := range patterns {
		if strings.Contains(name, p) || strings.HasSuffix(p, "/"+name) {
			return true
		}
	}
	return false
}

// skipTargetMatch 判断用例的 .skip_target 是否命中当前目标。
// patterns 与 keys 均为子串匹配；命中时返回 (true, 说明)。
func skipTargetMatch(patterns, keys []string) (bool, string) {
	for _, p := range patterns {
		for _, k := range keys {
			if k != "" && strings.Contains(k, p) {
				return true, "skip_target=" + p
			}
		}
	}
	return false, ""
}
