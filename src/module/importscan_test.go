package module

import (
	"path/filepath"
	"strings"
	"testing"
)

func setupScanProject(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "nsoar.mod"), `name = "demo"
version = "0.1.0"

[dependencies]
"ext/lib" = "1.0.0"
`)
	mustWrite(t, filepath.Join(root, "pkg", "std", "fmt", "1.0.0", "fmt.nsr"), "package fmt\n")
	mustWrite(t, filepath.Join(root, "pkg", "deps", "ext", "lib", "1.0.0", "lib.nsr"), "package lib\n")
	mustWrite(t, filepath.Join(root, "main.nsr"), `package main
import "fmt"
import "demo/util"
fn main()
{
    fmt.Println(util.Name())
}
`)
	mustWrite(t, filepath.Join(root, "util", "util.nsr"), `package util
import "demo/util/deep"
fn Name() : string
{
    r> deep.Name()
}
`)
	mustWrite(t, filepath.Join(root, "util", "deep", "deep.nsr"), `package deep
fn Name() : string
{
    r> "deep"
}
`)
	// 排除目录
	mustWrite(t, filepath.Join(root, "testdata", "bad.nsr"), "package bad\n")
	mustWrite(t, filepath.Join(root, "nsoar.mod"), `name = "demo"
version = "0.1.0"

[dependencies]
"ext/lib" = "1.0.0"

[excludes]
"testdata/**"
`)
	return root
}

func TestScanFileDecls(t *testing.T) {
	root := setupScanProject(t)
	decl, err := ScanFileDecls(filepath.Join(root, "main.nsr"))
	if err != nil {
		t.Fatal(err)
	}
	if decl.Package != "main" {
		t.Errorf("package = %q", decl.Package)
	}
	if len(decl.Imports) != 2 || decl.Imports[0].Path != "fmt" || decl.Imports[1].Path != "demo/util" {
		t.Errorf("imports = %+v", decl.Imports)
	}
	if decl.Imports[1].Line != 3 {
		t.Errorf("import line = %d", decl.Imports[1].Line)
	}
}

func TestScanProjectImports(t *testing.T) {
	root := setupScanProject(t)
	loader, err := NewLoader(root, LoaderOptions{})
	if err != nil {
		t.Fatal(err)
	}
	graph, err := loader.ScanProjectImports()
	if err != nil {
		t.Fatalf("ScanProjectImports: %v", err)
	}
	paths := graph.ImportedPaths()
	want := []string{"demo/util", "demo/util/deep", "fmt"}
	if strings.Join(paths, ",") != strings.Join(want, ",") {
		t.Errorf("imported = %v, want %v", paths, want)
	}
	if _, ok := graph.Packages["demo/util"]; !ok {
		t.Errorf("未记录内部包 demo/util")
	}
	if _, ok := graph.Packages["demo/util/deep"]; !ok {
		t.Errorf("未记录嵌套内部包 demo/util/deep")
	}
	// testdata 被 excludes 跳过
	for _, f := range graph.Files {
		if strings.Contains(filepath.ToSlash(f), "/testdata/") {
			t.Errorf("被排除的文件参与了扫描: %s", f)
		}
	}
	// 包名一致
	if problems := loader.CheckPackageDecls(graph); len(problems) != 0 {
		t.Errorf("包名检查问题: %v", problems)
	}
}

func TestScanProjectPackageMismatch(t *testing.T) {
	root := setupScanProject(t)
	mustWrite(t, filepath.Join(root, "util", "extra.nsr"), "package other\n")
	loader, err := NewLoader(root, LoaderOptions{})
	if err != nil {
		t.Fatal(err)
	}
	graph, err := loader.ScanProjectImports()
	if err != nil {
		t.Fatal(err)
	}
	problems := loader.CheckPackageDecls(graph)
	if len(problems) == 0 {
		t.Fatal("期望包名不一致问题")
	}
	joined := strings.Join(problems, "\n")
	if !strings.Contains(joined, "不一致") {
		t.Errorf("problems = %v", problems)
	}
}

func TestLoaderUsedAndLock(t *testing.T) {
	root := setupScanProject(t)
	loader, err := NewLoader(root, LoaderOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := loader.ScanProjectImports(); err != nil {
		t.Fatal(err)
	}
	used, err := loader.UsedPackages()
	if err != nil {
		t.Fatal(err)
	}
	// 只有 fmt 是非内部包（ext/lib 未导入 → 未使用）
	if len(used) != 1 || used[0].Name != "fmt" ||
		used[0].Version != "1.0.0" || used[0].Source != LockSourceStdlib ||
		!strings.HasPrefix(used[0].Checksum, "sha256:") {
		t.Fatalf("used = %+v", used)
	}

	// 没有锁文件 → 校验失败
	rep, err := loader.VerifyLock()
	if err != nil {
		t.Fatal(err)
	}
	if rep.OK() {
		t.Error("缺少锁文件时 VerifyLock 应失败")
	}

	// 写锁后通过
	if err := loader.WriteLock(); err != nil {
		t.Fatal(err)
	}
	rep, err = loader.VerifyLock()
	if err != nil {
		t.Fatal(err)
	}
	if !rep.OK() {
		t.Errorf("写入锁后仍失败: %s", rep.Error())
	}

	// 锁定包内容变化 → 校验和不符
	mustWrite(t, filepath.Join(root, "pkg", "std", "fmt", "1.0.0", "fmt.nsr"), "package fmt\n// changed\n")
	rep, err = loader.VerifyLock()
	if err != nil {
		t.Fatal(err)
	}
	if rep.OK() || !strings.Contains(rep.Error(), "校验和不符") {
		t.Errorf("内容变化后报告 = %s", rep.Error())
	}
}
