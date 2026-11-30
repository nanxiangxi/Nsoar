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
	_, facts, err := build.DiagnoseProjectFacts(dir, build.Options{})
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
