package new

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCreateProject(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "myapp")
	if err := Create(dir); err != nil {
		t.Fatalf("Create: %v", err)
	}
	for _, name := range []string{"nsoar.mod", "main.nsr", ".gitignore"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Errorf("缺少 %s: %v", name, err)
		}
	}
	data, err := os.ReadFile(filepath.Join(dir, "nsoar.mod"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `name = "myapp"`) {
		t.Errorf("nsoar.mod = %s", data)
	}
	mainSrc, _ := os.ReadFile(filepath.Join(dir, "main.nsr"))
	if !strings.Contains(string(mainSrc), "package main") {
		t.Errorf("main.nsr = %s", mainSrc)
	}
}

func TestCreateRejectsNonEmpty(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "x.txt"), []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := Create(dir); err == nil {
		t.Fatal("非空目录应被拒绝")
	}
}

func TestCreateRejectsBadModuleName(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "Bad-Name")
	if err := Create(dir); err == nil {
		t.Fatal("非法模块名应被拒绝")
	}
}

func TestCreateEmptyExistingDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "emptyproj")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := Create(dir); err != nil {
		t.Fatalf("空目录应允许: %v", err)
	}
}
