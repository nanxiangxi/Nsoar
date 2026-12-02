package semantic

import (
	"Nsoar/lexer"
	"Nsoar/parser"
	"strings"
	"testing"
)

func TestMobileProcessAPIGate(t *testing.T) {
	src := "package main\nimport \"os\"\nfn main()\n{\n    os.StartProcess(\"x\")\n    os.Exec(\"y\")\n}\n"
	for _, osName := range []string{"ios", "android", "harmonyos"} {
		toks := lexer.Tokenize(src, "x.nsr")
		prog, _ := parser.Parse(toks, "x.nsr")
		a := NewAnalyzer("x.nsr")
		a.TargetOS = osName
		_, _, diags := a.Analyze(prog)
		if diags.Count() < 2 {
			t.Fatalf("%s: 期望至少 2 条进程 API 诊断，得到 %d", osName, diags.Count())
		}
		if !strings.Contains(diags.Errors()[0].Message, "进程模型不可用") {
			t.Fatalf("%s: 诊断不明确: %s", osName, diags.Errors()[0].Message)
		}
	}
	toks := lexer.Tokenize(src, "x.nsr")
	prog, _ := parser.Parse(toks, "x.nsr")
	a := NewAnalyzer("x.nsr")
	a.TargetOS = "linux"
	_, _, diags := a.Analyze(prog)
	if diags.Count() != 0 {
		t.Fatalf("桌面不应拒绝: %v", diags.Errors())
	}
}
