package build

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// 增量缓存的核心行为：写记录 → 命中 → 换输出路径（复制）→ 源文件变化 → 指纹失配。
func TestIncrementalKeyStableAndSensitive(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a.nsr")
	b := filepath.Join(dir, "b.nsr")
	writeFile(t, a, "package main\n")
	writeFile(t, b, "package main\n")

	k1, err := incrementalKey([]string{a, b}, "opts")
	if err != nil {
		t.Fatal(err)
	}
	// 顺序无关（内部排序）
	k2, err := incrementalKey([]string{b, a}, "opts")
	if err != nil {
		t.Fatal(err)
	}
	if k1 != k2 {
		t.Fatalf("指纹与文件顺序有关：%s != %s", k1, k2)
	}
	// 选项变化 → 指纹变
	k3, err := incrementalKey([]string{a, b}, "opts2")
	if err != nil {
		t.Fatal(err)
	}
	if k3 == k1 {
		t.Fatal("编译选项变化没有改变指纹")
	}
	// 文件内容变化 → 指纹变
	writeFile(t, b, "package main // changed\n")
	k4, err := incrementalKey([]string{a, b}, "opts")
	if err != nil {
		t.Fatal(err)
	}
	if k4 == k1 {
		t.Fatal("源文件内容变化没有改变指纹")
	}
}

func TestIncrementalStoreAndLookupCopies(t *testing.T) {
	t.Setenv("NSOAR_CACHE_DIR", t.TempDir())
	key := "deadbeefkey"
	exe := filepath.Join(t.TempDir(), "prog.exe")
	writeFile(t, exe, "binary-content")
	incrementalStore(key, exe, 1, 123*time.Millisecond)

	// 查询同一路径 → 命中
	rec, ok := incrementalLookup(key, exe)
	if !ok {
		t.Fatal("同路径查询未命中")
	}
	if rec.ExePath == "" {
		t.Fatal("命中记录没有产物路径")
	}
	// 另一个输出路径（模拟 nsoar run 的新临时目录）→ 命中并复制产物
	other := filepath.Join(t.TempDir(), "sub", "prog.exe")
	rec2, ok := incrementalLookup(key, other)
	if !ok {
		t.Fatal("不同输出路径查询未命中")
	}
	if rec2.ExePath != other {
		t.Fatalf("命中返回路径 = %q，期望 %q", rec2.ExePath, other)
	}
	got, err := os.ReadFile(other)
	if err != nil {
		t.Fatalf("未把缓存产物复制到目标路径: %v", err)
	}
	if string(got) != "binary-content" {
		t.Fatalf("复制内容不一致: %q", got)
	}
	// 删掉原产物后仍应命中（缓存目录里有副本）
	if err := os.Remove(exe); err != nil {
		t.Fatal(err)
	}
	if _, ok := incrementalLookup(key, other); !ok {
		t.Fatal("原产物被删后缓存副本应仍然可用")
	}
	// 键不同 → 不命中
	if _, ok := incrementalLookup("nope", other); ok {
		t.Fatal("未知键不应命中")
	}
}

func TestIncrementalDisabledByEnv(t *testing.T) {
	t.Setenv("NSOAR_NO_CACHE", "1")
	if incrementalEnabled() {
		t.Fatal("NSOAR_NO_CACHE=1 应关闭缓存")
	}
	t.Setenv("NSOAR_NO_CACHE", "")
	if !incrementalEnabled() {
		t.Fatal("默认应开启缓存")
	}
}
