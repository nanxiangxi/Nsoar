# kvstore

追加日志式持久键值存储 CLI（真实项目验证用例）。

```bash
nsoar build examples/tools/kvstore -o kvstore
./kvstore -file data.log set name Nsoar
./kvstore -file data.log get name
./kvstore -file data.log list -json
./kvstore -file data.log stats
./kvstore -file data.log compact
```

- 日志每行 `S <base64 key> <base64 value>` / `D <base64 key>`；
  base64 保证任意字节（空格、换行、Unicode、引号）不破坏行边界；
- 启动时重放日志，格式非法或截断的行被忽略；
- `compact` 把存活键重写为新日志后原子 `rename` 替换；
- `get` 不存在时退出码 1；`stats/list` 支持 `-json`。
