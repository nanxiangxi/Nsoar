package module

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMatchExclude(t *testing.T) {
	cases := []struct {
		path     string
		patterns []string
		want     bool
	}{
		{"testdata/a.nsr", []string{"testdata/**"}, true},
		{"testdata/deep/a.nsr", []string{"testdata/**"}, true},
		{"testdata", []string{"testdata/**"}, false},
		{"src/testdata/a.nsr", []string{"testdata/**"}, false},
		{"main.tmp", []string{"*.tmp"}, true},
		{"sub/main.tmp", []string{"*.tmp"}, false},
		{"vendor/x/y.nsr", []string{"vendor/**"}, true},
		{"vendor", []string{"vendor/**"}, false},
		{"a/b/c.nsr", []string{"a/*/c.nsr"}, true},
		{"a/b/d/c.nsr", []string{"a/*/c.nsr"}, false},
		{"a/x.nsr", []string{"a/*.nsr"}, true},
		{"a/xy.nsr", []string{"a/?.nsr"}, false},
		{"a/x.nsr", []string{"a/?.nsr"}, true},
		{"any/thing.nsr", []string{"**/*.nsr"}, true},
		{"thing.nsr", []string{"**/*.nsr"}, true},
	}
	for _, c := range cases {
		if got := MatchExclude(c.path, c.patterns); got != c.want {
			t.Errorf("MatchExclude(%q, %v) = %v, want %v", c.path, c.patterns, got, c.want)
		}
	}
}

func TestEvalBuildExpr(t *testing.T) {
	linux := Target{OS: "linux", Arch: "amd64"}
	windows := Target{OS: "windows", Arch: "amd64"}
	arm := Target{OS: "darwin", Arch: "arm64"}

	cases := []struct {
		expr   string
		target Target
		want   bool
	}{
		{"linux", linux, true},
		{"linux", windows, false},
		{"!windows", linux, true},
		{"!windows", windows, false},
		{"linux && amd64", linux, true},
		{"linux && arm64", linux, false},
		{"windows || darwin", arm, true},
		{"unix", linux, true},
		{"unix", windows, false},
		{"(linux || windows) && amd64", windows, true},
		{"!(linux || windows)", arm, true},
		{"macos", arm, true},
	}
	for _, c := range cases {
		got, err := EvalBuildExpr(c.expr, c.target)
		if err != nil {
			t.Errorf("EvalBuildExpr(%q, %s): %v", c.expr, c.target, err)
			continue
		}
		if got != c.want {
			t.Errorf("EvalBuildExpr(%q, %s) = %v, want %v", c.expr, c.target, got, c.want)
		}
	}

	for _, bad := range []string{"", "linux &&", "linux &", "(linux", "unknownos", "linux amd64"} {
		if _, err := EvalBuildExpr(bad, linux); err == nil {
			t.Errorf("EvalBuildExpr(%q) 应失败", bad)
		}
	}
}

func TestFileBuildTags(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	tagged := write("a.nsr", "// 普通注释\n//build: linux\n//build: amd64\npackage a\n")
	tags, err := FileBuildTags(tagged)
	if err != nil {
		t.Fatal(err)
	}
	if len(tags) != 2 || tags[0] != "linux" || tags[1] != "amd64" {
		t.Errorf("tags = %v", tags)
	}
	match, _, err := FileMatchesTarget(tagged, Target{OS: "linux", Arch: "amd64"})
	if err != nil || !match {
		t.Errorf("linux/amd64: match=%v err=%v", match, err)
	}
	match, expr, err := FileMatchesTarget(tagged, Target{OS: "windows", Arch: "amd64"})
	if err != nil || match || expr != "linux" {
		t.Errorf("windows: match=%v expr=%q err=%v", match, expr, err)
	}

	// package 之后的标记不算文件头
	plain := write("b.nsr", "package b\n//build: windows\n")
	if tags, _ := FileBuildTags(plain); len(tags) != 0 {
		t.Errorf("package 后的标记不应被识别: %v", tags)
	}
}

func TestCollectPackageFiles(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.nsr"), []byte("package a\n"), 0644)
	os.WriteFile(filepath.Join(dir, "b.nsr"), []byte("//build: windows\npackage a\n"), 0644)
	os.WriteFile(filepath.Join(dir, "c.txt"), []byte("x"), 0644)
	os.MkdirAll(filepath.Join(dir, "sub"), 0755)

	files, err := CollectPackageFiles(dir, PackageFileFilter{Target: Target{OS: "linux", Arch: "amd64"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || filepath.Base(files[0]) != "a.nsr" {
		t.Errorf("files = %v", files)
	}

	files, err = CollectPackageFiles(dir, PackageFileFilter{Target: Target{OS: "windows", Arch: "amd64"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 {
		t.Errorf("windows files = %v", files)
	}

	// excludes 相对项目根
	files, err = CollectPackageFiles(dir, PackageFileFilter{
		Target:   Target{OS: "windows", Arch: "amd64"},
		RootDir:  dir,
		Excludes: []string{"*.nsr"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 0 {
		t.Errorf("excluded files = %v", files)
	}
}

func TestCollectSourceFilesSkipsPkg(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "main"), 0755)
	os.MkdirAll(filepath.Join(root, "pkg", "deps", "x"), 0755)
	os.MkdirAll(filepath.Join(root, ".hidden"), 0755)
	os.WriteFile(filepath.Join(root, "main", "main.nsr"), []byte("package main\n"), 0644)
	os.WriteFile(filepath.Join(root, "pkg", "deps", "x", "x.nsr"), []byte("package x\n"), 0644)
	os.WriteFile(filepath.Join(root, ".hidden", "h.nsr"), []byte("package h\n"), 0644)

	files, err := CollectSourceFiles(root, PackageFileFilter{Target: DefaultTarget()})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || filepath.Base(files[0]) != "main.nsr" {
		t.Errorf("files = %v", files)
	}
}
