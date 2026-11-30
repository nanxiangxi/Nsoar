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
nsoar = "0.0"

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
	if mod.Name != "myproject" || mod.Version != "1.2.3" || mod.Nsoar != "0.0" {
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
	mod.Nsoar = "0.0"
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

// TestNsoarVersionCompat 校验 nsoar 字段与编译器版本的兼容性检查。
//
// 该字段规范称「信息字段」，但完全不校验等于误导：用户在 mod 里写
// `nsoar = "99.99"` 却毫无提示。这里锁定规则——主版本必须相同，
// 0.x 阶段还要求次版本相同。
func TestNsoarVersionCompat(t *testing.T) {
	cases := []struct {
		declared string
		wantDiag bool
	}{
		{"", false},      // 未声明：不校验
		{"0.0", false},   // 与 0.0.1 兼容
		{"0.0.1", false}, // 精确匹配
		{"0.1", true},    // 0.x 阶段次版本不同
		{"1.0", true},    // 主版本不同
		{"99.99", true},  // 主版本不同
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
	}
}
