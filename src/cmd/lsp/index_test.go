package lsp

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWordAtAndPrefix(t *testing.T) {
	text := "fn main() {\n    val abc = abc + 1\n}\n"
	w, start := wordAt(text, 1, 9)
	if w != "abc" || start != 8 {
		t.Fatalf("wordAt=%q,%d", w, start)
	}
	if p := completionPrefix(text, 1, 10); p != "ab" {
		t.Fatalf("prefix=%q", p)
	}
}

func TestProjectIndexDefinitionAndCompletion(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a.nsr")
	b := filepath.Join(dir, "b.nsr")
	os.WriteFile(filepath.Join(dir, "nsoar.mod"), []byte("name = \"demo\"\nversion = \"0.1.0\"\nnsoar = \"0.0.1\"\n"), 0644)
	os.WriteFile(a, []byte("package main\n\nstruct Point {\n    x i64\n}\n\nfn helper() {\n    val local = 1\n}\n"), 0644)
	os.WriteFile(b, []byte("package main\n\nfn main() {\n    helper()\n}\n"), 0644)

	idx := buildProjectIndex(dir)
	sym := idx.findDefinition("helper", b, 3)
	if sym == nil || filepath.Base(sym.File) != "a.nsr" || sym.Line != 7 {
		t.Fatalf("definition=%+v", sym)
	}
	if idx.findDefinition("Point", b, 3) == nil {
		t.Fatal("Point not indexed")
	}
	items := idx.completions("package main\n\nfn main() {\n    hel", "hel")
	found := false
	for _, it := range items {
		if it["label"] == "helper" {
			found = true
		}
	}
	if !found {
		t.Fatalf("helper missing from completions: %v", items)
	}
}

func TestImportsAndMemberContext(t *testing.T) {
	text := "package main\n\nimpt \"fmt\"\nimpt f \"strlib\"\n\nfn main()\n{\n    fmt.Pri\n}\n"
	imps := importsOf(text, "x.nsr")
	if imps["fmt"] != "fmt" || imps["f"] != "strlib" {
		t.Fatalf("imports=%v", imps)
	}
	q, p, ok := memberContext(text, 7, 11)
	if !ok || q != "fmt" || p != "Pri" {
		t.Fatalf("memberContext=%q,%q,%v", q, p, ok)
	}
	q2, ok2 := qualifiedNameAt(text, 7, 9) // Println 中间
	if !ok2 || q2 != "fmt" {
		t.Fatalf("qualifiedNameAt=%q,%v", q2, ok2)
	}
}

func TestPackageDirInternalAndReferences(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "nsoar.mod"), []byte("name = \"demo\"\nversion = \"0.1.0\"\nnsoar = \"0.0.1\"\n"), 0644)
	os.MkdirAll(filepath.Join(dir, "sub"), 0755)
	os.WriteFile(filepath.Join(dir, "a.nsr"), []byte("package main\n\nfn helper() {\n}\n\nfn main() {\n    helper()\n}\n"), 0644)
	if got := packageDir(dir, "demo/sub"); got != filepath.Join(dir, "sub") {
		t.Fatalf("packageDir=%s", got)
	}
	locs := findReferences(dir, "helper")
	if len(locs) != 2 {
		t.Fatalf("references=%d %v", len(locs), locs)
	}
}

func TestRenameRespectsLocalShadowing(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "nsoar.mod"), []byte("name = \"demo\"\nversion = \"0.1.0\"\nnsoar = \"0.0.1\"\n"), 0644)
	text := "package main\n\nfn main()\n{\n    val x = 1\n    val y = x\n    {\n        val x = 2\n        val z = x\n    }\n    val w = x\n}\n"
	file := filepath.Join(dir, "main.nsr")
	os.WriteFile(file, []byte(text), 0644)
	// 光标在第 5 行（1-based）的 x 声明上：line=4, char=8。
	edits := renameEdits(dir, file, text, 4, 8, "renamed")
	ch, _ := edits["changes"].(map[string][]map[string]any)
	total := 0
	for _, es := range ch {
		total += len(es)
	}
	if total != 3 {
		t.Fatalf("expected 3 edits (decl + y + w), got %d: %v", total, edits)
	}
}

func TestRenameGlobalFunction(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "nsoar.mod"), []byte("name = \"demo\"\nversion = \"0.1.0\"\nnsoar = \"0.0.1\"\n"), 0644)
	a := "package main\n\nfn helper() {\n}\n"
	b := "package main\n\nfn main() {\n    helper()\n}\n"
	os.WriteFile(filepath.Join(dir, "a.nsr"), []byte(a), 0644)
	os.WriteFile(filepath.Join(dir, "b.nsr"), []byte(b), 0644)
	edits := renameEdits(dir, filepath.Join(dir, "a.nsr"), a, 2, 4, "util")
	ch, _ := edits["changes"].(map[string][]map[string]any)
	total := 0
	for _, es := range ch {
		total += len(es)
	}
	if total != 2 {
		t.Fatalf("expected 2 edits across files, got %d: %v", total, edits)
	}
}

func TestReferencesScopedLocal(t *testing.T) {
	dir := t.TempDir()
	text := "package main\n\nfn main()\n{\n    val x = 1\n    val y = x\n    {\n        val x = 2\n        val z = x\n    }\n    val w = x\n}\n"
	file := filepath.Join(dir, "main.nsr")
	os.WriteFile(file, []byte(text), 0644)
	locs := referencesScoped(dir, file, text, 4, 8)
	if len(locs) != 3 {
		t.Fatalf("expected 3 local refs, got %d: %v", len(locs), locs)
	}
}

func TestRenameParamAndForAndMatch(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "nsoar.mod"), []byte("name = \"demo\"\nversion = \"0.1.0\"\nnsoar = \"0.0.1\"\n"), 0644)
	paramText := "package main\n\nfn f(x i64) i64\n{\n    r> x\n}\n"
	pf := filepath.Join(dir, "p.nsr")
	os.WriteFile(pf, []byte(paramText), 0644)
	edits := renameEdits(dir, pf, paramText, 2, 5, "n")
	ch, _ := edits["changes"].(map[string][]map[string]any)
	total := 0
	for _, es := range ch {
		total += len(es)
	}
	if total != 2 {
		t.Fatalf("param rename expected 2, got %d: %v", total, edits)
	}

	forText := "package main\n\nfn main()\n{\n    for i, v in []i64{1}\n    {\n        val a = i\n        val b = v\n    }\n}\n"
	ff := filepath.Join(dir, "f.nsr")
	os.WriteFile(ff, []byte(forText), 0644)
	edits = renameEdits(dir, ff, forText, 4, 8, "idx")
	ch, _ = edits["changes"].(map[string][]map[string]any)
	total = 0
	for _, es := range ch {
		total += len(es)
	}
	if total != 2 {
		t.Fatalf("for rename expected 2, got %d: %v", total, edits)
	}

	matchText := "package main\n\nenum E\n{\n    A(x i64)\n}\n\nfn main()\n{\n    val e := E.A(1)\n    match e\n    {\n        E.A(x) =>\n        {\n            val y = x\n        }\n        _ => {}\n    }\n}\n"
	mf := filepath.Join(dir, "m.nsr")
	os.WriteFile(mf, []byte(matchText), 0644)
	edits = renameEdits(dir, mf, matchText, 12, 12, "val")
	ch, _ = edits["changes"].(map[string][]map[string]any)
	total = 0
	for _, es := range ch {
		total += len(es)
	}
	if total != 2 {
		t.Fatalf("match rename expected 2, got %d: %v", total, edits)
	}
}

func TestTypeIndexAndLocalMemberType(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "nsoar.mod"), []byte("name = \"demo\"\nversion = \"0.1.0\"\nnsoar = \"0.0.1\"\n"), 0644)
	src := "package main\n\nstruct Point\n{\n    x i64\n    y i64\n}\n\nimpl Point\n{\n    fn self Sum() i64\n    {\n        r> self.x + self.y\n    }\n}\n"
	os.WriteFile(filepath.Join(dir, "p.nsr"), []byte(src), 0644)
	pt := buildTypeIndex(dir)
	ms := pt.members("Point")
	if len(ms) != 3 {
		t.Fatalf("Point members=%d %v", len(ms), ms)
	}
	if findMember(pt, "Point", "Sum") == nil || findMember(pt, "Point", "x") == nil {
		t.Fatal("missing field/method in type index")
	}

	use := "package main\n\nfn main()\n{\n    val p Point\n    p.\n}\n"
	uf := filepath.Join(dir, "u.nsr")
	os.WriteFile(uf, []byte(use), 0644)
	_, typ, ok := localQualifierType(use, uf, 5, 6, pt, nil)
	if !ok || typ != "Point" {
		t.Fatalf("localQualifierType=%q,%v", typ, ok)
	}
}

func TestSignatureContext(t *testing.T) {
	text := "fmt.Println(a, b)\n"
	qual, name, active, ok := signatureContext(text, 0, 16) // b 前
	if !ok || qual != "fmt" || name != "Println" || active != 1 {
		t.Fatalf("sig=%q,%q,%d,%v", qual, name, active, ok)
	}
	_, n2, a2, ok2 := signatureContext("helper(1, 2)", 0, 11)
	if !ok2 || n2 != "helper" || a2 != 1 {
		t.Fatalf("plain sig=%q,%d,%v", n2, a2, ok2)
	}
}

func TestShorthandMatchScope(t *testing.T) {
	dir := t.TempDir()
	src := "package main\n\nenum E\n{\n    A(x i64)\n}\n\nfn main()\n{\n    val e := E.A(1)\n    match e\n    {\n        E.A(x) => x\n    }\n    val x = 2\n}\n"
	f := filepath.Join(dir, "m.nsr")
	os.WriteFile(f, []byte(src), 0644)
	edits := renameEdits(dir, f, src, 12, 12, "v")
	ch, _ := edits["changes"].(map[string][]map[string]any)
	total := 0
	for _, es := range ch {
		total += len(es)
	}
	if total != 2 {
		t.Fatalf("shorthand match rename expected 2, got %d: %v", total, edits)
	}
}

func TestReturnTypeInferenceAndMethodSignature(t *testing.T) {
	dir := t.TempDir()
	src := "package main\n\nstruct Point\n{\n    x i64\n}\n\nimpl Point\n{\n    fn self Sum(extra i64) i64\n    {\n        r> self.x + extra\n    }\n}\n\nfn NewPoint() : Point\n{\n    r> Point { x: 1 }\n}\n"
	os.WriteFile(filepath.Join(dir, "p.nsr"), []byte(src), 0644)
	pt := buildTypeIndex(dir)
	if m := findMember(pt, "Point", "Sum"); m == nil || len(m.Params) != 1 || m.Params[0].Name != "extra" {
		t.Fatalf("method params: %+v", m)
	}
	if fi := findFunc(pt, "NewPoint"); fi == nil || fi.ReturnType != "Point" {
		t.Fatalf("return type: %+v", fi)
	}
	use := "package main\n\nfn main()\n{\n    val p := NewPoint()\n    p.\n}\n"
	uf := filepath.Join(dir, "u.nsr")
	os.WriteFile(uf, []byte(use), 0644)
	_, typ, ok := localQualifierType(use, uf, 5, 6, pt, nil)
	if !ok || typ != "Point" {
		t.Fatalf("inferred type=%q,%v", typ, ok)
	}
}

// TestStdNewAPIsVisibleToCompletion 保证近期新增的标准库 API 会被 LSP
// 的 import 包索引收集到（`pkg.Func` 补全依赖 memberCompletions）。
func TestStdNewAPIsVisibleToCompletion(t *testing.T) {
	std := stdlibRoot()
	if std == "" {
		t.Skip("找不到标准库根目录")
	}
	cases := []struct {
		pkg    string
		prefix string
		want   []string
	}{
		{"tls", "Con", []string{"Connect", "ConnectInsecure"}},
		{"tls", "Listen", []string{"Listen", "ListenPFX"}},
		{"http", "Do", []string{"Do", "DoInsecure", "DoTimeoutInsecure"}},
		{"http", "ReadRequest", []string{"ReadRequest", "ReadRequestTLS"}},
		{"http", "WriteResponse", []string{"WriteResponse", "WriteResponseTLS"}},
		{"os", "Start", []string{"StartProcessArgv"}},
		{"os", "File", []string{"FileMode"}},
		{"os", "Argv", []string{"Argv"}},
		{"time", "Unix", []string{"UnixMs"}},
		{"log", "Level", []string{"LevelDebug", "LevelInfo", "LevelWarn", "LevelError"}},
		{"log", "", []string{"SetLevel", "Debug", "Info", "Warn", "Error"}},
		{"rand", "", []string{"Rng", "Seed", "Int", "Intn", "Float", "Bool"}},
		{"flag", "", []string{"Parse", "Args"}},
		{"crypto", "Hmac", []string{"HmacSha256", "HmacSha256Hex"}},
		{"crypto", "Random", []string{"RandomBytes"}},
		{"hash", "Sha256", []string{"Sha256", "Sha256Hex"}},
		{"compress", "", []string{"Compress", "Decompress"}},
		{"compress", "Zip", []string{"ZipCount", "ZipNameAt", "ZipExtract", "ZipSafeName"}},
	}
	for _, c := range cases {
		dir := versionedDir(filepath.Join(std, c.pkg))
		if dir == "" {
			t.Fatalf("找不到包目录 %s", c.pkg)
		}
		idx := buildProjectIndex(dir)
		got := map[string]bool{}
		for _, item := range idx.memberCompletions(c.prefix) {
			got[item["label"].(string)] = true
		}
		for _, name := range c.want {
			if !got[name] {
				t.Errorf("%s.%s 补全缺少 %s（候选 %v）", c.pkg, c.prefix, name, got)
			}
		}
	}
}

// TestCompletionUsesImptKeyword 补全关键字表必须是 impt，不能残留旧关键字。
func TestCompletionUsesImptKeyword(t *testing.T) {
	dir := t.TempDir()
	idx := buildProjectIndex(dir)
	items := idx.completions("package main\n\nimp", "imp")
	got := map[string]bool{}
	for _, it := range items {
		got[it["label"].(string)] = true
	}
	if !got["impt"] {
		t.Fatalf("补全缺少 impt（候选 %v）", got)
	}
	if got["import"] {
		t.Fatalf("补全不应再提供旧关键字 import（候选 %v）", got)
	}
}
