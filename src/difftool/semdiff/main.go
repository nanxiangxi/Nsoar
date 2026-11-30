package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"Nsoar/core"
	"Nsoar/lexer"
	"Nsoar/module"
	"Nsoar/parser"
	"Nsoar/semantic"
)

// semanticdiff 对目录下每个 .nsr 文件跑「解析 + 语义分析」，
// 输出「路径\t语义错误数」（仅计 SevError，含 parse+semantic 全部错误）。
// 与自举 tests/semanticdiff 对照，作为语义层对齐的客观标尺。
func main() {
	root := os.Args[1]
	var files []string
	if strings.HasSuffix(root, ".nsr") {
		files = []string{root}
	} else {
		filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
			if err != nil || info.IsDir() {
				return nil
			}
			if strings.HasSuffix(p, ".nsr") {
				files = append(files, p)
			}
			return nil
		})
	}
	sort.Strings(files)
	out := os.Stdout
	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			fmt.Fprintf(out, "READERR %s\n", f)
			continue
		}
		toks := lexer.Tokenize(string(src), f)
		prog, pdiags := parser.Parse(toks, f)
		perr := 0
		if pdiags != nil {
			for _, d := range pdiags.All() {
				if d.Severity == core.SevError {
					perr++
				}
			}
		}
		serr := 0
		if prog != nil && perr == 0 {
			loader := module.NewStandaloneLoader(f, module.LoaderOptions{})
			a := semantic.NewAnalyzer(f)
			a.SetPackageLoader(loader)
			_, _, sdiags := a.Analyze(prog)
			if sdiags != nil {
				for _, d := range sdiags.All() {
					if d.Severity == core.SevError {
						serr++
					}
				}
			}
		}
		rel := strings.ReplaceAll(f, "\\", "/")
		// 总错误数 = parse + semantic（与自举总口径一致）
		fmt.Fprintf(out, "%s\t%d\n", rel, perr+serr)
	}
}
