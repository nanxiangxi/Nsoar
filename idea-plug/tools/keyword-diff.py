import re

# 从编译器 lexer/token.go 提取关键字表，与插件 NsoarTokenTypes.java 对照
token_go = r"E:\Nsoar\src\lexer\token.go"
java = r"E:\Nsoar\idea-plug\src\main\java\com\nsoar\ide\lexer\NsoarTokenTypes.java"

go = open(token_go, encoding="utf-8").read()
block = go.split("var keywords = map[string]TokenType{", 1)[1].split("}", 1)[0]
go_keywords = {}
for m in re.finditer(r'"([^"]+)"\s*:\s*([A-Z_0-9]+)', block):
    go_keywords[m.group(1)] = m.group(2)

j = open(java, encoding="utf-8").read()


def java_set(field):
    pattern = r"\b" + field + r'\.add\("([^"]+)"\)'
    return set(re.findall(pattern, j))


kw = java_set("KEYWORDS")
types = java_set("TYPE_KEYWORDS")
bool_lits = java_set("BOOLEAN_LITERALS")
nil_lits = java_set("NIL_LITERALS")

go_types = {k for k, v in go_keywords.items() if v.startswith("KW_")}
go_bool = {"true", "false"}
go_nil = {"nil"}
go_ctrl = set(go_keywords) - go_types - go_bool - go_nil
# r> / y> 由词法器特殊处理（字母紧跟 >），也按关键字处理
go_ctrl |= {"r>", "y>"}

print("compiler keywords:", len(go_keywords))
print("plugin KEYWORDS:", len(kw))
print("plugin TYPE_KEYWORDS:", len(types))
print()
print("missing in plugin KEYWORDS:", sorted(go_ctrl - kw))
print("extra in plugin KEYWORDS:", sorted(kw - go_ctrl))
print("missing in plugin TYPE_KEYWORDS:", sorted(go_types - types))
print("extra in plugin TYPE_KEYWORDS:", sorted(types - go_types))
print("boolean diff:", sorted(go_bool - bool_lits), sorted(bool_lits - go_bool))
print("nil diff:", sorted(go_nil - nil_lits), sorted(nil_lits - go_nil))
