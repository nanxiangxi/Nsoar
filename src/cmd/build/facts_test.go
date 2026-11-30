package build

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDiagnoseProjectFactsRecordsExprTypes(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "nsoar.mod"), []byte("name = \"facts\"\nversion = \"0.1.0\"\nnsoar = \"0.0.1\"\n"), 0644)
	src := `package main

struct Point
{
    x i64
}

fn NewPoint() : Point
{
    r> Point { x: 1 }
}

fn main()
{
    val p := NewPoint()
    val q := p.x + 1
}
`
	os.WriteFile(filepath.Join(dir, "main.nsr"), []byte(src), 0644)
	_, facts, _, err := DiagnoseProjectFacts(dir, Options{})
	if err != nil {
		t.Fatalf("diagnose: %v", err)
	}
	foundPoint := false
	for _, typ := range facts {
		if strings.Contains(typ, "Point") {
			foundPoint = true
			break
		}
	}
	if !foundPoint {
		t.Fatalf("no Point fact in %d facts: %v", len(facts), facts)
	}
}

func TestDiagnoseProjectFactsRecordsDeclFacts(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "nsoar.mod"), []byte("name = \"decl\"\nversion = \"0.1.0\"\nnsoar = \"0.0.1\"\n"), 0644)
	src := `package main

struct Point
{
    x i64
}

impl Point
{
    fn self Sum(extra i64) : i64
    {
        r> self.x + extra
    }
}

fn NewPoint() : Point
{
    r> Point { x: 1 }
}

fn main()
{
    val p := NewPoint()
    val q := p.x
}
`
	os.WriteFile(filepath.Join(dir, "main.nsr"), []byte(src), 0644)
	_, _, facts, err := DiagnoseProjectFacts(dir, Options{})
	if err != nil {
		t.Fatalf("diagnose: %v", err)
	}
	pt := facts.Types["Point"]
	if pt == nil || len(pt.Fields) != 1 || pt.Fields[0].Name != "x" || pt.Fields[0].Type != "i64" {
		t.Fatalf("Point facts: %+v", pt)
	}
	if len(pt.Methods) != 1 || pt.Methods[0].Name != "Sum" || len(pt.Methods[0].Params) != 1 || pt.Methods[0].Params[0].Type != "i64" {
		t.Fatalf("Sum facts: %+v", pt.Methods)
	}
	fn := facts.Funcs["NewPoint"]
	if fn == nil || fn.Return != "struct Point" {
		t.Fatalf("NewPoint facts: %+v", fn)
	}
}
