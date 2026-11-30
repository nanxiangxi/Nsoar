package lsp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"Nsoar/cmd/build"
	"Nsoar/core"
)

func TestLspSemanticFactsFlow(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "nsoar.mod"), []byte("name = \"factlsp\"\nversion = \"0.1.0\"\nnsoar = \"0.0.1\"\n"), 0644)
	src := "package main\n\nstruct Point\n{\n    x i64\n}\n\nfn main()\n{\n    val p := Point { x: 1 }\n    val q := p.x\n}\n"
	path := filepath.Join(dir, "main.nsr")
	os.WriteFile(path, []byte(src), 0644)
	_, facts, _, err := build.DiagnoseProjectFacts(dir, build.Options{})
	if err != nil {
		t.Fatalf("diagnose: %v", err)
	}
	s := newServer(nil, os.Stdout)
	for pos, typ := range facts {
		s.facts[factKey(pos.File, pos.Line, pos.Column)] = typ
	}
	// 光标在 `p.x` 的 p 上：line=11(0-based 10), col=14(0-based 13)。
	_, typ, ok := localQualifierType(src, path, 10, 15, nil, s.typeFact)
	if !ok || !strings.Contains(typ, "Point") {
		t.Fatalf("semantic fact type=%q,%v (facts=%d)", typ, ok, len(facts))
	}
	_ = core.SourcePos{}
}

func TestLspDeclFactsDriveTypeIndex(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "nsoar.mod"), []byte("name = \"decl\"\nversion = \"0.1.0\"\nnsoar = \"0.0.1\"\n"), 0644)
	src := "package main\n\nstruct Point\n{\n    x i64\n}\n\nimpl Point\n{\n    fn self Sum(extra i64) : i64\n    {\n        r> self.x + extra\n    }\n}\n\nfn NewPoint() : Point\n{\n    r> Point { x: 1 }\n}\n\nfn main()\n{\n    val p := NewPoint()\n    val q := p.x\n}\n"
	os.WriteFile(filepath.Join(dir, "main.nsr"), []byte(src), 0644)
	_, _, decls, err := build.DiagnoseProjectFacts(dir, build.Options{})
	if err != nil {
		t.Fatalf("diagnose: %v", err)
	}
	pt := buildTypeIndex(dir)
	applyDeclFacts(pt, decls, dir)
	got := pt.members("Point")
	if len(got) != 2 {
		t.Fatalf("Point members=%d %v", len(got), got)
	}
	if got[0].Type != "i64" || got[1].Name != "Sum" || len(got[1].Params) != 1 || got[1].Params[0].Type != "i64" {
		t.Fatalf("semantic members=%+v", got)
	}
	fn := pt.Funcs["NewPoint"]
	if fn == nil || fn.ReturnType != "Point" {
		t.Fatalf("NewPoint=%+v", fn)
	}
}

func TestLspGenericAndInterfaceFacts(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "nsoar.mod"), []byte("name = \"gen\"\nversion = \"0.1.0\"\nnsoar = \"0.0.1\"\n"), 0644)
	src := "package main\n\ninterface Display\n{\n    fn toString(self) : string\n}\n\nstruct Box<T>\n{\n    value T\n}\n\nimpl<T> Box<T>\n{\n    fn self Get() : T\n    {\n        r> self.value\n    }\n}\n\nfn describe<T: Display>(v T) : string\n{\n    r> v.toString()\n}\n\nfn main()\n{\n    val b := Box<i64> { value: 42 }\n    val n := b.Get()\n}\n"
	os.WriteFile(filepath.Join(dir, "main.nsr"), []byte(src), 0644)
	_, _, decls, err := build.DiagnoseProjectFacts(dir, build.Options{})
	if err != nil {
		t.Fatalf("diagnose: %v", err)
	}
	pt := buildTypeIndex(dir)
	applyDeclFacts(pt, decls, dir)

	box := pt.members("Box<i64>")
	if len(box) != 2 || box[0].Name != "value" || box[0].Type != "i64" ||
		box[1].Name != "Get" || box[1].Type != "i64" {
		t.Fatalf("generic members=%+v", box)
	}
	constrained := pt.allMembers("T")
	if len(constrained) != 1 || constrained[0].Name != "toString" {
		t.Fatalf("constraint members=%+v", constrained)
	}
	if m := findMember(pt, "T", "toString"); m == nil {
		t.Fatal("constraint method findMember failed")
	}
}

func TestLspCompletionUsesGenericConstraint(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "nsoar.mod"), []byte("name = \"gen\"\nversion = \"0.1.0\"\nnsoar = \"0.0.1\"\n"), 0644)
	src := "package main\n\ninterface Display\n{\n    fn toString(self) : string\n}\n\nfn describe<T: Display>(v T) : string\n{\n    r> v.to\n}\n\nfn main()\n{\n}\n"
	path := filepath.Join(dir, "main.nsr")
	os.WriteFile(path, []byte(src), 0644)
	_, facts, decls, err := build.DiagnoseProjectFacts(dir, build.Options{})
	if err != nil {
		t.Fatalf("diagnose: %v", err)
	}
	var out strings.Builder
	s := newServer(nil, &out)
	s.facts[factKey(path, 1, 1)] = "keep"
	for pos, typ := range facts {
		s.facts[factKey(pos.File, pos.Line, pos.Column)] = typ
	}
	s.declFacts = decls
	uri := pathToURI(path)
	s.docs[uri] = src
	params := `{"textDocument":{"uri":"` + uri + `"},"position":{"line":9,"character":11}}`
	s.handle(&rpcRequest{
		ID:     json.RawMessage("1"),
		Method: "textDocument/completion",
		Params: json.RawMessage(params),
	})
	if !strings.Contains(out.String(), `"label":"toString"`) {
		t.Fatalf("completion missing toString: %s", out.String())
	}
}
