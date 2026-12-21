package build

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"Nsoar/module"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

func setupProject(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "nsoar.mod"), "name = \"demo\"\nversion = \"0.1.0\"\n")
	writeFile(t, filepath.Join(root, "main.nsr"), `package main
impt "fmt"
fn main()
{
    fmt.Println(greeting())
}
`)
	writeFile(t, filepath.Join(root, "util.nsr"), `package main
fn greeting() : string
{
    r> "hi"
}
`)
	return root
}

func TestMergeMainFiles(t *testing.T) {
	root := setupProject(t)
	files := []string{
		filepath.Join(root, "main.nsr"),
		filepath.Join(root, "util.nsr"),
	}
	program, parseErrs, err := mergeMainFiles(files, logConfig{})
	if err != nil {
		t.Fatalf("mergeMainFiles: %v", err)
	}
	if parseErrs != 0 {
		t.Errorf("parseErrs = %d", parseErrs)
	}
	if program.PackageName != "main" {
		t.Errorf("PackageName = %q", program.PackageName)
	}
	if len(program.Stmts) != 2 {
		t.Errorf("合并后语句 = %d, want 2", len(program.Stmts))
	}
	if len(program.Imports) != 1 || program.Imports[0].Path != "fmt" {
		t.Errorf("imports = %v", program.Imports)
	}
}

func TestMergeMainFilesDedupImports(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "a.nsr"), "package main\nimpt \"fmt\"\nfn main()\n{\n    fmt.Println(\"a\")\n}\n")
	writeFile(t, filepath.Join(root, "b.nsr"), "package main\nimpt \"fmt\"\nfn b()\n{\n    fmt.Println(\"b\")\n}\n")
	program, _, err := mergeMainFiles([]string{
		filepath.Join(root, "a.nsr"), filepath.Join(root, "b.nsr"),
	}, logConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if len(program.Imports) != 1 {
		t.Errorf("重复导入未去重: %d", len(program.Imports))
	}
}

func TestMergeMainFilesImportConflict(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "a.nsr"), "package main\nimpt \"x/d1/dup\"\nfn main()\n{\n}\n")
	writeFile(t, filepath.Join(root, "b.nsr"), "package main\nimpt \"x/d2/dup\"\nfn b()\n{\n}\n")
	_, _, err := mergeMainFiles([]string{
		filepath.Join(root, "a.nsr"), filepath.Join(root, "b.nsr"),
	}, logConfig{})
	if err == nil || !strings.Contains(err.Error(), "导入名 'dup' 冲突") {
		t.Fatalf("err = %v", err)
	}
}

func TestMergeMainFilesMainCount(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "a.nsr"), "package main\nfn hello()\n{\n}\n")
	_, _, err := mergeMainFiles([]string{filepath.Join(root, "a.nsr")}, logConfig{})
	if err == nil || !strings.Contains(err.Error(), "恰好有一个 fn main") {
		t.Fatalf("缺少 main: err = %v", err)
	}

	writeFile(t, filepath.Join(root, "b.nsr"), "package main\nfn main()\n{\n}\n")
	writeFile(t, filepath.Join(root, "c.nsr"), "package main\nfn main()\n{\n}\n")
	_, _, err = mergeMainFiles([]string{
		filepath.Join(root, "b.nsr"), filepath.Join(root, "c.nsr"),
	}, logConfig{})
	if err == nil || !strings.Contains(err.Error(), "恰好有一个 fn main") {
		t.Fatalf("两个 main: err = %v", err)
	}
}

func TestMergeMainFilesNonMain(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "a.nsr"), "package main\nfn main()\n{\n}\n")
	writeFile(t, filepath.Join(root, "b.nsr"), "package other\n")
	_, _, err := mergeMainFiles([]string{
		filepath.Join(root, "a.nsr"), filepath.Join(root, "b.nsr"),
	}, logConfig{})
	if err == nil || !strings.Contains(err.Error(), "必须声明 package main") {
		t.Fatalf("err = %v", err)
	}
}

func TestProjectOutputBase(t *testing.T) {
	root := t.TempDir()
	_proj := &module.Project{RootDir: root, Mod: module.NewModFile()}
	_proj.Mod.Name = "demo"
	// main.nsr 优先
	got := projectOutputBase(root, []string{filepath.Join(root, "a.nsr"), filepath.Join(root, "main.nsr")}, _proj)
	if filepath.Base(got) != "main" {
		t.Errorf("outputBase = %q", got)
	}
	// 无 main.nsr → 首个文件
	got = projectOutputBase(root, []string{filepath.Join(root, "app.nsr")}, _proj)
	if filepath.Base(got) != "app" {
		t.Errorf("outputBase = %q", got)
	}
	// 回退模块名
	got = projectOutputBase(root, nil, _proj)
	if filepath.Base(got) != "demo" {
		t.Errorf("outputBase = %q", got)
	}
}

func TestTargetFromPlatform(t *testing.T) {
	cases := map[string]module.Target{
		"":              {},
		"windows-amd64": {OS: "windows", Arch: "amd64"},
		"linux-arm64":   {OS: "linux", Arch: "arm64"},
		"macos-amd64":   {OS: "darwin", Arch: "amd64"},
		"linux-arm":     {OS: "linux", Arch: "arm"},
	}
	for in, want := range cases {
		if got := targetFromPlatform(in); got != want {
			t.Errorf("targetFromPlatform(%q) = %+v, want %+v", in, got, want)
		}
	}
}

func TestFindEntryDir(t *testing.T) {
	root := setupProject(t)
	loader, err := module.NewLoader(root, module.LoaderOptions{})
	if err != nil {
		t.Fatal(err)
	}
	// 从项目根
	dir, err := findEntryDir(root, root, loader)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Clean(dir) != filepath.Clean(root) {
		t.Errorf("entry dir = %q", dir)
	}
	// 从无 main 的子目录（向上/递归）仍找到根
	sub := filepath.Join(root, "inner")
	os.MkdirAll(sub, 0755)
	dir, err = findEntryDir(sub, root, loader)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Clean(dir) != filepath.Clean(root) {
		t.Errorf("entry dir from sub = %q", dir)
	}
}

func TestPackageClauseOf(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "x.nsr")
	writeFile(t, p, "// 注释\n//build: linux\n\npackage demo\n")
	if got := packageClauseOf(p); got != "demo" {
		t.Errorf("packageClauseOf = %q", got)
	}
}

// nsoar.mod 的 nsoar 版本声明校验：**单文件模式也必须生效**。
//
// 此前只有项目模式（`nsoar build` 无参 / 目录）走 CompileProject 才校验清单，
// `nsoar build x.nsr` / `nsoar run x.nsr`（单文件模式）完全跳过 →
// `nsoar = "9.9"` 这种非法版本声明照常编译通过（用户实测）。
func TestModValidationInSingleFileMode(t *testing.T) {
	// 非法的 nsoar 语言线 → 单文件模式必须报错
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "nsoar.mod"),
		"name = \"demo\"\nversion = \"0.1.0\"\nnsoar = \"9.9\"\n")
	src := filepath.Join(root, "main.nsr")
	writeFile(t, src, "package main\nfn main()\n{\n}\n")

	_, err := CompileWith(src, Options{DiagnoseOnly: true})
	if err == nil {
		t.Fatal("单文件模式必须校验 nsoar.mod：nsoar = \"9.9\" 应编译失败")
	}
	if !strings.Contains(err.Error(), "nsoar.mod 校验失败") {
		t.Fatalf("错误信息应指出 nsoar.mod 校验失败，实际: %v", err)
	}

	// 合法的 nsoar 语言线（"0.1"）→ 不报错
	writeFile(t, filepath.Join(root, "nsoar.mod"),
		"name = \"demo\"\nversion = \"0.1.0\"\nnsoar = \"0.1\"\n")
	if _, err := CompileWith(src, Options{DiagnoseOnly: true}); err != nil {
		t.Fatalf("nsoar = \"0.1\" 应通过（当前编译器就是 0.1 语言线）：%v", err)
	}
}
