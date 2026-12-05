# ssg

用 Nsoar 写的静态站点生成器（真实项目验证用例）。

```bash
nsoar build examples/tools/ssg -o ssg
./ssg -src content -out public -title "My Site"
./ssg -src content -out public -json
```

- 递归读取 `.md`（按路径排序，输出目录结构保持一致）；
- Markdown 子集：ATX 标题、段落、无序列表、围栏代码块，行内
  `**粗体**`、`` `代码` ``、`[链接](url)`，全部做 HTML 转义；
- 页面模板带站点名与返回索引的链接（子目录自动加 `../`）；
- 生成 `index.html` 索引页；`-json` 输出 `{pages, site, output, files[]}`。

`smoke.sh` 用 `testdata/content` 断言各页面 HTML 与 JSON，已接入 CI 核心门禁。
