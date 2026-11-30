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

func TestDiagnoseProjectFactsRecordsGenericAndInterface(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "nsoar.mod"), []byte("name = \"generic\"\nversion = \"0.1.0\"\nnsoar = \"0.0.1\"\n"), 0644)
	src := `package main

import "fmt"

interface Display
{
    fn toString(self) : string
}

struct Box<T>
{
    value T
}

impl<T> Box<T>
{
    fn self Get() : T
    {
        r> self.value
    }
}

fn describe<T: Display>(v T) : string
{
    r> v.toString()
}

struct Item
{
    x i64
}

impl Item : Display
{
    fn self toString() : string
    {
        r> "item"
    }
}

fn main()
{
    val b := Box<i64> { value: 42 }
    fmt.Println(fmt.ToString(b.Get()))
    fmt.Println(describe(Item { x: 1 }))
}
`
	os.WriteFile(filepath.Join(dir, "main.nsr"), []byte(src), 0644)
	_, _, facts, err := DiagnoseProjectFacts(dir, Options{})
	if err != nil {
		t.Fatalf("diagnose: %v", err)
	}
	box := facts.Types["Box<i64>"]
	if box == nil || len(box.Fields) != 1 || box.Fields[0].Name != "value" || box.Fields[0].Type != "i64" {
		t.Fatalf("Box facts: %+v", box)
	}
	if len(box.Methods) != 1 || box.Methods[0].Name != "Get" || box.Methods[0].Return != "i64" {
		t.Fatalf("Box methods: %+v", box.Methods)
	}
	display := facts.Interfaces["Display"]
	if display == nil || len(display.Methods) != 1 || display.Methods[0].Name != "toString" {
		t.Fatalf("Display facts: %+v", display)
	}
	if got := facts.Constraints["describe.T"]; got != "Display" {
		t.Fatalf("constraint describe.T=%q", got)
	}
}
