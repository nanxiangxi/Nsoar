package module

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseVersion(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"1", "1.0.0"},
		{"1.2", "1.2.0"},
		{"1.2.3", "1.2.3"},
		{"v2.0.0", "2.0.0"},
		{"1.0.0-rc1", "1.0.0-rc1"},
	}
	for _, c := range cases {
		v, err := ParseVersion(c.in)
		if err != nil {
			t.Fatalf("ParseVersion(%q): %v", c.in, err)
		}
		if v.String() != c.want {
			t.Errorf("ParseVersion(%q) = %q, want %q", c.in, v.String(), c.want)
		}
	}
	for _, bad := range []string{"", "x", "1.2.3.4", "1..2", "-1"} {
		if _, err := ParseVersion(bad); err == nil {
			t.Errorf("ParseVersion(%q) 应失败", bad)
		}
	}
}

func TestVersionCompare(t *testing.T) {
	must := func(s string) Version {
		v, err := ParseVersion(s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	if must("1.0.0").Compare(must("1.0.1")) >= 0 {
		t.Error("1.0.0 < 1.0.1")
	}
	if must("1.0.0").Compare(must("1.0.0-rc1")) <= 0 {
		t.Error("正式版应大于预发布版")
	}
	if must("2.0.0").Compare(must("1.9.9")) <= 0 {
		t.Error("2.0.0 > 1.9.9")
	}
}

func TestConstraints(t *testing.T) {
	must := func(s string) Version {
		v, err := ParseVersion(s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	cases := []struct {
		constraint string
		version    string
		want       bool
	}{
		{"1.0", "1.0.0", true},
		{"1.0", "1.0.1", false},
		{"^1.2.0", "1.9.0", true},
		{"^1.2.0", "2.0.0", false},
		{"^1.2.0", "1.1.9", false},
		{"^0.2.0", "0.2.9", true},
		{"^0.2.0", "0.3.0", false},
		{"^0.0.3", "0.0.3", true},
		{"^0.0.3", "0.0.4", false},
		{"~1.5.0", "1.5.9", true},
		{"~1.5.0", "1.6.0", false},
		{"~1", "1.9.0", true},
		{"~1", "2.0.0", false},
		{"latest", "99.0.0", true},
	}
	for _, c := range cases {
		con, err := ParseConstraint(c.constraint)
		if err != nil {
			t.Fatalf("ParseConstraint(%q): %v", c.constraint, err)
		}
		if got := con.Satisfies(must(c.version)); got != c.want {
			t.Errorf("%q 满足 %q = %v, want %v", c.constraint, c.version, got, c.want)
		}
	}
}

func TestSelectVersionDir(t *testing.T) {
	base := t.TempDir()
	for _, v := range []string{"1.0.0", "1.2.0", "1.9.1", "2.0.0", "not-a-version"} {
		if err := os.MkdirAll(filepath.Join(base, v), 0755); err != nil {
			t.Fatal(err)
		}
	}
	con, _ := ParseConstraint("^1.2.0")
	ver, dir, found, err := SelectVersionDir(base, con)
	if err != nil || !found {
		t.Fatalf("SelectVersionDir: found=%v err=%v", found, err)
	}
	if ver.String() != "1.9.1" || filepath.Base(dir) != "1.9.1" {
		t.Errorf("选择 %s (%s), want 1.9.1", ver.String(), dir)
	}

	// 没有满足的版本 → 错误
	con, _ = ParseConstraint("^3.0.0")
	if _, _, _, err := SelectVersionDir(base, con); err == nil {
		t.Error("没有满足版本时应报错")
	}

	// 无版本目录 → found=false 且无错误
	empty := t.TempDir()
	os.MkdirAll(filepath.Join(empty, "src"), 0755)
	con, _ = ParseConstraint("latest")
	if _, _, found, err := SelectVersionDir(empty, con); found || err != nil {
		t.Errorf("无版本目录: found=%v err=%v", found, err)
	}
}
