// Nsoar 性能门禁（CI 用，Linux/macOS）。
//
// 与 run_bench.go（Windows 全量报告）不同：这里只跑固定子集，在同一台机器上
// 与 Go（以及可选的 Rust）实现**交错运行**取中位数，按比值判定，避免绝对
// 时间受 CI 机器性能影响。任何校验和不一致、构建/运行失败、或比值超限都会
// 以非零码退出。
//
// 用法（仓库根目录）：
//
//	go run examples/bench/ci_bench.go -rounds 3
//	go run examples/bench/ci_bench.go -only trees,int_loop -max-vs-go 1.5
package main

import (
	"bytes"
	"flag"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

type benchCase struct {
	Name string
	Rel  string
	Args string
}

var defaultCases = []benchCase{
	{"trees", "trees/trees", ""},
	{"int_loop", "compute/int_loop/int_loop", "1000000000"},
	{"recursion", "compute/recursion/recursion", "35"},
	{"primes", "compute/primes/primes", "10000000"},
	{"hashmap", "data/hashmap/hashmap", "2000000"},
	{"strings", "data/strings/strings", "100000"},
	// 并发路径：通道 acquire/release 与 SPSC 快路径改动必须进入性能门禁。
	{"channel", "concurrency/channel/channel", "1000000"},
	{"spsc", "concurrency/spsc/spsc", "1000000"},
}

var (
	rounds     = flag.Int("rounds", 3, "每个语言运行轮数（取中位数）")
	only       = flag.String("only", "", "只跑指定用例（逗号分隔）")
	skip       = flag.String("skip", "", "跳过指定用例（逗号分隔，用于已知平台限制）")
	rootFlag   = flag.String("root", ".", "仓库根目录")
	nsoarFlag  = flag.String("nsoar", "", "nsoar 可执行文件（默认自动查找 Nsoar/bin/nsoar）")
	maxGo      = flag.Float64("max-vs-go", 1.40, "单例 Nsoar/Go 时间比上限（Go ≥50ms 的用例）")
	maxRust    = flag.Float64("max-vs-rust", 1.60, "单例 Nsoar/Rust 时间比上限")
	maxGeo     = flag.Float64("max-geo", 1.20, "Nsoar/Go 几何平均比值上限")
	noRust     = flag.Bool("no-rs", false, "跳过 Rust")
	smallRatio = flag.Float64("max-small", 2.00, "Go <50ms 的小用例允许的比值上限（启动噪声）")
)

var reANSI = regexp.MustCompile("\x1b\\[[0-9;]*m")

// 并发基准把 n/ms/sum 打在同一行；ms 是计时，比较校验和时必须剔除。
var reMs = regexp.MustCompile(`\bms=[0-9]+`)

type langRun struct {
	times    []float64
	checksum string
	err      string
}

func (l *langRun) median() float64 {
	if len(l.times) == 0 {
		return 0
	}
	s := append([]float64(nil), l.times...)
	sort.Float64s(s)
	return s[len(s)/2]
}

func checksumOf(out string) string {
	lines := strings.Split(reANSI.ReplaceAllString(out, ""), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" || !strings.Contains(line, "=") {
			continue
		}
		if strings.Contains(line, "time_ms=") || strings.Contains(line, "time_us=") ||
			strings.Contains(line, "us=") {
			continue
		}
		return reMs.ReplaceAllString(line, "ms=*")
	}
	return ""
}

func runOnce(exe string, args []string, dir string) (float64, string, string) {
	cmd := exec.Command(exe, args...)
	cmd.Dir = dir
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	start := time.Now()
	err := cmd.Run()
	ms := float64(time.Since(start)) / float64(time.Millisecond)
	if err != nil {
		return ms, out.String(), err.Error()
	}
	return ms, out.String(), ""
}

func build(label string, dir string, name string, args ...string) string {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		tail := strings.TrimSpace(out.String())
		if len(tail) > 1200 {
			tail = tail[len(tail)-1200:]
		}
		return fmt.Sprintf("%s 构建失败: %v\n%s", label, err, tail)
	}
	return ""
}

func findNsoar(root string) string {
	if *nsoarFlag != "" {
		return *nsoarFlag
	}
	cands := []string{
		filepath.Join(root, "Nsoar", "bin", "nsoar"),
		filepath.Join(root, "Nsoar", "bin", "nsoar.exe"),
		filepath.Join(root, "nsoar"),
		filepath.Join(root, "nsoar.exe"),
	}
	for _, c := range cands {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c
		}
	}
	return "nsoar"
}

func haveRust() bool {
	_, err := exec.LookPath("rustc")
	return err == nil
}

func main() {
	flag.Parse()
	root, err := filepath.Abs(*rootFlag)
	if err != nil {
		fmt.Println("无效 root:", err)
		os.Exit(2)
	}
	benchDir := filepath.Join(root, "examples", "bench")
	nsoar := findNsoar(root)
	if _, err := os.Stat(nsoar); err != nil {
		fmt.Printf("找不到 nsoar 可执行文件: %s（先构建编译器）\n", nsoar)
		os.Exit(2)
	}
	cases := defaultCases
	if *skip != "" {
		skipSet := map[string]bool{}
		for _, n := range strings.Split(*skip, ",") {
			skipSet[strings.TrimSpace(n)] = true
		}
		var kept []benchCase
		for _, c := range cases {
			if !skipSet[c.Name] {
				kept = append(kept, c)
			}
		}
		if n := len(cases) - len(kept); n > 0 {
			fmt.Printf("跳过 %d 个用例: %s\n", n, strings.TrimSpace(*skip))
		}
		cases = kept
	}
	if *only != "" {
		var picked []benchCase
		set := map[string]bool{}
		for _, n := range strings.Split(*only, ",") {
			set[strings.TrimSpace(n)] = true
		}
		for _, c := range cases {
			if set[c.Name] {
				picked = append(picked, c)
			}
		}
		cases = picked
	}
	if len(cases) == 0 {
		fmt.Println("没有选中的用例")
		os.Exit(2)
	}
	useRust := !*noRust && haveRust()
	fmt.Printf("性能门禁: %d 用例 × %d 轮，Go/Rust 对照，Nsoar=%s\n", len(cases), *rounds, nsoar)
	if !useRust {
		fmt.Println("提示: 未找到 rustc，跳过 Rust 对照")
	}

	tmp, err := os.MkdirTemp("", "nsoar-ci-bench-")
	if err != nil {
		fmt.Println("创建临时目录失败:", err)
		os.Exit(2)
	}
	defer os.RemoveAll(tmp)
	ext := ""
	if strings.HasSuffix(strings.ToLower(nsoar), ".exe") {
		ext = ".exe"
	}

	type built struct {
		spec   benchCase
		nsrExe string
		goExe  string
		rsExe  string
		args   []string
		nsr    langRun
		goRun  langRun
		rsRun  langRun
	}
	var all []*built
	failed := false
	for _, c := range cases {
		b := &built{spec: c, args: strings.Fields(c.Args)}
		nsrOut := filepath.Join(tmp, c.Name+"-nsoar"+ext)
		if msg := build("nsoar:"+c.Name, root, nsoar,
			"build", "-o", nsrOut, filepath.Join("examples", "bench", c.Rel+".nsr")); msg != "" {
			fmt.Println(msg)
			failed = true
			continue
		}
		b.nsrExe = nsrOut
		goOut := filepath.Join(tmp, c.Name+"-go"+ext)
		if msg := build("go:"+c.Name, root, "go",
			"build", "-o", goOut, filepath.Join("examples", "bench", c.Rel+".go")); msg != "" {
			fmt.Println(msg)
			failed = true
			continue
		}
		b.goExe = goOut
		if useRust {
			rsOut := filepath.Join(tmp, c.Name+"-rust"+ext)
			if msg := build("rust:"+c.Name, root, "rustc",
				"-O", "-o", rsOut, filepath.Join("examples", "bench", c.Rel+".rs")); msg != "" {
				fmt.Println(msg)
				failed = true
				continue
			}
			b.rsExe = rsOut
		}
		all = append(all, b)
	}
	if failed {
		os.Exit(1)
	}

	// 预热（编译/文件缓存），不计入
	for _, b := range all {
		runOnce(b.nsrExe, b.args, benchDir)
		runOnce(b.goExe, b.args, benchDir)
		if useRust {
			runOnce(b.rsExe, b.args, benchDir)
		}
	}

	for r := 0; r < *rounds; r++ {
		for _, b := range all {
			for _, item := range []struct {
				exe string
				dst *langRun
			}{
				{b.nsrExe, &b.nsr}, {b.goExe, &b.goRun}, {b.rsExe, &b.rsRun},
			} {
				if item.exe == "" {
					continue
				}
				ms, out, err := runOnce(item.exe, b.args, benchDir)
				if err != "" {
					item.dst.err = err
					continue
				}
				cs := checksumOf(out)
				if item.dst.checksum == "" {
					item.dst.checksum = cs
				} else if cs != item.dst.checksum {
					item.dst.err = "校验和漂移: " + cs
				}
				item.dst.times = append(item.dst.times, ms)
			}
		}
	}

	fmt.Printf("\n%-10s %12s %12s %12s %10s %10s  %s\n",
		"case", "nsoar(ms)", "go(ms)", "rust(ms)", "nsoar/go", "nsoar/rs", "checksum")
	var ratios []float64
	violations := []string{}
	for _, b := range all {
		rowErr := ""
		if b.nsr.err != "" {
			rowErr = "nsoar: " + b.nsr.err
		}
		if b.goRun.err != "" {
			rowErr = "go: " + b.goRun.err
		}
		if useRust && b.rsRun.err != "" {
			rowErr = "rust: " + b.rsRun.err
		}
		if rowErr == "" && (b.nsr.checksum == "" || b.goRun.checksum == "") {
			rowErr = "空校验和"
		}
		if rowErr == "" && b.nsr.checksum != b.goRun.checksum {
			rowErr = fmt.Sprintf("校验和不一致 nsoar=%q go=%q", b.nsr.checksum, b.goRun.checksum)
		}
		if rowErr == "" && useRust && b.rsRun.checksum != "" && b.rsRun.checksum != b.goRun.checksum {
			rowErr = fmt.Sprintf("校验和不一致 rust=%q go=%q", b.rsRun.checksum, b.goRun.checksum)
		}
		nms := b.nsr.median()
		gms := b.goRun.median()
		rms := b.rsRun.median()
		rg := 0.0
		rr := 0.0
		if gms > 0 {
			rg = nms / gms
		}
		if rms > 0 {
			rr = nms / rms
		}
		rgs, rrs := "-", "-"
		if rg > 0 {
			rgs = fmt.Sprintf("%.2fx", rg)
		}
		if rr > 0 {
			rrs = fmt.Sprintf("%.2fx", rr)
		}
		cs := b.nsr.checksum
		if rowErr != "" {
			cs = "FAIL: " + rowErr
			violations = append(violations, b.spec.Name+": "+rowErr)
		}
		fmt.Printf("%-10s %12.1f %12.1f %12.1f %10s %10s  %s\n",
			b.spec.Name, nms, gms, rms, rgs, rrs, cs)
		if rowErr != "" {
			continue
		}
		if rg > 0 {
			ratios = append(ratios, rg)
			limit := *maxGo
			if gms < 50 {
				limit = *smallRatio
			}
			if rg > limit {
				violations = append(violations,
					fmt.Sprintf("%s: Nsoar/Go %.2fx > %.2fx", b.spec.Name, rg, limit))
			}
		}
		if rr > 0 && rr > *maxRust {
			violations = append(violations,
				fmt.Sprintf("%s: Nsoar/Rust %.2fx > %.2fx", b.spec.Name, rr, *maxRust))
		}
	}

	if len(ratios) > 0 {
		// 几何平均
		prod := 1.0
		for _, r := range ratios {
			prod *= r
		}
		geo := math.Pow(prod, 1.0/float64(len(ratios)))
		fmt.Printf("\nNsoar/Go 几何平均: %.2fx（上限 %.2fx）\n", geo, *maxGeo)
		if geo > *maxGeo {
			violations = append(violations,
				fmt.Sprintf("几何平均 %.2fx > %.2fx", geo, *maxGeo))
		}
	}

	if len(violations) > 0 {
		fmt.Println("\n性能门禁失败:")
		for _, v := range violations {
			fmt.Println("  -", v)
		}
		os.Exit(1)
	}
	fmt.Println("\n性能门禁通过")
}
