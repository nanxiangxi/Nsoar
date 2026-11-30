package semantic

import "testing"

// 字符串返回新鲜度链路：拼接 → Join 型函数 → 方法 Build，调用方应判为
// 「新构造引用」（存储时免 retain；漏判每次多一份引用 → 泄漏）。
func TestStringReturnFreshChain(t *testing.T) {
	a := analyzeForSummary(t, `package test

struct B {
    parts []string
}

fn Join2(arr []string) : string {
    r> "x" + arr[0]
}

impl B {
    fn self Build() : string {
        r> Join2(self.parts)
    }
}

fn mk() : string {
    val b := B { parts: [] }
    r> b.Build()
}
`)
	if !a.StringReturnFresh("Join2") {
		t.Fatalf("Join2 应判为新构造字符串")
	}
	if !a.StringReturnFresh("Build") {
		t.Fatalf("方法 Build 应判为新构造字符串")
	}
	if !a.StringReturnFresh("B.Build") {
		t.Fatalf("限定名 B.Build 应判为新构造字符串")
	}
}
