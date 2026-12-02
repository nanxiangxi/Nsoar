package build

import (
	"Nsoar/codegen"
	"Nsoar/lexer"
	"Nsoar/parser"
	"testing"
)

func TestCheckPlatformCapabilities(t *testing.T) {
	src := "package main\nimport \"tls\"\nimport \"http\"\nfn main() {}\n"
	prog, diags := parser.Parse(lexer.Tokenize(src, "x.nsr"), "x.nsr")
	if diags.HasErrors() {
		t.Fatalf("parse: %v", diags.Errors())
	}
	p, err := codegen.GetPlatform("ios-arm64")
	if err != nil {
		t.Fatal(err)
	}
	got := checkPlatformCapabilities(prog, p)
	if len(got) != 2 {
		t.Fatalf("期望 2 条能力诊断，得到 %v", got)
	}
	desktop, _ := codegen.GetPlatform("linux-amd64")
	if got := checkPlatformCapabilities(prog, desktop); len(got) != 0 {
		t.Fatalf("桌面平台不应拒绝，得到 %v", got)
	}
}
