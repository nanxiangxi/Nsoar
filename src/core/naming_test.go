package core

import "testing"

func TestNormalizeFilePrivateQualified(t *testing.T) {
	cases := []struct{ in, want string }{
		{"core._f93919897_wrap", "core.wrap"},
		{"semantic._fea51b7a6_literal", "semantic.literal"},
		{"a.b.c", "a.b.c"},
		{"", ""},
		{"pkg._fzzzzzzzz_name", "pkg._fzzzzzzzz_name"}, // 非十六进制：原样
		{"pkg._f9391989_name", "pkg._f9391989_name"},   // 哈希段不足 8 位
		{"_f93919897_wrap", "_f93919897_wrap"},         // 无 "._f" 片段：原样
	}
	for _, c := range cases {
		if got := NormalizeFilePrivateQualified(c.in); got != c.want {
			t.Errorf("Normalize(%q)=%q want %q", c.in, got, c.want)
		}
	}
}
