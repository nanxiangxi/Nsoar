package mod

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

func TestSplitDepSpec(t *testing.T) {
	cases := []struct{ in, path, constraint string }{
		{"fmt", "fmt", "latest"},
		{"acme/log", "acme/log", "latest"},
		{"acme/log@^1.2.0", "acme/log", "^1.2.0"},
		{"acme/log@1.0", "acme/log", "1.0"},
	}
	for _, c := range cases {
		p, con := splitDepSpec(c.in)
		if p != c.path || con != c.constraint {
			t.Errorf("splitDepSpec(%q) = (%q,%q), want (%q,%q)", c.in, p, con, c.path, c.constraint)
		}
	}
}

func TestCopyModIndependent(t *testing.T) {
	mod := module.NewModFile()
	mod.Name = "demo"
	mod.Dependencies["a/b"] = "1.0"
	mod.Excludes = []string{"x/**"}
	cp := copyMod(mod)
	cp.Dependencies["a/b"] = "2.0"
	cp.Excludes[0] = "y/**"
	if mod.Dependencies["a/b"] != "1.0" {
		t.Error("copyMod 未复制依赖 map")
	}
	if mod.Excludes[0] != "x/**" {
		t.Error("copyMod 未复制 excludes 切片")
	}
}

func TestRequiredDeps(t *testing.T) {
	graph := &module.LenientImports{
		Refs: []module.ImportRef{
			{Path: "demo/util"},
			{Path: "demo/util/deep"},
			{Path: "acme/log"},
			{Path: "fmt"},
			{Path: "fmt"},
		},
	}
	ext, std := requiredDeps(graph, "demo")
	if len(ext) != 1 || !ext["acme/log"] {
		t.Errorf("external = %v", ext)
	}
	if len(std) != 1 || !std["fmt"] {
		t.Errorf("stdlib = %v", std)
	}
}

func TestFindImportCycles(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "nsoar.mod"), "name = \"demo\"\nversion = \"0.1.0\"\n")
	writeFile(t, filepath.Join(root, "main.nsr"), "package main\nimport \"demo/a\"\nfn main()\n{\n}\n")
	writeFile(t, filepath.Join(root, "a", "a.nsr"), "package a\nimport \"demo/b\"\nfn A() : int\n{\n    r> b.B()\n}\n")
	writeFile(t, filepath.Join(root, "b", "b.nsr"), "package b\nimport \"demo/a\"\nfn B() : int\n{\n    r> a.A()\n}\n")
	loader, err := module.NewLoader(root, module.LoaderOptions{})
	if err != nil {
		t.Fatal(err)
	}
	graph, err := loader.ScanImportsLenient()
	if err != nil {
		t.Fatal(err)
	}
	cycles := findImportCycles(loader, graph)
	if len(cycles) == 0 {
		t.Fatal("未检测到循环依赖")
	}
	if len(cycles) != 1 {
		t.Errorf("循环数量 = %d: %v", len(cycles), cycles)
	}
}

func TestFindImportCyclesNone(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "nsoar.mod"), "name = \"demo\"\nversion = \"0.1.0\"\n")
	writeFile(t, filepath.Join(root, "main.nsr"), "package main\nimport \"demo/a\"\nfn main()\n{\n}\n")
	writeFile(t, filepath.Join(root, "a", "a.nsr"), "package a\nfn A() : int\n{\n    r> 1\n}\n")
	loader, err := module.NewLoader(root, module.LoaderOptions{})
	if err != nil {
		t.Fatal(err)
	}
	graph, err := loader.ScanImportsLenient()
	if err != nil {
		t.Fatal(err)
	}
	if cycles := findImportCycles(loader, graph); len(cycles) != 0 {
		t.Errorf("误报循环: %v", cycles)
	}
}

// TestCheckDeclaredDepsMissing 声明了本地不存在的依赖必须被 verify 检出。
// 此前 verify 只比对锁文件，这类错误要等到编译时才报。
func TestCheckDeclaredDepsMissing(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "nsoar.mod"), "name = \"demo\"\nversion = \"0.1.0\"\n")
	writeFile(t, filepath.Join(root, "main.nsr"), "package main\nfn main()\n{\n}\n")

	mod := module.NewModFile()
	mod.Name = "demo"
	mod.Dependencies["github.com/nobody/missing"] = "^1.0.0"

	problems := checkDeclaredDeps(mod, root)
	if len(problems) != 1 {
		t.Fatalf("问题数 = %d: %v", len(problems), problems)
	}
	if !strings.Contains(problems[0], "github.com/nobody/missing") {
		t.Errorf("诊断未指向依赖: %s", problems[0])
	}
}

// TestCheckDeclaredDepsInternal 内部包存在即通过（不要求版本目录）。
func TestCheckDeclaredDepsInternal(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "nsoar.mod"), "name = \"demo\"\nversion = \"0.1.0\"\n")
	writeFile(t, filepath.Join(root, "util", "util.nsr"), "package util\nfn A() : int\n{\n    r> 1\n}\n")

	mod := module.NewModFile()
	mod.Name = "demo"
	mod.Dependencies["demo/util"] = "0.1.0"

	if problems := checkDeclaredDeps(mod, root); len(problems) != 0 {
		t.Errorf("内部包不应报错: %v", problems)
	}

	mod.Dependencies["demo/nothere"] = "0.1.0"
	problems := checkDeclaredDeps(mod, root)
	if len(problems) != 1 {
		t.Fatalf("问题数 = %d: %v", len(problems), problems)
	}
	if !strings.Contains(problems[0], "demo/nothere") {
		t.Errorf("诊断未指向依赖: %s", problems[0])
	}
}

// TestCheckDeclaredDepsStdlibVersion 标准库包存在且版本满足约束才通过。
func TestCheckDeclaredDepsStdlibVersion(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "nsoar.mod"), "name = \"demo\"\nversion = \"0.1.0\"\n")
	writeFile(t, filepath.Join(root, "pkg", "std", "fmt", "1.0.0", "fmt.nsr"), "package fmt\n")

	mod := module.NewModFile()
	mod.Name = "demo"
	mod.Dependencies["fmt"] = "1.0"
	if problems := checkDeclaredDeps(mod, root); len(problems) != 0 {
		t.Errorf("fmt@1.0 应可解析: %v", problems)
	}

	mod.Dependencies["fmt"] = "2.0"
	problems := checkDeclaredDeps(mod, root)
	if len(problems) != 1 {
		t.Fatalf("问题数 = %d: %v", len(problems), problems)
	}
	if !strings.Contains(problems[0], "fmt") {
		t.Errorf("诊断未指向依赖: %s", problems[0])
	}
}
