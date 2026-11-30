package module

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// setupProject 创建带清单、内部包、项目 pkg/std 与 pkg/deps 的临时项目。
func setupProject(t *testing.T) (*ModFile, string) {
	t.Helper()
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "nsoar.mod"), `name = "demo"
version = "0.1.0"

[dependencies]
"ext/lib" = "^1.0.0"
"flat/lib" = "latest"

[replacements]
"old/mod" = "new/mod@2.0.0"
`)
	// 项目内标准库镜像
	for _, v := range []string{"1.0.0", "2.0.0"} {
		pkg := filepath.Join(root, "pkg", "std", "fmt", v)
		mustWrite(t, filepath.Join(pkg, "fmt.nsr"), "package fmt\n")
		mustWrite(t, filepath.Join(pkg, "nsoar.mod"), "name = \"fmt\"\nversion = \""+v+"\"\n")
	}
	// 外部依赖（版本目录）
	for _, v := range []string{"1.0.0", "1.2.0", "2.0.0"} {
		pkg := filepath.Join(root, "pkg", "deps", "ext", "lib", v)
		mustWrite(t, filepath.Join(pkg, "lib.nsr"), "package lib\n")
	}
	// 外部依赖（扁平布局）
	mustWrite(t, filepath.Join(root, "pkg", "deps", "flat", "lib", "x.nsr"), "package lib\n")
	// 替换目标
	mustWrite(t, filepath.Join(root, "pkg", "deps", "new", "mod", "2.0.0", "m.nsr"), "package mod\n")
	// 内部包
	mustWrite(t, filepath.Join(root, "utils", "utils.nsr"), "package utils\n")
	// 子目录（非包，仅用于路径）
	mod, err := ParseModFile(filepath.Join(root, "nsoar.mod"))
	if err != nil {
		t.Fatalf("ParseModFile: %v", err)
	}
	return mod, root
}

func mustWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestResolverStdlibAndInternal(t *testing.T) {
	mod, root := setupProject(t)
	r := NewResolver(mod, root)

	std, err := r.Resolve("fmt", "")
	if err != nil {
		t.Fatalf("标准库: %v", err)
	}
	if std.Type != PkgStdlib || std.Version != "2.0.0" ||
		std.Source != LockSourceStdlib || std.Name != "fmt" {
		t.Errorf("stdlib = %+v", std)
	}

	internal, err := r.Resolve("demo/utils", filepath.Join(root, "main.nsr"))
	if err != nil {
		t.Fatalf("内部包: %v", err)
	}
	if internal.Type != PkgInternal || filepath.Base(internal.Dir) != "utils" ||
		internal.Name != "utils" || internal.ModuleRoot != root {
		t.Errorf("internal = %+v", internal)
	}

	if _, err := r.Resolve("demo/missing", ""); err == nil {
		t.Error("缺失内部包应报错")
	}
}

func TestResolverExternal(t *testing.T) {
	mod, root := setupProject(t)
	r := NewResolver(mod, root)

	ext, err := r.Resolve("ext/lib", "")
	if err != nil {
		t.Fatalf("外部包: %v", err)
	}
	if ext.Type != PkgExternal || ext.Version != "1.2.0" {
		t.Errorf("ext = %+v（^1.0.0 应选 1.2.0）", ext)
	}

	flat, err := r.Resolve("flat/lib", "")
	if err != nil {
		t.Fatalf("扁平外部包: %v", err)
	}
	if flat.Type != PkgExternal || flat.Version != "" ||
		filepath.Base(flat.Dir) != "lib" {
		t.Errorf("flat = %+v", flat)
	}

	if _, err := r.Resolve("unknown/pkg", ""); err == nil ||
		!strings.Contains(err.Error(), "未在 nsoar.mod") {
		t.Errorf("未声明外部包错误 = %v", err)
	}
}

func TestResolverReplacement(t *testing.T) {
	mod, root := setupProject(t)
	r := NewResolver(mod, root)
	rp, err := r.Resolve("old/mod", "")
	if err != nil {
		t.Fatalf("替换: %v", err)
	}
	if rp.Version != "2.0.0" || rp.Canonical != "new/mod" || rp.Import != "old/mod" {
		t.Errorf("replacement = %+v", rp)
	}
}

func TestResolverRejectsRelative(t *testing.T) {
	mod, root := setupProject(t)
	r := NewResolver(mod, root)
	for _, p := range []string{"./x", "../x", "/abs/x", "a//b"} {
		if _, err := r.Resolve(p, ""); err == nil {
			t.Errorf("Resolve(%q) 应失败", p)
		}
	}
	if _, err := r.Resolve("main", ""); err == nil {
		t.Error("导入 main 应失败")
	}
}

func TestResolverStdlibFallbackDirs(t *testing.T) {
	root := t.TempDir()
	// 只有 pkg/stdlib 镜像
	pkg := filepath.Join(root, "pkg", "stdlib", "only")
	mustWrite(t, filepath.Join(pkg, "only.nsr"), "package only\n")
	mod := &ModFile{Name: "x", Dependencies: map[string]string{}, Replacements: map[string]string{}}
	r := NewResolver(mod, root)
	if filepath.Base(filepath.Dir(r.StdlibDir)) != "pkg" {
		t.Fatalf("未找到 pkg/stdlib: %q", r.StdlibDir)
	}
	rp, err := r.Resolve("only", "")
	if err != nil {
		t.Fatalf("Resolve only: %v", err)
	}
	if filepath.Base(rp.Dir) != "only" {
		t.Errorf("Dir = %q", rp.Dir)
	}
	// 不存在的标准库
	if _, err := r.Resolve("nope", ""); err == nil {
		t.Error("不存在标准库包应报错")
	}
}

func TestResolveCompat(t *testing.T) {
	mod, root := setupProject(t)
	_ = mod
	rp, err := Resolve("demo/utils", "demo", filepath.Join(root, "main.nsr"))
	if err != nil {
		t.Fatalf("Resolve compat: %v", err)
	}
	if rp.Type != PkgInternal || filepath.Base(rp.Dir) != "utils" {
		t.Errorf("compat = %+v", rp)
	}
}

// IsStdlibSource 界定 S5 静态边界的信任边界：只豁免标准库目录。
func TestLoaderIsStdlibSource(t *testing.T) {
	_, root := setupProject(t)
	l, err := NewLoader(root, LoaderOptions{})
	if err != nil {
		t.Fatalf("NewLoader: %v", err)
	}
	stdFile := filepath.Join(root, "pkg", "std", "fmt", "1.0.0", "fmt.nsr")
	if !l.IsStdlibSource(stdFile) {
		t.Fatalf("%s 应识别为标准库源", stdFile)
	}
	projFile := filepath.Join(root, "utils", "utils.nsr")
	if l.IsStdlibSource(projFile) {
		t.Fatalf("%s 是项目内部包，不得豁免", projFile)
	}
	if l.IsStdlibSource(filepath.Join(root, "pkg", "deps", "ext", "lib", "1.0.0", "lib.nsr")) {
		t.Fatal("外部依赖不得豁免")
	}
	var nilLoader *Loader
	if nilLoader.IsStdlibSource(stdFile) {
		t.Fatal("nil Loader 不得豁免")
	}
}
