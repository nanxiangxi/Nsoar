# zpack

ZIP 打包 / 查看 / 解包 CLI（真实项目验证用例）。

```bash
nsoar build examples/tools/zpack -o zpack
./zpack pack -dir content -out site.zip
./zpack list site.zip [-json]
./zpack extract site.zip -out out/
./zpack cat site.zip hello.txt
```

- `pack` 递归目录（跳过 `.git`），路径统一 `/`，条目按名字排序；
- deflate 压缩，压缩后不更小则自动 stored；
- `extract` 拒绝 `..`/绝对路径条目，保留子目录，输出 256MB 上限；
- `cat` 把单个条目写到 stdout（二进制安全）。
