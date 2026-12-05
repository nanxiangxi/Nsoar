# logstat

用 Nsoar 写的 JSONL 访问日志统计 CLI（真实项目验证用例）。

```bash
nsoar build examples/tools/logstat -o logstat
./logstat -file access.jsonl
cat access.jsonl | ./logstat -top 3
./logstat -file access.jsonl -json
```

输入每行一个 JSON 对象，支持字段：`ts`（毫秒整数）、`level`（字符串）、
`path`（字符串）、`status`（整数）、`latency_ms`（整数或小数）。

输出：行数、解析成功/失败数、级别与状态码分布、路径 TopN、延迟
count/min/avg/p50/p95/p99/max、时间跨度（first/last/span）。`-json` 输出
结构化结果（整数经 `json.Value.Int` 精确保留）。

`smoke.sh` 用 `testdata/sample.jsonl` 校验文件/stdin/JSON 三种输入输出，
已接入 CI 核心门禁。
