// Command fmt — 安全格式化：统一缩进（4 空格）、去行尾空白、行尾换行。
//
// 只调整**行首缩进与行尾空白**，不重排 token、不增删空行、不改字符串/
// 块注释内容。花括号深度在字符串/字符/行注释/块注释之外统计；多行字符串
// 与块注释的后续行原样保留。
package fmtcmd

import (
	"Nsoar/cli"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type Command struct{}

func (c *Command) Name() string  { return "fmt" }
func (c *Command) Usage() string { return "nsoar fmt [--check] [--stdout] [path...]" }
func (c *Command) Description() string {
	return "安全格式化 .nsr：缩进/行尾空白/文件末尾换行（不改 token）"
}

func (c *Command) Run(args []string) error {
	check := false
	stdout := false
	var paths []string
	for _, a := range args {
		switch a {
		case "--check":
			check = true
		case "--stdout":
			stdout = true
		case "--help", "-h":
			fmt.Println(c.Usage())
			return nil
		default:
			if strings.HasPrefix(a, "-") {
				return cli.UsageError("未知选项 %q", a)
			}
			paths = append(paths, a)
		}
	}
	if len(paths) == 0 {
		paths = []string{"."}
	}
	files, err := collect(paths)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return cli.UsageError("没有找到 .nsr 文件")
	}
	changed := 0
	for _, f := range files {
		orig, err := os.ReadFile(f)
		if err != nil {
			return fmt.Errorf("读取 %s: %v", f, err)
		}
		out := Format(string(orig))
		if out == string(orig) {
			continue
		}
		changed++
		if check {
			fmt.Println(f)
			continue
		}
		if stdout {
			fmt.Print(out)
			continue
		}
		if err := os.WriteFile(f, []byte(out), 0644); err != nil {
			return fmt.Errorf("写入 %s: %v", f, err)
		}
		fmt.Println("formatted " + f)
	}
	if check && changed > 0 {
		return cli.Errorf(cli.ExitGeneral, "%d 个文件需要格式化", changed)
	}
	return nil
}

func collect(paths []string) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	for _, p := range paths {
		st, err := os.Stat(p)
		if err != nil {
			return nil, err
		}
		if !st.IsDir() {
			if strings.HasSuffix(p, ".nsr") {
				abs, _ := filepath.Abs(p)
				if !seen[abs] {
					seen[abs] = true
					out = append(out, p)
				}
			}
			continue
		}
		err = filepath.WalkDir(p, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				switch d.Name() {
				case ".git", "pkg", "llvm", "node_modules":
					return filepath.SkipDir
				}
				return nil
			}
			if strings.HasSuffix(path, ".nsr") {
				abs, _ := filepath.Abs(path)
				if !seen[abs] {
					seen[abs] = true
					out = append(out, path)
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	sort.Strings(out)
	return out, nil
}

type scanState struct {
	block  bool
	str    bool
	char   bool
	escape bool
}

// Format 返回格式化后的源码。
func Format(src string) string {
	src = strings.ReplaceAll(src, "\r\n", "\n")
	src = strings.ReplaceAll(src, "\r", "\n")
	lines := strings.Split(src, "\n")
	// 末尾换行产生的空元素不参与缩进。
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	var b strings.Builder
	depth := 0
	st := scanState{}
	for _, raw := range lines {
		raw = strings.TrimRight(raw, " \t\r")
		// 多行字符串/块注释/字符字面量的续行：内容原样保留。
		if st.block || st.str || st.char {
			b.WriteString(raw)
			b.WriteByte('\n')
			scanLine(raw, &st)
			continue
		}
		content := strings.TrimLeft(raw, " \t")
		if content == "" {
			b.WriteByte('\n')
			continue
		}
		leadClose := 0
		for leadClose < len(content) && content[leadClose] == '}' {
			leadClose++
		}
		indent := depth - leadClose
		if indent < 0 {
			indent = 0
		}
		for i := 0; i < indent; i++ {
			b.WriteString("    ")
		}
		b.WriteString(content)
		b.WriteByte('\n')
		opens, closes := scanLine(content, &st)
		depth += opens - closes
		if depth < 0 {
			depth = 0
		}
	}
	return b.String()
}

// scanLine 统计行内（字符串/注释之外）的花括号，并更新跨行状态。
func scanLine(s string, st *scanState) (opens, closes int) {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if st.block {
			if c == '*' && i+1 < len(s) && s[i+1] == '/' {
				st.block = false
				i++
			}
			continue
		}
		if st.str {
			if st.escape {
				st.escape = false
				continue
			}
			if c == '\\' {
				st.escape = true
			} else if c == '"' {
				st.str = false
			}
			continue
		}
		if st.char {
			if st.escape {
				st.escape = false
				continue
			}
			if c == '\\' {
				st.escape = true
			} else if c == '\'' {
				st.char = false
			}
			continue
		}
		if c == '/' && i+1 < len(s) {
			if s[i+1] == '/' {
				break
			}
			if s[i+1] == '*' {
				st.block = true
				i++
				continue
			}
		}
		switch c {
		case '"':
			st.str = true
			st.escape = false
		case '\'':
			st.char = true
			st.escape = false
		case '{':
			opens++
		case '}':
			closes++
		}
	}
	return opens, closes
}
