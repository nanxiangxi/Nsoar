package fmtcmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFormatIndentAndWhitespace(t *testing.T) {
	in := "package main\n\nfn main() {\n  if true {\n   x()\n  }\n}\n"
	want := "package main\n\nfn main() {\n    if true {\n        x()\n    }\n}\n"
	if got := Format(in); got != want {
		t.Fatalf("got:\n%q\nwant:\n%q", got, want)
	}
}

func TestFormatIgnoresBracesInStringsAndComments(t *testing.T) {
	in := "fn main() {\n  s := \"{ }\"\n  // } }\n  /* { */\n  c := '}'\n}\n"
	want := "fn main() {\n    s := \"{ }\"\n    // } }\n    /* { */\n    c := '}'\n}\n"
	if got := Format(in); got != want {
		t.Fatalf("got:\n%q\nwant:\n%q", got, want)
	}
}

func TestFormatMultilineStringPreserved(t *testing.T) {
	in := "fn main() {\n  s := \"line1\n  keep me\n\"\n}\n"
	want := "fn main() {\n    s := \"line1\n  keep me\n\"\n}\n"
	if got := Format(in); got != want {
		t.Fatalf("got:\n%q\nwant:\n%q", got, want)
	}
}

func TestFormatClosingBraceAlignment(t *testing.T) {
	in := "fn f() {\n    if x {\n        y()\n        } else {\n        z()\n    }\n}\n"
	want := "fn f() {\n    if x {\n        y()\n    } else {\n        z()\n    }\n}\n"
	if got := Format(in); got != want {
		t.Fatalf("got:\n%q\nwant:\n%q", got, want)
	}
}

func TestFormatCRLFAndFinalNewline(t *testing.T) {
	in := "package main\r\nfn main() {\r\n}\r\n"
	want := "package main\nfn main() {\n}\n"
	if got := Format(in); got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

// TestFormatIdempotentOnRepository 遍历仓库里所有 .nsr 源文件，断言
// Format(Format(x)) == Format(x)。格式化是安全 rewrite，任何非幂等情况
// 都会让 `nsoar fmt --check` 在第二次运行时仍然报脏，破坏 CI/编辑器集成。
func TestFormatIdempotentOnRepository(t *testing.T) {
	root := filepath.Join("..", "..", "..")
	count := 0
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil || info == nil {
			return nil
		}
		if info.IsDir() {
			switch info.Name() {
			case ".git", "llvm", "node_modules", "build":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".nsr") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		once := Format(string(data))
		twice := Format(once)
		if once != twice {
			t.Errorf("Format 非幂等: %s", path)
		}
		count++
		return nil
	})
	if err != nil {
		t.Fatalf("遍历仓库失败: %v", err)
	}
	if count < 100 {
		t.Fatalf("只检查了 %d 个 .nsr 文件，路径解析有误？", count)
	}
}
