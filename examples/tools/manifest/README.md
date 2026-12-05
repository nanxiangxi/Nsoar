# manifest

目录内容清单与漂移校验（真实项目验证用例）。

```bash
nsoar build examples/tools/manifest -o manifest
./manifest -dir . -out MANIFEST.json
./manifest -dir . verify MANIFEST.json
./manifest -dir . verify MANIFEST.json -json
```

- 递归遍历目录（按名字跳过 `.git`），对每个文件记录相对路径、字节数、
  SHA-256；路径统一使用 `/`，输出按路径排序；
- `verify` 报告 `changed/missing/added`，有漂移时退出码 1；
- `-json` 输出 `{root, files:[{path,size,sha256}]}` 或校验摘要。
