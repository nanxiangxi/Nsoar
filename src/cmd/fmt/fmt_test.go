package fmtcmd

import "testing"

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
