package module

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseModContent(t *testing.T) {
	content := `# 注释
name = "myproject"   # 行尾注释
version = "1.2.3"
nsoar = "0.1"

[dependencies]
"fmt" = "1.0"
"network/http" = "^1.2.0"  // 也是注释
"github.com/user/pkg" = "~1.5.0"

[replacements]
"old/module" = "new/module@2.0.0"

[excludes]
"testdata/**"
"*.tmp"
`
	mod, diags := ParseModContent(content)
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %v", diags)
	}
	if mod.Name != "myproject" || mod.Version != "1.2.3" || mod.Nsoar != "0.1" {
		t.Errorf("top-level fields = %+v", mod)
	}
	if got := mod.Dependencies["fmt"]; got != "1.0" {
		t.Errorf("dependencies[fmt] = %q", got)
	}
	if got := mod.Dependencies["network/http"]; got != "^1.2.0" {
		t.Errorf("dependencies[network/http] = %q", got)
	}
	if got := mod.Replacements["old/module"]; got != "new/module@2.0.0" {
		t.Errorf("replacements[old/module] = %q", got)
	}
	if len(mod.Excludes) != 2 || mod.Excludes[0] != "testdata/**" || mod.Excludes[1] != "*.tmp" {
		t.Errorf("excludes = %v", mod.Excludes)
	}
}

func TestParseModDiagnostics(t *testing.T) {
	cases := []struct {
		name    string
		content string
		want    string
	}{
		{"missing name", `version = "1.0.0"`, "缺少必需字段 name"},
		{"duplicate name", "name = \"a\"\nname = \"b\"", "重复的字段 'name'"},
		{"unknown section", "name = \"a\"\n[foo]\n", "未知的段 [foo]"},
		{"unknown field", "name = \"a\"\nbogus = \"x\"", "未知的顶层字段 'bogus'"},
		{"malformed line", "name = \"a\"\nthis is not valid", "无法解析的行"},
		{"bad constraint", "name = \"a\"\n[dependencies]\n\"x/y\" = \"@@\"", "非法版本约束"},
		{"undeclared version", "name = \"a\"\n[dependencies]\n\"x/y\" = \"\"", "缺少版本约束"},
		{"relative dependency", "name = \"a\"\n[dependencies]\n\"./local\" = \"1.0\"", "禁止相对路径"},
		{"bad module name", "name = \"Bad Name\"", "非法模块名"},
		{"excludes key", "name = \"a\"\n[excludes]\n\"x/**\" = 1", "每行一个模式"},
		{"bad replacement", "name = \"a\"\n[replacements]\n\"x/y\" = \"@1.0\"", "缺少路径"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, diags := ParseModContent(c.content)
			if len(diags) == 0 {
				t.Fatalf("期望诊断包含 %q", c.want)
			}
			joined := ""
			for _, d := range diags {
				joined += d.String() + "\n"
			}
			if !strings.Contains(joined, c.want) {
				t.Errorf("诊断 %q 不包含 %q", joined, c.want)
			}
		})
	}
}

func TestModFileFormatRoundTrip(t *testing.T) {
	mod := NewModFile()
	mod.Name = "myproject"
	mod.Version = "1.0.0"
	mod.Nsoar = "0.1"
	mod.Dependencies["fmt"] = "1.0"
	mod.Dependencies["a/b"] = "^2.0.0"
	mod.Replacements["old/x"] = "new/x@1.0.0"
	mod.Excludes = []string{"testdata/**", "*.tmp"}

	text := mod.Format()
	parsed, diags := ParseModContent(text)
	if len(diags) != 0 {
		t.Fatalf("round-trip diagnostics: %v\n%s", diags, text)
	}
	if parsed.Name != mod.Name || parsed.Version != mod.Version ||
		parsed.Dependencies["a/b"] != "^2.0.0" ||
		parsed.Replacements["old/x"] != "new/x@1.0.0" ||
		len(parsed.Excludes) != 2 {
		t.Errorf("round-trip mismatch:\n%s\n%+v", text, parsed)
	}
	// 依赖按名称排序
	if strings.Index(text, `"a/b"`) > strings.Index(text, `"fmt"`) {
		t.Errorf("依赖未按名称排序:\n%s", text)
	}
}

func TestModFileWriteFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nsoar.mod")
	mod := NewModFile()
	mod.Name = "demo"
	mod.Version = "0.1.0"
	mod.Dependencies["fmt"] = "1.0"
	if err := mod.WriteFile(path); err != nil {
		t.Fatal(err)
	}
	loaded, err := ParseModFile(path)
	if err != nil {
		t.Fatalf("ParseModFile: %v", err)
	}
	if loaded.Name != "demo" || loaded.Dependencies["fmt"] != "1.0" {
		t.Errorf("loaded = %+v", loaded)
	}
	if loaded.Path != path {
		t.Errorf("Path = %q, want %q", loaded.Path, path)
	}
}

func TestFindModFileUpward(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "nsoar.mod"), []byte("name = \"demo\"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	deep := filepath.Join(root, "a", "b", "c")
	if err := os.MkdirAll(deep, 0755); err != nil {
		t.Fatal(err)
	}
	found, err := FindModFile(deep)
	if err != nil {
		t.Fatalf("FindModFile: %v", err)
	}
	if filepath.Dir(found) != root {
		t.Errorf("found %q, want under %q", found, root)
	}
	fromSource, err := FindModFileFromSource(filepath.Join(deep, "x.nsr"))
	if err != nil || fromSource != found {
		t.Errorf("FindModFileFromSource = %q, %v", fromSource, err)
	}
}

func TestValidateImportPath(t *testing.T) {
	valid := []string{"fmt", "myproject/utils", "github.com/user/pkg"}
	for _, p := range valid {
		if err := ValidateImportPath(p); err != nil {
			t.Errorf("ValidateImportPath(%q) = %v", p, err)
		}
	}
	invalid := []string{"", "/abs", "\\abs", "./rel", "../rel", "a/../b", "a//b", "a b"}
	for _, p := range invalid {
		if err := ValidateImportPath(p); err == nil {
			t.Errorf("ValidateImportPath(%q) 应失败", p)
		}
	}
}

func TestValidateModuleName(t *testing.T) {
	for _, n := range []string{"demo", "my_project", "my-project", "a.b"} {
		if err := ValidateModuleName(n); err != nil {
			t.Errorf("ValidateModuleName(%q) = %v", n, err)
		}
	}
	for _, n := range []string{"", "Demo", "a/b", "1abc", "a b", ".", ".."} {
		if err := ValidateModuleName(n); err == nil {
			t.Errorf("ValidateModuleName(%q) 应失败", n)
		}
	}
}

// TestNsoarVersionCompat 校验 nsoar 字段（固定语言/编译器版本）的判定。
//
// 语义：`0.1` 固定语言线；`0.1.0` 固定基线版本（同基线 dev 快照也算满足）；
// 带预发布的写法精确到该 dev 快照；支持 ^ ~ latest；不匹配是致命诊断。
func TestNsoarVersionCompat(t *testing.T) {
	cases := []struct {
		declared string
		wantDiag bool
	}{
		{"", false},                    // 未声明：不校验
		{"0.1", false},                 // 语言线
		{"0.1.0", false},               // 基线版本精确
		{"^0.1.0", false},              // 约束
		{"~0.1.0", false},
		{"latest", false},
		{"0.1.0-dev.19990101", true},   // 旧的 dev 快照不匹配
		{"0.1.1", true},                // patch 不同
		{"0.2", true},                  // 语言线不同
		{"1.0", true},                  // 主版本不同
		{"99.99", true},                // 主版本不同
	}
	for _, c := range cases {
		content := "name = \"t\"\n"
		if c.declared != "" {
			content += "nsoar = \"" + c.declared + "\"\n"
		}
		_, diags := ParseModContent(content)
		got := len(diags) > 0
		if got != c.wantDiag {
			t.Errorf("nsoar=%q: got diags=%v (%v), want %v", c.declared, got, diags, c.wantDiag)
		}
		// 不匹配必须是致命诊断（不能是警告级 IsWarning）。
		if c.wantDiag && len(diags) > 0 && diags[0].IsWarning() {
			t.Errorf("nsoar=%q: 版本不匹配应为致命诊断，得到警告级: %v", c.declared, diags[0])
		}
	}
	// 当前 dev 快照版本串可以精确固定（忽略 +build 元数据）。
	if IsDevVersion(CompilerVersion) {
		if _, diags := ParseModContent("name = \"t\"\nnsoar = \"" + CompilerVersion + "\"\n"); len(diags) != 0 {
			t.Errorf("固定当前 dev 版本 %q 应通过，得到 %v", CompilerVersion, diags)
		}
	}
}

// TestParseModLinkLibs `[link] libs = [...]` 段（extern fn 需要的 C 库）。
func TestParseModLinkLibs(t *testing.T) {
	content := `name = "ffibind"
version = "1.0.0"

[link]
libs = ["sqlite3", "m"]
`
	mod, diags := ParseModContent(content)
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %v", diags)
	}
	if len(mod.LinkLibs) != 2 || mod.LinkLibs[0] != "sqlite3" || mod.LinkLibs[1] != "m" {
		t.Fatalf("LinkLibs = %v, want [sqlite3 m]", mod.LinkLibs)
	}
	// 每行一个库名的简写也接受
	mod2, diags2 := ParseModContent("name = \"p\"\nversion = \"1.0.0\"\n[link]\nsqlite3\nz\n")
	if len(diags2) != 0 {
		t.Fatalf("unexpected diagnostics: %v", diags2)
	}
	if len(mod2.LinkLibs) != 2 || mod2.LinkLibs[0] != "sqlite3" || mod2.LinkLibs[1] != "z" {
		t.Fatalf("LinkLibs (bare) = %v, want [sqlite3 z]", mod2.LinkLibs)
	}
}
