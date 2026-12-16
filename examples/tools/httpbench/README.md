# httpbench

用 Nsoar 写的 keep-alive HTTP 压测 CLI（真实项目验证用例）。

```bash
nsoar build examples/tools/httpbench -o httpbench
./httpbench -url http://127.0.0.1:8080/ -n 2000 -c 32
./httpbench -url https://127.0.0.1:8443/ -n 500 -c 8 -insecure -json
./httpbench -url http://example.com/ -n 1000 -c 16 -proxy http://127.0.0.1:3128
```

选项：

| 选项 | 默认 | 说明 |
|---|---|---|
| `-url` | 必填 | 目标 URL；`scheme://host:port` 用作 keep-alive 连接基准 |
| `-n` | 1000 | 总请求数 |
| `-c` | 20 | worker 数（每个 worker 一条独立连接） |
| `-timeout` | 2000 | 读超时（毫秒） |
| `-insecure` | false | https 跳过证书校验 |
| `-proxy` | 空 | HTTP 代理（absolute-form；https 代理需 CONNECT，暂不支持） |
| `-json` | false | 输出 JSON（整数精确，供脚本消费） |

文本输出包含 ok/failed、耗时、RPS 与延迟分位数（min/avg/p50/p95/p99/max），JSON 输出字段一致。

`smoke.sh` 会启动本地 HTTP / HTTPS（自签 + `-insecure`）/ HTTP 代理三种
测试服务器，分别跑文本与 JSON 输出并断言计数；已接入 CI 核心门禁。
