---
title: net
---

TCP / UDP。

```nsr
impt "net"
```

| 函数 | 说明 |
|---|---|
| `net.Listen(port) : Listener` | 监听 TCP 端口 |
| `net.Connect(host, port) : Conn` | 连接 TCP |
| `net.ListenUDP(port) : Udp` | UDP 监听 |
| `net.ListenUDPOn(host, port) : Udp` | 指定地址 UDP 监听 |

`Conn` / `Listener` / `Udp` 的具体方法见包源码；网络调用可能挂起，调用处须带 `!`。
