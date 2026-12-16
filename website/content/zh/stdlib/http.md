---
title: http
---

HTTP 客户端与服务端。

```nsr
impt "http"
```

## 客户端

| 函数 | 说明 |
|---|---|
| `http.Get(url)` / `http.Post(url, body, contentType)` | 发请求 |
| `http.Do(method, url, headers, body)` | 自定义请求 |
| `http.GetTimeout(url, ms)` / `http.DoTimeout(...)` | 带超时 |
| `http.DoInsecure(...)` / `http.GetInsecure(url)` | 跳过 TLS 校验 |
| `http.DialKeepAlive(baseURL, insecure)` | 长连接 |
| `http.KeepAliveRoundTrip(id, baseURL, method, url, headers, body)` | 复用连接发请求 |
| `http.KeepAliveClose(id)` | 关闭长连接 |

## 服务端

| 函数 | 说明 |
|---|---|
| `http.ReadRequest(conn, maxBody)` | 读一个请求 |
| `http.NewResponse(status, body)` | 构造响应 |
| `http.SetHeader(resp, name, value)` | 设置响应头 |

用法见 `examples/webapp`。
