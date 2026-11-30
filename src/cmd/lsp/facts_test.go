package lsp

import (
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
