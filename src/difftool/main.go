package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"Nsoar/core"
	"Nsoar/lexer"
	"Nsoar/parser"
)

func main() {
	args := os.Args[1:]
	verbose := false
	var root string
	for _, a := range args {
		if a == "-v" {
			verbose = true
		} else {
			root = a
		}
	}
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
		prog, diags := parser.Parse(toks, f)
		_ = prog
		errs := 0
		if diags != nil {
			for _, d := range diags.All() {
				if d.Severity == core.SevError {
					errs++
				}
			}
		}
		rel := strings.ReplaceAll(f, "\\", "/")
		fmt.Fprintf(out, "%s\t%d\n", rel, errs)
		if verbose && diags != nil {
			for _, d := range diags.All() {
				fmt.Fprintf(os.Stderr, "  %d:%d %s\n", d.Pos.Line, d.Pos.Column, d.Message)
			}
		}
	}
}
