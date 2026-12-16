package module

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLockRoundTrip(t *testing.T) {
	lf := &LockFile{
		LockVersion: LockVersion,
		Packages: []LockEntry{
			{Name: "network/http", Version: "1.2.3", Source: LockSourceLocal, Checksum: "sha256:def"},
			{Name: "fmt", Version: "1.0.0", Source: LockSourceStdlib, Checksum: "sha256:abc"},
		},
	}
	text := lf.Format()
	if !strings.Contains(text, "# nsoar.lock") || !strings.Contains(text, "lock_version = 1") {
		t.Errorf("锁文件头不完整:\n%s", text)
	}
	if strings.Index(text, `"fmt"`) > strings.Index(text, `"network/http"`) {
		t.Errorf("锁条目未排序:\n%s", text)
	}
	parsed, err := ParseLockContent(text)
	if err != nil {
		t.Fatalf("ParseLockContent: %v\n%s", err, text)
	}
	if len(parsed.Packages) != 2 || parsed.Packages[0].Name != "fmt" ||
		parsed.Packages[1].Checksum != "sha256:def" {
		t.Errorf("parsed = %+v", parsed.Packages)
	}
}

func TestLockParseErrors(t *testing.T) {
	cases := []struct {
		name    string
		content string
		want    string
	}{
		{"bad version", "lock_version = 9\n", "不支持的 lock_version"},
		{"unknown table", "lock_version = 1\n[[other]]\n", "未知的表"},
		{"missing name", "lock_version = 1\n[[packages]]\nversion = \"1.0.0\"\n", "缺少 name"},
		{"duplicate", "lock_version = 1\n[[packages]]\nname = \"fmt\"\nversion = \"1.0.0\"\n[[packages]]\nname = \"fmt\"\nversion = \"1.0.0\"\n", "重复出现"},
		{"bad source", "lock_version = 1\n[[packages]]\nname = \"fmt\"\nversion = \"1.0.0\"\nsource = \"ftp\"\n", "source 'ftp' 非法"},
		{"unknown field", "lock_version = 1\n[[packages]]\nname = \"fmt\"\nversion = \"1.0.0\"\nfoo = \"x\"\n", "未知字段 'foo'"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := ParseLockContent(c.content)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("err = %v, want contains %q", err, c.want)
			}
		})
	}
}

func TestLockFlatLayoutRoundTrip(t *testing.T) {
	// 扁平布局（无版本目录）解析出的 Version 为空：Format 写出的锁文件
	// 必须能被 ParseLockContent 原样读回。
	lf := &LockFile{Packages: []LockEntry{{Name: "flat/lib", Source: LockSourceLocal}}}
	text := lf.Format()
	parsed, err := ParseLockContent(text)
	if err != nil {
		t.Fatalf("ParseLockContent: %v\n%s", err, text)
	}
	if len(parsed.Packages) != 1 || parsed.Packages[0].Version != "" {
		t.Errorf("parsed = %+v", parsed.Packages)
	}
}

func TestLockWriteFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nsoar.lock")
	lf := &LockFile{Packages: []LockEntry{{Name: "fmt", Version: "1.0.0", Source: LockSourceStdlib}}}
	if err := lf.WriteFile(path); err != nil {
		t.Fatal(err)
	}
	loaded, err := ParseLockFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Packages) != 1 || loaded.Packages[0].Name != "fmt" {
		t.Errorf("loaded = %+v", loaded.Packages)
	}
}

func TestComputeChecksum(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.nsr"), []byte("package a\n"), 0644)
	os.WriteFile(filepath.Join(dir, "b.nsr"), []byte("package a\n"), 0644)
	os.MkdirAll(filepath.Join(dir, "sub"), 0755)
	os.WriteFile(filepath.Join(dir, "sub", "c.nsr"), []byte("package a\n"), 0644)

	sum1, err := ComputeChecksum(dir, []string{"a.nsr", "b.nsr"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(sum1, "sha256:") || len(sum1) != len("sha256:")+64 {
		t.Errorf("checksum 格式非法: %s", sum1)
	}
	// 顺序无关
	sum2, _ := ComputeChecksum(dir, []string{"b.nsr", "a.nsr"})
	if sum1 != sum2 {
		t.Errorf("校验和依赖输入顺序: %s vs %s", sum1, sum2)
	}
	// 内容变化 → 校验和变化
	os.WriteFile(filepath.Join(dir, "b.nsr"), []byte("package a\n// changed\n"), 0644)
	sum3, _ := ComputeChecksum(dir, []string{"a.nsr", "b.nsr"})
	if sum1 == sum3 {
		t.Error("内容变化后校验和未变化")
	}
	// 子目录文件可参与
	if _, err := ComputeChecksum(dir, []string{"sub/c.nsr"}); err != nil {
		t.Errorf("子目录文件校验失败: %v", err)
	}
}

func TestCompareLock(t *testing.T) {
	locked := &LockFile{Packages: []LockEntry{
		{Name: "fmt", Version: "1.0.0", Source: LockSourceStdlib, Checksum: "sha256:a"},
		{Name: "old/x", Version: "1.0.0", Source: LockSourceLocal},
	}}
	actual := []LockEntry{
		{Name: "fmt", Version: "1.0.0", Source: LockSourceStdlib, Checksum: "sha256:b"},
		{Name: "new/y", Version: "2.0.0", Source: LockSourceLocal},
	}
	rep := CompareLock(locked, actual)
	if rep.OK() {
		t.Fatal("期望校验失败")
	}
	joined := rep.Error()
	for _, want := range []string{"校验和不符", "多余锁定", "未锁定"} {
		if !strings.Contains(joined, want) {
			t.Errorf("报告缺少 %q:\n%s", want, joined)
		}
	}

	// 完全一致
	same := []LockEntry{{Name: "fmt", Version: "1.0.0", Source: LockSourceStdlib, Checksum: "sha256:a"}}
	if rep := CompareLock(&LockFile{Packages: same}, same); !rep.OK() {
		t.Errorf("一致时应通过: %s", rep.Error())
	}
}
