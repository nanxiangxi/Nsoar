package build

import (
	"Nsoar/codegen"
	"Nsoar/lexer"
	"Nsoar/parser"
	"testing"
)

// checkPlatformCapabilities 的行为约定：
//   - Android / HarmonyOS：NDK 不带 libssl/libcrypto，tls/http 在编译期拒绝；
//   - iOS：SecureTransport **客户端**在 iOS SDK 中可用，不再拒绝；
//   - 桌面平台：全部放行。
func TestCheckPlatformCapabilities(t *testing.T) {
	src := "package main\nimpt \"tls\"\nimpt \"http\"\nfn main() {}\n"
	prog, diags := parser.Parse(lexer.Tokenize(src, "x.nsr"), "x.nsr")
	if diags.HasErrors() {
		t.Fatalf("parse: %v", diags.Errors())
	}

	// 无 TLS 后端的移动平台：两个导入都应被拒绝。
	for _, target := range []string{"android-arm64", "android-amd64", "harmonyos-arm64"} {
		p, err := codegen.GetPlatform(target)
		if err != nil {
			t.Fatalf("%s: %v", target, err)
		}
		if got := checkPlatformCapabilities(prog, p); len(got) != 2 {
			t.Fatalf("%s 期望 2 条能力诊断，得到 %v", target, got)
		}
	}

	// iOS 有 SecureTransport 客户端后端：不应拒绝。
	ios, err := codegen.GetPlatform("ios-arm64")
	if err != nil {
		t.Fatal(err)
	}
	if got := checkPlatformCapabilities(prog, ios); len(got) != 0 {
		t.Fatalf("iOS 有 TLS 客户端后端，不应拒绝，得到 %v", got)
	}

	// 桌面平台：不拒绝。
	desktop, _ := codegen.GetPlatform("linux-amd64")
	if got := checkPlatformCapabilities(prog, desktop); len(got) != 0 {
		t.Fatalf("桌面平台不应拒绝，得到 %v", got)
	}
}
