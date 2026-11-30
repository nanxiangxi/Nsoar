package mod

import (
	"archive/zip"
	"os"
	"path/filepath"
	"testing"
)

func TestParseGitHubPath(t *testing.T) {
	if r, ok := parseGitHubPath("github.com/user/repo"); !ok || r.Owner != "user" || r.Name != "repo" {
		t.Fatalf("valid path rejected: %+v %v", r, ok)
	}
	for _, p := range []string{"fmt", "github.com/user", "github.com/user/repo/sub", "gitlab.com/u/r"} {
		if _, ok := parseGitHubPath(p); ok {
			t.Fatalf("invalid path accepted: %s", p)
		}
	}
}

func TestSemverLess(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"1.2.3", "1.2.4", true},
		{"1.10.0", "1.9.0", false},
		{"1.0", "1.0.1", true},
		{"2.0.0", "1.9.9", false},
	}
	for _, c := range cases {
		if got := semverLess(c.a, c.b); got != c.want {
			t.Fatalf("semverLess(%s,%s)=%v want %v", c.a, c.b, got, c.want)
		}
	}
}

func TestExtractZipStripsRootAndRejectsTraversal(t *testing.T) {
	dir := t.TempDir()
	zipPath := filepath.Join(dir, "d.zip")
	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	w, _ := zw.Create("repo-main/main.nsr")
	w.Write([]byte("package main\n"))
	w2, _ := zw.Create("repo-main/sub/x.txt")
	w2.Write([]byte("x"))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()

	dest := filepath.Join(dir, "out")
	if err := extractZip(zipPath, dest); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dest, "main.nsr")); err != nil || string(b) != "package main\n" {
		t.Fatalf("main.nsr: %v %q", err, b)
	}
	if _, err := os.Stat(filepath.Join(dest, "sub", "x.txt")); err != nil {
		t.Fatalf("sub/x.txt: %v", err)
	}

	// 构造越界条目：去掉顶层后剩下 ../evil。
	badPath := filepath.Join(dir, "bad.zip")
	bf, _ := os.Create(badPath)
	bz := zip.NewWriter(bf)
	bw, _ := bz.Create("top/../evil.txt")
	bw.Write([]byte("bad"))
	bz.Close()
	bf.Close()
	if err := extractZip(badPath, filepath.Join(dir, "bad")); err == nil {
		t.Fatal("expected traversal rejection")
	}
}
