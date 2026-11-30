# demo/echoserver — Nsoar 写的 TCP 回声服务器

用 ESC（Explicit Structured Concurrency）写的最小服务器，演示「结构化并发 + 挂起式 I/O」
在一个真实网络程序里的样子。

```bash
nsoar build                 # 输出 main.exe
./main.exe                  # 监听 8080
./main.exe 9000             # 指定端口
./main.exe 0 100            # 内核分配端口，受理 100 条连接后优雅收尾
```

用一个客户端试（bash 里没有 nc 时可用 python）：

```bash
printf 'hello\n' | python -c "
import socket,sys
s=socket.create_connection(('127.0.0.1',8080)); s.sendall(sys.stdin.buffer.read())
print(s.recv(4096))"
```

## 结构要点

- **长生命期 scope 承载全部连接任务**：accept 循环每接受一条连接就 `spawn
  handle(...)`；任务不逃逸出 scope，收尾时 scope 统一等待 —— 不存在悬空任务。
- 每条连接的处理是**普通顺序代码**；`Read`/`Write` 是挂起点（`!`）：阻塞时任务
  挂起 Fiber，worker 去跑别的连接。
- 连接句柄 `conn.clone()` 跨任务传递（引用计数），任务结束由析构自动关闭 socket。
- 计数用 `sync.Atomic`（跨任务共享，无需锁）。
- 压测对照见 `bench/net/`（与 Go 原生服务器的吞吐/RTT/正确性对比）。

## 已知限制

单 accept 队列受 OS 限制（Windows 约 200 条排队连接）；400 条瞬时并发涌入会有
少量连接被内核复位。要支撑更高的突发并发需要 IOCP 事件循环（里程碑 C4）。
