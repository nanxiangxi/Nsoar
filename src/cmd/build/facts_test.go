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
	_, facts, err := DiagnoseProjectFacts(dir, Options{})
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
