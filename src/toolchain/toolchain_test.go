package toolchain

import (
	"archive/zip"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func exeName(base string) string {
	if runtime.GOOS == "windows" {
		return base + ".exe"
	}
	return base
}

func TestParseClangVersion(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"clang version 18.1.8", "18.1.8"},
		{"Ubuntu clang version 17.0.6 (1ubuntu1)", "17.0.6"},
		{"Apple clang version 15.0.0 (clang-1500.3.9.4)", "15.0.0"},
		{"clang version 16.0.0\nTarget: x86_64", "16.0.0"},
		{"no version here", ""},
		{"", ""},
	}
	for _, c := range cases {
		if got := parseClangVersion(c.in); got != c.want {
			t.Errorf("parseClangVersion(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestClangInRoot(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	// 空目录：找不到
	if _, _, ok := clangInRoot(dir); ok {
		t.Fatalf("clangInRoot on empty root should fail")
	}
	// 放入 clang：命中，llvm-ar 缺失时回退裸名
	if err := os.WriteFile(filepath.Join(bin, exeName("clang")), []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	clang, ar, ok := clangInRoot(dir)
	if !ok {
		t.Fatalf("clangInRoot should find clang")
	}
	if filepath.Base(clang) != exeName("clang") {
		t.Errorf("clang base = %q", filepath.Base(clang))
	}
	if ar != "llvm-ar" {
		t.Errorf("missing llvm-ar should fall back to bare name, got %q", ar)
	}
	// 放入 llvm-ar：应解析为同目录文件
	if err := os.WriteFile(filepath.Join(bin, exeName("llvm-ar")), []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, ar, ok = clangInRoot(dir)
	if !ok {
		t.Fatalf("clangInRoot should still find clang")
	}
	if filepath.Base(ar) != exeName("llvm-ar") {
		t.Errorf("llvm-ar base = %q", filepath.Base(ar))
	}
}

func TestReadManifest(t *testing.T) {
	dir := t.TempDir()
	if got := readManifest(dir); got != "" {
		t.Errorf("missing VERSION should be empty, got %q", got)
	}
	if err := os.WriteFile(filepath.Join(dir, "VERSION"), []byte("18.1.8\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := readManifest(dir); got != "18.1.8" {
		t.Errorf("readManifest = %q, want 18.1.8", got)
	}
}

func TestVerify(t *testing.T) { // 未找到
	if _, err := (&Toolchain{Found: false}).Verify(); err == nil {
		t.Errorf("Verify on missing toolchain should error")
	}
	// 不可运行（无版本）
	if _, err := (&Toolchain{Found: true}).Verify(); err == nil {
		t.Errorf("Verify without version should error")
	}
	// 正常
	tc := &Toolchain{Found: true, Version: "18.1.8", Root: "/opt/llvm", Source: SourceBundled}
	if _, err := tc.Verify(); err != nil {
		t.Errorf("Verify valid toolchain: %v", err)
	}
	// 随附清单一致（前缀匹配）
	tc.ManifestVersion = "18.1.8"
	if _, err := tc.Verify(); err != nil {
		t.Errorf("Verify matching manifest: %v", err)
	}
	// 随附清单不一致
	tc.ManifestVersion = "17.0.6"
	if _, err := tc.Verify(); err == nil {
		t.Errorf("Verify mismatched manifest should error")
	}
}

func TestBundleBadSource(t *testing.T) {
	dir := t.TempDir()
	_, err := Bundle(BundleOptions{From: dir, To: filepath.Join(dir, "out")})
	if err == nil || !errors.Is(err, errBadSource) {
		t.Fatalf("Bundle with empty source should return errBadSource, got %v", err)
	}
}

func TestBundleTargetNotEmpty(t *testing.T) {
	from := t.TempDir()
	bin := filepath.Join(from, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, exeName("clang")), []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	to := t.TempDir()
	if err := os.WriteFile(filepath.Join(to, "keep.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := Bundle(BundleOptions{From: from, To: to})
	if err == nil || !errors.Is(err, errTargetNotEmpty) {
		t.Fatalf("expected errTargetNotEmpty, got %v", err)
	}
}

func TestBundleNotRunnable(t *testing.T) {
	from := t.TempDir()
	bin := filepath.Join(from, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	// 空文件无法执行 --version
	if err := os.WriteFile(filepath.Join(bin, exeName("clang")), []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := Bundle(BundleOptions{From: from, To: filepath.Join(t.TempDir(), "out")})
	if err == nil || !errors.Is(err, errNotRunnable) {
		t.Fatalf("expected errNotRunnable, got %v", err)
	}
}

func TestDirEmpty(t *testing.T) {
	dir := t.TempDir()
	if empty, err := dirEmpty(dir); err != nil || !empty {
		t.Fatalf("dirEmpty(new dir) = %v, %v", empty, err)
	}
	if empty, err := dirEmpty(filepath.Join(dir, "missing")); err != nil || !empty {
		t.Fatalf("dirEmpty(missing) = %v, %v", empty, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "f"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if empty, err := dirEmpty(dir); err != nil || empty {
		t.Fatalf("dirEmpty(non-empty) = %v, %v", empty, err)
	}
}

func TestZipDir(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bin", "clang"), []byte("hello"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "VERSION"), []byte("18.1.8\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(t.TempDir(), "tc.zip")
	if err := zipDir(dir, archive); err != nil {
		t.Fatal(err)
	}
	r, err := zip.OpenReader(archive)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	got := map[string]bool{}
	for _, f := range r.File {
		got[f.Name] = true
	}
	if !got["bin/clang"] || !got["VERSION"] {
		t.Errorf("zip entries = %v", got)
	}
}

func TestMingwDetect(t *testing.T) {
	dir := t.TempDir()
	if mingwSysroot(dir) != "" {
		t.Errorf("empty dir should not look like mingw root")
	}
	tri := filepath.Join(dir, "x86_64-w64-mingw32")
	if err := os.MkdirAll(tri, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := mingwSysroot(dir); got != tri {
		t.Errorf("mingwSysroot = %q, want %q", got, tri)
	}
	if !isMingwTree(dir) {
		t.Errorf("isMingwTree should be true")
	}
	if findLld(dir) != "" {
		t.Errorf("findLld on empty root should be empty")
	}
}

func TestMingwSkipDll(t *testing.T) {
	skip := []string{"liblldb.dll", "libpython3.dll", "libffi-8.dll", "libomp.dll", "libclang_rt.builtins-x86_64.dll"}
	for _, s := range skip {
		if !mingwSkipDll(s) {
			t.Errorf("%s should be skipped", s)
		}
	}
	keep := []string{
		"libllvm-23.dll", "libclang-cpp.dll", "libc++.dll", "libunwind.dll", "libwinpthread-1.dll",
		// ASan 动态运行库要随附，否则 `nsoar build --asan` 的产物无法启动
		"libclang_rt.asan_dynamic-x86_64.dll",
	}
	for _, s := range keep {
		if mingwSkipDll(s) {
			t.Errorf("%s should be kept", s)
		}
	}
}

func TestBundleMingwLayoutTargetNotEmpty(t *testing.T) {
	from := t.TempDir()
	if err := os.MkdirAll(filepath.Join(from, "x86_64-w64-mingw32"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(from, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(from, "bin", exeName("clang")), []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	to := t.TempDir()
	if err := os.WriteFile(filepath.Join(to, "keep"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := Bundle(BundleOptions{From: from, To: to})
	if err == nil || !errors.Is(err, errTargetNotEmpty) {
		t.Fatalf("expected errTargetNotEmpty, got %v", err)
	}
}

func TestDetectSysrootKind(t *testing.T) {
	dir := t.TempDir()
	if got, kind := detectSysroot(dir); got != "" || kind != SysrootNone {
		t.Fatalf("empty root: %q %v", got, kind)
	}
	if err := os.MkdirAll(filepath.Join(dir, "x86_64-w64-mingw32"), 0o755); err != nil {
		t.Fatal(err)
	}
	got, kind := detectSysroot(dir)
	if kind != SysrootMingw || filepath.Base(got) != "x86_64-w64-mingw32" {
		t.Fatalf("mingw: %q %v", got, kind)
	}
	dir2 := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir2, "x86_64-linux-musl"), 0o755); err != nil {
		t.Fatal(err)
	}
	got, kind = detectSysroot(dir2)
	if kind != SysrootMusl || filepath.Base(got) != "x86_64-linux-musl" {
		t.Fatalf("musl: %q %v", got, kind)
	}
	tc := &Toolchain{Sysroot: got, SysrootKind: kind}
	if tc.HasMingw() || !tc.HasMusl() {
		t.Fatalf("HasMusl should be true, HasMingw false")
	}
}

func TestExtractZipAndFindRoot(t *testing.T) {
	// 构造一个带顶层目录的发行包布局：pkg/bin/clang + pkg/x86_64-w64-mingw32
	src := t.TempDir()
	mustWrite := func(rel string, data []byte) {
		p := filepath.Join(src, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, data, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite(filepath.Join("pkg", "bin", exeName("clang")), []byte("x"))
	mustWrite(filepath.Join("pkg", "x86_64-w64-mingw32", "lib", "crt2.o"), []byte("x"))

	zipPath := filepath.Join(t.TempDir(), "tc.zip")
	if err := zipDir(src, zipPath); err != nil {
		t.Fatal(err)
	}
	dst := t.TempDir()
	if err := ExtractZip(zipPath, dst); err != nil {
		t.Fatal(err)
	}
	root := FindToolchainRoot(dst)
	if root == "" || filepath.Base(root) != "pkg" {
		t.Fatalf("FindToolchainRoot = %q", root)
	}
	if !isSysrootTree(root) {
		t.Errorf("extracted root should look like a sysroot tree")
	}
}

func TestFindToolchainRootNone(t *testing.T) {
	if got := FindToolchainRoot(t.TempDir()); got != "" {
		t.Errorf("empty dir should yield no root, got %q", got)
	}
	if got := FindToolchainRoot(""); got != "" {
		t.Errorf("empty arg should yield no root, got %q", got)
	}
}

func TestIsArchive(t *testing.T) {
	if !IsArchive("a.ZIP") || IsArchive("a.tar.xz") {
		t.Errorf("IsArchive mismatch")
	}
}
