import os, re, collections

root = r"E:\Nsoar"
skip = [".git", os.sep + "build", "llvm", os.sep + "pkg" + os.sep]
kw = ["package", "import", "type", "struct", "enum", "interface", "impl", "fn",
      "intrinsic", "extern", "linkname", "val", "mut", "thread_local",
      "thread_local_as", "if", "else", "switch", "select", "case", "default",
      "for", "break", "continue", "in", "match", "defer", "spawn", "scope",
      "try_scope", "unsafe"]

comment_line = re.compile("//[^\\n]*")
comment_block = re.compile("/\\*.*?\\*/", re.S)
string_lit = re.compile('"(?:\\\\.|[^"\\\\])*"')

counts = collections.Counter()
files = 0
for dp, _, fs in os.walk(root):
    if any(s in dp for s in skip):
        continue
    for fn in fs:
        if not fn.endswith(".nsr"):
            continue
        files += 1
        try:
            text = open(os.path.join(dp, fn), encoding="utf-8", errors="ignore").read()
        except Exception:
            continue
        text = comment_line.sub("", text)
        text = comment_block.sub("", text)
        text = string_lit.sub('""', text)
        for w in kw:
            if re.search("(?<![A-Za-z0-9_])" + w + "(?![A-Za-z0-9_])", text):
                counts[w] += 1

print("files:", files)
print(", ".join("%s=%d" % (w, counts[w]) for w in kw))
print("未出现:", [w for w in kw if counts[w] == 0])
