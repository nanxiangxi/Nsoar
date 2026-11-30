//go:build windows

// Nsoar 三语言基准：一个文件覆盖构建、正确性、速度和内存。
//
// 用法（在仓库根目录执行）：
//
//	go run examples/bench/run_bench.go                  # 默认 7 轮，写性能报告.md
//	go run examples/bench/run_bench.go -rounds 3       # 快速验证
//	go run examples/bench/run_bench.go -only trees,matmul -rounds 5
//	go run examples/bench/run_bench.go -no-rs           # 没有 rustc 时
//	go run examples/bench/run_bench.go -keep            # 保留临时构建目录
//
// 覆盖内容：
//   - 17 个用例 × Nsoar/Go/Rust 三语言，交错运行，校验和必须一致；
//   - 时间：优先程序自报（time_ms/us/ms），无自报则用墙钟（报告中标 †）；
//   - 内存：Windows 进程峰值工作集（PeakWorkingSetSize），每轮记录取中位数；
//   - 构建：三语言各自编译，失败会在报告中标记；
//   - 保护：每个子进程有内存上限（默认 1024MB，编译 2048MB）与超时（默认 300s），
//     超限/超时会终止整个进程树并标记失败——替代手工 mguard。
//
// 本文件只依赖 Go 标准库；不依赖 Python。
package main

import (
	"bytes"
	"flag"
	"fmt"
	"io"
	"math"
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
	"syscall"
	"time"
	"unsafe"
)

type benchCase struct {
	Name     string
	Category string
	Rel      string // relative to examples/bench, without extension
	Args     string
	// Note 已知的模型/实现限制，渲染在报告「失败与说明」中。
	Note string
}

var cases = []benchCase{
	{"trees", "compute", "trees/trees", "", ""},
	{"mandel", "compute", "mandel/mandel", "", ""},
	{"int_loop", "compute", "compute/int_loop/int_loop", "1000000000", ""},
	{"matmul", "compute", "compute/matmul/matmul", "1000", ""},
	{"recursion", "compute", "compute/recursion/recursion", "35", ""},
	{"primes", "compute", "compute/primes/primes", "10000000", ""},
	{"sha256", "compute", "compute/sha256/sha256", "1048576 8", ""},
	{"brainfuck", "compute", "compute/brainfuck/brainfuck", "1000000", ""},
	{"channel", "concurrency", "concurrency/channel/channel", "1000000", ""},
	{"spsc", "concurrency", "concurrency/spsc/spsc", "1000000", ""},
	{"spawn_join", "concurrency", "concurrency/spawn_join/spawn_join", "200000", ""},
	{"many", "concurrency", "concurrency/many/many", "1000000", ""},
	{"longlived", "concurrency", "concurrency/longlived/longlived", "1000 1000 64", ""},
	{"idle", "concurrency", "concurrency/idle/idle", "100000", "Rust std 用「每任务一 OS 线程」表达并发；10 万个同时挂起的线程在 1024MB 上限下 OOM，即使放宽到 4GB 也会栈溢出/PoisonError，因此 Rust 无数据（线程模型限制，不是 harness 跳过）。Nsoar 的接收唤醒已从『每个值唤醒整条等待链』改为按值/批量唤醒（maxTasks）：idle 从约 330ms 降到约 250ms，已快于 Go；跨 worker 内核唤醒仍有进一步优化空间。"},
	{"hashmap", "data", "data/hashmap/hashmap", "2000000", ""},
	{"linkedlist", "data", "data/linkedlist/linkedlist", "1000000 10", ""},
	{"strings", "data", "data/strings/strings", "100000", ""},
}

var (
	rounds  = flag.Int("rounds", 7, "运行轮数")
	only    = flag.String("only", "", "只跑指定用例（逗号分隔）")
	outPath = flag.String("out", "", "报告输出路径（默认 examples/bench/性能报告.md）")
	noRust  = flag.Bool("no-rs", false, "跳过 Rust")
	keepTmp = flag.Bool("keep", false, "保留临时构建目录")
	memCap  = flag.Int64("mem-cap", 1024, "单次运行内存上限 MB")
)

// ---------------------------------------------------------------------------
// 进程运行：计时 + 峰值内存 + 超时/超内存终止进程树
// ---------------------------------------------------------------------------

var (
	psapi                    = syscall.NewLazyDLL("psapi.dll")
	procGetProcessMemoryInfo = psapi.NewProc("GetProcessMemoryInfo")
)

type processMemoryCounters struct {
	CB                         uint32
	PageFaultCount             uint32
	PeakWorkingSetSize         uintptr
	WorkingSetSize             uintptr
	QuotaPeakPagedPoolUsage    uintptr
	QuotaPagedPoolUsage        uintptr
	QuotaPeakNonPagedPoolUsage uintptr
	QuotaNonPagedPoolUsage     uintptr
	PagefileUsage              uintptr
	PeakPagefileUsage          uintptr
}

type safeBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *safeBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}
func (s *safeBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

type runResult struct {
	Wall       time.Duration
	PeakBytes  uint64
	Output     string
	ExitCode   int
	TimedOut   bool
	OOM        bool
	StartError string
}

func killTree(pid int) {
	_ = exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(pid)).Run()
}

// runLimited 运行一个子进程：统计墙钟、采样峰值工作集、超时/超内存时终止进程树。
func runLimited(exe string, args []string, dir string, timeout time.Duration, capBytes uint64) runResult {
	var out safeBuffer
	cmd := exec.Command(exe, args...)
	cmd.Dir = dir
	cmd.Stdout = &out
	cmd.Stderr = &out
	res := runResult{ExitCode: -1}
	start := time.Now()
	if err := cmd.Start(); err != nil {
		res.StartError = err.Error()
		return res
	}
	pid := cmd.Process.Pid
	var peak atomic.Uint64
	var oom atomic.Bool
	stop := make(chan struct{})
	sampleDone := make(chan struct{})
	go func() {
		defer close(sampleDone)
		t := time.NewTicker(2 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				h, err := syscall.OpenProcess(0x1000|0x0010, false, uint32(pid)) // QUERY_LIMITED_INFORMATION | VM_READ
				if err != nil {
					continue
				}
				var pmc processMemoryCounters
				pmc.CB = uint32(unsafe.Sizeof(pmc))
				r, _, _ := procGetProcessMemoryInfo.Call(uintptr(h), uintptr(unsafe.Pointer(&pmc)), uintptr(pmc.CB))
				syscall.CloseHandle(h)
				if r == 0 {
					continue
				}
				if uint64(pmc.PeakWorkingSetSize) > peak.Load() {
					peak.Store(uint64(pmc.PeakWorkingSetSize))
				}
				if capBytes > 0 && uint64(pmc.WorkingSetSize) > capBytes {
					if oom.CompareAndSwap(false, true) {
						killTree(pid)
					}
				}
			}
		}
	}()

	waitCh := make(chan error, 1)
	go func() { waitCh <- cmd.Wait() }()
	timer := time.NewTimer(timeout)
	select {
	case err := <-waitCh:
		res.Wall = time.Since(start)
		if err != nil {
			if ee, ok := err.(*exec.ExitError); ok {
				res.ExitCode = ee.ExitCode()
			}
		} else {
			res.ExitCode = 0
		}
	case <-timer.C:
		res.TimedOut = true
		killTree(pid)
		<-waitCh
		res.Wall = time.Since(start)
	}
	timer.Stop()
	close(stop)
	<-sampleDone
	res.PeakBytes = peak.Load()
	if oom.Load() {
		res.OOM = true
	}
	res.Output = out.String()
	return res
}

// ---------------------------------------------------------------------------
// 输出解析
// ---------------------------------------------------------------------------

var (
	reTimeKind = regexp.MustCompile(`(time_ms|us|ms)=(\d+)`)
	reSum      = regexp.MustCompile(`(?:sum|result|n|count|steps|total|totalLen)=(-?\d+)`)
	reN        = regexp.MustCompile(`(?:^|[^A-Za-z_])n=(\d+)`)
	reANSI     = regexp.MustCompile("\x1b\\[[0-9;]*m")
)

func parseSelfMS(out string) (float64, bool) {
	all := reTimeKind.FindAllStringSubmatch(out, -1)
	if len(all) == 0 {
		return 0, false
	}
	m := all[len(all)-1]
	v, err := strconv.ParseFloat(m[2], 64)
	if err != nil {
		return 0, false
	}
	if m[1] == "us" {
		return v / 1000.0, true
	}
	return v, true
}

func parseCheck(out, name string) string {
	if name == "many" {
		if m := reN.FindStringSubmatch(out); len(m) == 2 {
			return "n=" + m[1]
		}
	}
	all := reSum.FindAllStringSubmatch(out, -1)
	if len(all) == 0 {
		return ""
	}
	m := all[len(all)-1]
	return m[0]
}

// ---------------------------------------------------------------------------
// 构建与运行
// ---------------------------------------------------------------------------

type langRun struct {
	Times    []float64
	Walls    []float64
	Mems     []float64 // MB
	Checks   []string
	Fails    int
	FailNote string
	WallUsed bool // 有用例轮次没有自报时间，使用墙钟
	BuildErr string
}

type caseData struct {
	Spec benchCase
	Nsr, Go, Rs *langRun
}

func newLangRun() *langRun { return &langRun{} }

func (l *langRun) add(r runResult, name string, wallFallback bool) {
	if r.StartError != "" || r.TimedOut || r.OOM || r.ExitCode != 0 {
		l.Fails++
		if l.FailNote == "" {
			switch {
			case r.StartError != "":
				l.FailNote = "启动失败: " + r.StartError
			case r.TimedOut:
				l.FailNote = "超时（300s）"
			case r.OOM:
				l.FailNote = fmt.Sprintf("超过内存上限 %dMB", *memCap)
			default:
				last := ""
				for _, line := range strings.Split(strings.TrimSpace(r.Output), "\n") {
					if strings.TrimSpace(line) != "" {
						last = strings.TrimSpace(reANSI.ReplaceAllString(line, ""))
					}
				}
				l.FailNote = fmt.Sprintf("exit %d", r.ExitCode)
				if last != "" {
					l.FailNote += ": " + last
				}
			}
		}
		return
	}
	ms, ok := parseSelfMS(r.Output)
	if !ok {
		ms = float64(r.Wall) / float64(time.Millisecond)
		l.WallUsed = true
	}
	l.Times = append(l.Times, ms)
	l.Walls = append(l.Walls, float64(r.Wall)/float64(time.Millisecond))
	if r.PeakBytes > 0 {
		l.Mems = append(l.Mems, float64(r.PeakBytes)/(1024*1024))
	}
	l.Checks = append(l.Checks, parseCheck(r.Output, name))
}

func buildOne(label, exe string, args []string, root string, timeout time.Duration, capMB int64) string {
	r := runLimited(exe, args, root, timeout, uint64(capMB)*1024*1024)
	if r.StartError != "" {
		return label + ": " + r.StartError
	}
	if r.TimedOut {
		return label + ": 构建超时"
	}
	if r.OOM {
		return label + ": 构建超过内存上限"
	}
	if r.ExitCode != 0 {
		tail := strings.TrimSpace(r.Output)
		if len(tail) > 800 {
			tail = tail[len(tail)-800:]
		}
		return fmt.Sprintf("%s: exit %d\n%s", label, r.ExitCode, tail)
	}
	return ""
}

func main() {
	flag.Parse()
	if *rounds <= 0 {
		*rounds = 1
	}
	root, err := filepath.Abs(".")
	if err != nil {
		fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "Nsoar", "bin", "nsoar.exe")); err != nil {
		// 也从 examples/bench 目录内启动
		if r2, err2 := filepath.Abs(filepath.Join("..", "..")); err2 == nil {
			if _, err3 := os.Stat(filepath.Join(r2, "Nsoar", "bin", "nsoar.exe")); err3 == nil {
				root = r2
			}
		}
	}
	benchDir := filepath.Join(root, "examples", "bench")
	nsoar := filepath.Join(root, "Nsoar", "bin", "nsoar.exe")
	if _, err := os.Stat(nsoar); err != nil {
		fatal(fmt.Errorf("找不到编译器: %s（请在仓库根目录运行）", nsoar))
	}

	selected := map[string]bool{}
	if *only != "" {
		for _, s := range strings.Split(*only, ",") {
			selected[strings.TrimSpace(s)] = true
		}
	}
	var runCases []benchCase
	for _, c := range cases {
		if len(selected) == 0 || selected[c.Name] {
			runCases = append(runCases, c)
		}
	}
	if len(runCases) == 0 {
		fatal(fmt.Errorf("-only 没有匹配任何用例"))
	}

	tmp, err := os.MkdirTemp("", "nsoar-bench-")
	if err != nil {
		fatal(err)
	}
	if !*keepTmp {
		defer os.RemoveAll(tmp)
	} else {
		fmt.Printf("临时目录: %s\n", tmp)
	}

	hasGo := commandExists("go")
	hasRust := !*noRust && commandExists("rustc")
	fmt.Printf("构建: %d 个用例（Go=%v Rust=%v），临时目录 %s\n", len(runCases), hasGo, hasRust, tmp)

	data := make([]*caseData, 0, len(runCases))
	for _, c := range runCases {
		fmt.Printf("== build %s\n", c.Name)
		cd := &caseData{Spec: c, Nsr: newLangRun(), Go: newLangRun(), Rs: newLangRun()}
		nsrSrc := filepath.Join(benchDir, c.Rel+".nsr")
		nsrOut := filepath.Join(tmp, c.Name+".exe")
		if msg := buildOne("nsoar", nsoar, []string{"build", nsrSrc, "-o", nsrOut}, root, 300*time.Second, 2048); msg != "" {
			cd.Nsr.BuildErr = msg
			fmt.Println("  Nsoar 构建失败:")
			fmt.Println(indent(msg, "    "))
		}
		if hasGo {
			goSrc := filepath.Join(benchDir, c.Rel+".go")
			goOut := filepath.Join(tmp, c.Name+"_go.exe")
			if msg := buildOne("go", "go", []string{"build", "-o", goOut, goSrc}, root, 300*time.Second, 2048); msg != "" {
				cd.Go.BuildErr = msg
				fmt.Println("  Go 构建失败:")
				fmt.Println(indent(msg, "    "))
			}
		} else {
			cd.Go.BuildErr = "go 不可用"
		}
		if hasRust {
			rsSrc := filepath.Join(benchDir, c.Rel+".rs")
			rsOut := filepath.Join(tmp, c.Name+"_rs.exe")
			if msg := buildOne("rustc", "rustc", []string{"-O", rsSrc, "-o", rsOut}, root, 300*time.Second, 2048); msg != "" {
				cd.Rs.BuildErr = msg
				fmt.Println("  Rust 构建失败:")
				fmt.Println(indent(msg, "    "))
			}
		} else {
			cd.Rs.BuildErr = "rustc 不可用或已跳过"
		}
		data = append(data, cd)
	}

	capBytes := uint64(*memCap) * 1024 * 1024
	nsrArgs := func(c benchCase) []string { return strings.Fields(c.Args) }
	goArgs := func(c benchCase) []string {
		a := strings.Fields(c.Args)
		switch c.Name {
		case "channel", "spsc", "spawn_join":
			return append([]string{"-n"}, a...)
		}
		return a
	}
	rsArgs := func(c benchCase) []string { return strings.Fields(c.Args) }

	for round := 1; round <= *rounds; round++ {
		fmt.Printf("---- round %d/%d\n", round, *rounds)
		for _, cd := range data {
			if cd.Nsr.BuildErr == "" {
				exe := filepath.Join(tmp, cd.Spec.Name+".exe")
				cd.Nsr.add(runLimited(exe, nsrArgs(cd.Spec), root, 300*time.Second, capBytes), cd.Spec.Name, false)
			}
			if hasGo && cd.Go.BuildErr == "" {
				exe := filepath.Join(tmp, cd.Spec.Name+"_go.exe")
				cd.Go.add(runLimited(exe, goArgs(cd.Spec), root, 300*time.Second, capBytes), cd.Spec.Name, false)
			}
			if hasRust && cd.Rs.BuildErr == "" {
				exe := filepath.Join(tmp, cd.Spec.Name+"_rs.exe")
				cd.Rs.add(runLimited(exe, rsArgs(cd.Spec), root, 300*time.Second, capBytes), cd.Spec.Name, false)
			}
		}
	}

	report := renderReport(root, data, *rounds, *memCap, hasGo, hasRust)
	if *outPath == "" {
		*outPath = filepath.Join(benchDir, "性能报告.md")
	}
	if err := os.WriteFile(*outPath, []byte(report), 0o644); err != nil {
		fatal(err)
	}
	fmt.Print(report)
	fmt.Printf("\n报告已写入: %s\n", *outPath)
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "错误:", err)
	os.Exit(1)
}

func commandExists(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

func indent(s, prefix string) string {
	lines := strings.Split(s, "\n")
	for i := range lines {
		lines[i] = prefix + lines[i]
	}
	return strings.Join(lines, "\n")
}

// ---------------------------------------------------------------------------
// 统计与报告
// ---------------------------------------------------------------------------

func stats(xs []float64) (med, min, max float64, ok bool) {
	if len(xs) == 0 {
		return 0, 0, 0, false
	}
	a := append([]float64(nil), xs...)
	sort.Float64s(a)
	n := len(a)
	if n%2 == 1 {
		med = a[n/2]
	} else {
		med = (a[n/2-1] + a[n/2]) / 2
	}
	return med, a[0], a[n-1], true
}

func langMedian(l *langRun) (float64, bool) {
	m, _, _, ok := stats(l.Times)
	return m, ok
}
func memMedian(l *langRun) (float64, bool) {
	m, _, _, ok := stats(l.Mems)
	return m, ok
}

func fmtMS(v float64, ok bool, wall bool) string {
	if !ok {
		return "-"
	}
	s := fmt.Sprintf("%.1f", v)
	if wall {
		s += "†"
	}
	return s
}
func fmtMB(v float64, ok bool) string {
	if !ok {
		return "-"
	}
	return fmt.Sprintf("%.1f", v)
}

func ratio(a, b float64, ok bool) string {
	if !ok || b <= 0 {
		return "-"
	}
	return fmt.Sprintf("%.2fx", a/b)
}

func geoMean(vals []float64) (float64, bool) {
	if len(vals) == 0 {
		return 0, false
	}
	sum := 0.0
	for _, v := range vals {
		if v <= 0 {
			return 0, false
		}
		sum += math.Log(v)
	}
	return math.Exp(sum / float64(len(vals))), true
}

func checksumStatus(names ...string) string {
	n := 0
	first := ""
	for _, s := range names {
		if s == "" {
			continue
		}
		if n == 0 {
			first = s
		} else if s != first {
			return "MISMATCH"
		}
		n++
	}
	if n < 2 {
		return "-"
	}
	return "OK"
}

func renderReport(root string, data []*caseData, rounds int, capMB int64, hasGo, hasRust bool) string {
	var b strings.Builder
	now := time.Now().Format("2006-01-02 15:04:05")
	fmt.Fprintf(&b, "# Nsoar / Go / Rust 基准报告（%s）\n\n", now)
	fmt.Fprintf(&b, "- 环境：%s/%s，%d 个逻辑 CPU；Nsoar %s；Go %s；Rust %s\n",
		runtime.GOOS, runtime.GOARCH, runtime.NumCPU(), nsoarInfo(root), cmdVersion("go", "version"), cmdVersion("rustc", "--version"))
	fmt.Fprintf(&b, "- 方法：%d 个用例 × %d 轮，三语言交错运行；时间优先程序自报（无自报用墙钟，标 †）；内存为进程峰值工作集中位数；每例须校验和一致。\n", len(data), rounds)
	fmt.Fprintf(&b, "- 保护：单次运行上限 %d MB、超时 300s；超限/超时会终止进程树并记为失败。\n", capMB)
	fmt.Fprintln(&b, "- 复现：在仓库根目录执行 `go run examples/bench/run_bench.go`（可选 `-rounds N`、`-only 用例`、`-no-rs`）。\n")

	// 总览
	var fasterGo, equalGo, slowerGo, fasterRs, equalRs, slowerRs int
	var lessMemGo, sameMemGo, moreMemGo, lessMemRs, sameMemRs, moreMemRs int
	var ratioGo, ratioRs, mratioGo, mratioRs []float64
	const tol = 0.01 // ±1% 视为持平（进程/落核噪声）
	classify := func(r float64) int { // 1 优于对方，0 持平，-1 落后
		if r > 1+tol {
			return 1
		}
		if r < 1-tol {
			return -1
		}
		return 0
	}
	for _, cd := range data {
		n, okN := langMedian(cd.Nsr)
		if !okN {
			continue
		}
		if g, ok := langMedian(cd.Go); ok {
			ratioGo = append(ratioGo, g/n)
			switch classify(g / n) {
			case 1:
				fasterGo++
			case 0:
				equalGo++
			default:
				slowerGo++
			}
		}
		if r, ok := langMedian(cd.Rs); ok {
			ratioRs = append(ratioRs, r/n)
			switch classify(r / n) {
			case 1:
				fasterRs++
			case 0:
				equalRs++
			default:
				slowerRs++
			}
		}
		if nm, ok := memMedian(cd.Nsr); ok {
			if gm, ok := memMedian(cd.Go); ok {
				mratioGo = append(mratioGo, gm/nm)
				switch classify(gm / nm) {
				case 1:
					lessMemGo++
				case 0:
					sameMemGo++
				default:
					moreMemGo++
				}
			}
			if rm, ok := memMedian(cd.Rs); ok {
				mratioRs = append(mratioRs, rm/nm)
				switch classify(rm / nm) {
				case 1:
					lessMemRs++
				case 0:
					sameMemRs++
				default:
					moreMemRs++
				}
			}
		}
	}
	fmt.Fprintln(&b, "## 总览\n")
	fmt.Fprintln(&b, "> 容差 ±1%：比值在 [0.99, 1.01] 内记为持平；速度/内存比值 >1 表示 Nsoar 更快/更省。\n")
	fmt.Fprintln(&b, "| 指标 | vs Go | vs Rust |")
	fmt.Fprintln(&b, "|---|---:|---:|")
	fmt.Fprintf(&b, "| 时间：快于 / 持平 / 慢于 | %d / %d / %d | %d / %d / %d |\n",
		fasterGo, equalGo, slowerGo, fasterRs, equalRs, slowerRs)
	if g, ok := geoMean(ratioGo); ok {
		fmt.Fprintf(&b, "| 速度几何平均（对方/Nsoar） | %.2fx | %s |\n", g, geoStr(ratioRs))
	} else {
		fmt.Fprintf(&b, "| 速度几何平均（对方/Nsoar） | - | %s |\n", geoStr(ratioRs))
	}
	fmt.Fprintf(&b, "| 内存：更省 / 持平 / 更多 | %d / %d / %d | %d / %d / %d |\n",
		lessMemGo, sameMemGo, moreMemGo, lessMemRs, sameMemRs, moreMemRs)
	if g, ok := geoMean(mratioGo); ok {
		fmt.Fprintf(&b, "| 内存几何平均（对方/Nsoar） | %.2fx | %s |\n", g, geoStr(mratioRs))
	} else {
		fmt.Fprintf(&b, "| 内存几何平均（对方/Nsoar） | - | %s |\n", geoStr(mratioRs))
	}
	fmt.Fprintf(&b, "\n")

	fmt.Fprintln(&b, "## 详细结果\n")
	fmt.Fprintln(&b, "| 类别 | 用例 | Nsoar ms | Go ms | Rust ms | vs Go | vs Rust | Nsoar MB | Go MB | Rust MB | 内存 vs Go | 内存 vs Rust | 校验和 |")
	fmt.Fprintln(&b, "|---|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---|")
	for _, cd := range data {
		n, okN := langMedian(cd.Nsr)
		g, okG := langMedian(cd.Go)
		r, okR := langMedian(cd.Rs)
		nm, okNM := memMedian(cd.Nsr)
		gm, okGM := memMedian(cd.Go)
		rm, okRM := memMedian(cd.Rs)
		checks := checksumStatus(lastCheck(cd.Nsr), lastCheck(cd.Go), lastCheck(cd.Rs))
		fail := ""
		if cd.Nsr.Fails > 0 || (hasGo && cd.Go.Fails > 0) || (hasRust && cd.Rs.Fails > 0) {
			fail = " FAIL"
		}
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %s | %s | %s | %s | %s | %s | %s | %s%s |\n",
			cd.Spec.Category, cd.Spec.Name,
			fmtMS(n, okN, cd.Nsr.WallUsed), fmtMS(g, okG, cd.Go.WallUsed), fmtMS(r, okR, cd.Rs.WallUsed),
			ratio(g, n, okG && okN), ratio(r, n, okR && okN),
			fmtMB(nm, okNM), fmtMB(gm, okGM), fmtMB(rm, okRM),
			ratio(gm, nm, okGM && okNM), ratio(rm, nm, okRM && okNM),
			checks, fail)
	}
	fmt.Fprintln(&b)

	// 失败与说明
	var notes []string
	for _, cd := range data {
		if cd.Nsr.BuildErr != "" {
			notes = append(notes, fmt.Sprintf("- `%s` Nsoar 构建失败：%s", cd.Spec.Name, firstLine(cd.Nsr.BuildErr)))
		}
		if hasGo && cd.Go.BuildErr != "" && cd.Go.BuildErr != "go 不可用" {
			notes = append(notes, fmt.Sprintf("- `%s` Go 构建失败：%s", cd.Spec.Name, firstLine(cd.Go.BuildErr)))
		}
		if hasRust && cd.Rs.BuildErr != "" && cd.Rs.BuildErr != "rustc 不可用或已跳过" {
			notes = append(notes, fmt.Sprintf("- `%s` Rust 构建失败：%s", cd.Spec.Name, firstLine(cd.Rs.BuildErr)))
		}
		if cd.Nsr.Fails > 0 {
			notes = append(notes, fmt.Sprintf("- `%s` Nsoar 运行失败 %d 次：%s", cd.Spec.Name, cd.Nsr.Fails, cd.Nsr.FailNote))
		}
		if hasGo && cd.Go.Fails > 0 {
			notes = append(notes, fmt.Sprintf("- `%s` Go 运行失败 %d 次：%s", cd.Spec.Name, cd.Go.Fails, cd.Go.FailNote))
		}
		if hasRust && cd.Rs.Fails > 0 {
			notes = append(notes, fmt.Sprintf("- `%s` Rust 运行失败 %d 次：%s", cd.Spec.Name, cd.Rs.Fails, cd.Rs.FailNote))
		}
		if checksumStatus(lastCheck(cd.Nsr), lastCheck(cd.Go), lastCheck(cd.Rs)) == "MISMATCH" {
			notes = append(notes, fmt.Sprintf("- `%s` 校验和不一致：Nsoar=%s Go=%s Rust=%s", cd.Spec.Name, lastCheck(cd.Nsr), lastCheck(cd.Go), lastCheck(cd.Rs)))
		}
		if cd.Spec.Note != "" {
			notes = append(notes, fmt.Sprintf("- `%s` 已知限制：%s", cd.Spec.Name, cd.Spec.Note))
		}
	}
	fmt.Fprintln(&b, "## 失败与说明\n")
	if len(notes) == 0 {
		fmt.Fprintln(&b, "- 无。所有语言构建成功、运行成功、校验和一致。")
	} else {
		for _, n := range notes {
			fmt.Fprintln(&b, n)
		}
	}
	fmt.Fprintln(&b)
	fmt.Fprintln(&b, "## 口径说明\n")
	fmt.Fprintln(&b, "- 时间：优先程序自报的 `time_ms` / `us` / `ms`；没有自报的用例用墙钟（†），包含进程启动与运行时初始化。")
	fmt.Fprintln(&b, "- 内存：Windows `PeakWorkingSetSize`（进程峰值工作集，含运行时/启动开销），每轮取一次，跨轮取中位数。")
	fmt.Fprintln(&b, "- 校验和：取输出中最后一个 `sum/result/n/count/steps/total/totalLen`；`many` 只比较 `n`（Go/Rust 的 sum 输出口径不同）。")
	fmt.Fprintln(&b, "- 这是编译器的端到端基准，不是微基准；热点分析请用 `docs/开发流程/性能分析-*.md` 的专项探针。")
	return b.String()
}

func geoStr(vals []float64) string {
	if g, ok := geoMean(vals); ok {
		return fmt.Sprintf("%.2fx", g)
	}
	return "-"
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

func lastCheck(l *langRun) string {
	if len(l.Checks) == 0 {
		return ""
	}
	return l.Checks[len(l.Checks)-1]
}

// wallUsed 已由 langRun.WallUsed 在采样时记录，报告按语言逐格标注 †。

func cmdVersion(name string, args ...string) string {
	out, err := exec.Command(name, args...).Output()
	if err != nil {
		return "不可用"
	}
	s := strings.TrimSpace(reANSI.ReplaceAllString(string(out), ""))
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return s
}

func nsoarInfo(root string) string {
	exe := filepath.Join(root, "Nsoar", "bin", "nsoar.exe")
	out, err := exec.Command(exe, "env").Output()
	if err != nil {
		return "不可用"
	}
	s := reANSI.ReplaceAllString(string(out), "")
	ver, target, clang := "", "", ""
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "version:"):
			ver = strings.TrimSpace(strings.TrimPrefix(line, "version:"))
		case strings.HasPrefix(line, "target:"):
			target = strings.TrimSpace(strings.TrimPrefix(line, "target:"))
		case strings.HasPrefix(line, "clang_version:"):
			clang = strings.TrimSpace(strings.TrimPrefix(line, "clang_version:"))
		}
	}
	return fmt.Sprintf("v%s (%s, clang %s)", ver, target, clang)
}

// 保持 io 导入（safeBuffer 实现时可能用到，显式引用避免误删）。
var _ io.Writer = (*safeBuffer)(nil)
