# httpd — 手写 HTTP/1.1 服务（可行性验证）

用 `net` + `strlib` + `fmt` + ESC 并发，不依赖任何 HTTP 库，验证「Nsoar 能不能写 Web」。

```bash
cd examples/demo/httpd
nsoar build            # 默认无栈后端即可
./main.exe 8080
curl http://127.0.0.1:8080/
curl http://127.0.0.1:8080/api/ping
curl http://127.0.0.1:8080/api/time
```

## 已实现

| 能力 | 说明 |
|---|---|
| 请求解析 | 读到 `\r\n\r\n` 为止，取请求行里的路径 |
| 路由 | `/`、`/api/ping`、`/api/time`，其余 404 |
| 响应 | `Content-Length` + `Connection: close`，UTF-8 HTML / JSON |
| 并发 | 每连接一个任务，`Read`/`Write` 是挂起点（阻塞时不占 worker） |
| 中文 | 字面量与 `Content-Length` 按 UTF-8 字节数计算，浏览器显示正常 |

## 未实现

POST 正文、分块传输、keep-alive、TLS、静态文件、路由参数、表单解析。
`fmt.Sprintf` 家族最多 3 个占位符（无变参），拼 HTML 需要手工 `+`。

## 历史缺陷（已修复）

早期默认无栈后端下，`scope {}` / 循环体内 `spawn f(conn.clone())` 会拿到无效句柄
（`net.Read: 无效连接句柄`）。根因是两个：spawn 收尾闭包与被调方重复析构句柄实参；
参数别名槽把「参数槽地址」当值存入，导致指针/句柄实参变成槽地址。
已修复（D178，2026-10-28），默认后端可并发服务；`--backend fibers` 同样可用。
回归用例：`examples/test/conformance/esc/83_*`、`84_*`。
