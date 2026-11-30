# Nsoar Web 服务器示例

一个**完全用 Nsoar 写成、只用标准库**的 HTTP 服务器。用来验证 Nsoar 产物是
真正可运行的软件，同时演示如何组织一个多包 Nsoar 项目。

编译产物是**单个自包含可执行文件**——没有运行时依赖、没有 Node/Python、
没有反向代理。

## 目录结构

```
webapp/
├── nsoar.mod            项目清单（模块名 webapp）
├── main.nsr             入口：监听、受理循环、连接处理、路由分派
├── http/                协议层
│   ├── request.nsr        请求行解析、查询串取值
│   ├── response.nsr       响应构造、HTML 转义
│   └── router.nsr         路由表（精确 + 前缀匹配）
├── handlers/            业务层
│   ├── api.nsr            JSON 接口
│   └── pages.nsr          HTML 页面
└── platform/
    └── info.nsr           平台信息
```

分层意图：

- **协议层（http/）不认识业务**，只做字节 ↔ 结构体转换，可以单独测试；
- **业务层（handlers/）不碰 socket**，输入是 `Request`，输出是响应字符串；
- **平台层（platform/）** 只放必须区分平台的东西。

## 构建

```bash
# Windows（随附 llvm-mingw，零外部依赖）
nsoar build --target windows-gnu-amd64 .

# Linux 静态链接（随附 musl 系统根，跨发行版可运行）
nsoar build --target linux-musl-amd64 .

# Android（需 NDK：设置 NSOAR_NDK 指向 NDK 根目录）
nsoar build --target android-arm64 .
```

产物的文件名由入口文件决定，这里是 `main.exe` / `main`。

**输出到指定位置**（保持源码目录干净）：

```bash
nsoar build -o dist/webapp.exe .     # 精确文件名（Windows 扩展名可省略）
nsoar build -o dist/ .               # 目录：保留入口名 → dist/main.exe
nsoar build -o /tmp/webapp .         # 父目录不存在会自动创建
```

不加 `-o` 时产物与入口源文件同目录同名（与 `go build` 一致）。

## 运行

```bash
./main.exe            # 监听 8080
./main.exe 9000       # 监听指定端口
```

启动输出：

```
Nsoar Web Server
  平台: windows
  地址: http://127.0.0.1:8080
  按 Ctrl+C 停止
```

> 注：这段启动信息在 `scope` 之前打印。若程序被重定向到文件，
> libc 的 stdout 是全缓冲，可能看不到——这不影响服务本身。

## 接口

| 路径 | 说明 |
|---|---|
| `/` | 首页（HTML），展示运行信息与接口列表 |
| `/api/health` | 健康检查，含累计请求数 |
| `/api/time` | 服务器当前 Unix 毫秒时间 |
| `/api/echo?msg=xxx` | 回显查询参数及其字节长度 |
| `/api/fib?n=30` | 朴素递归斐波那契，验证真实计算能力（`n` 上限 38） |
| `/api/headers` | 回显请求行解析结果（方法/路径/查询串/版本） |
| `/static/*` | 前缀路由示例 |
| 其他 | 404 JSON |

测试：

```bash
curl http://127.0.0.1:8080/api/health
curl "http://127.0.0.1:8080/api/fib?n=30"
```

## 设计要点

### 受理循环必须放在子任务里

```nsr
fn main() {
    ...
    scope {
        spawn acceptLoop(l.clone(), counter.clone())
    }
}
```

**不要**在 `main` 里直接 `Accept()!`。无栈状态机后端下 `main` 不会被改写成
状态机（`src/nir/state/transform.go` 明确排除 `main`），其中的 `Accept()!`
走同步阻塞路径并占住协调线程，`spawn` 出去的任务得不到调度，表现为
「端口在监听但请求无响应」。这与官方用例 `net/06_tcp_conn_across_tasks`
的结构一致：main 只做 `scope` 等待，I/O 在子任务里。

### 路由表存名字而非函数值

```nsr
r.Add("/api/health", "health")    // 存名字
```

无栈后端 v1 不支持把**可能挂起的闭包**经函数指针边界传递
（`transform.go` 的 `validate` 会明确拒绝）。因此路由表只存字符串，
由 `main.nsr` 的 `dispatch` 集中分派。代价是新增路由要改两处，
换来规则统一、可静态检查、零间接调用开销。

### 用 Builder 而不是 `+` 拼页面

字符串在 Nsoar 里是 ARC，`s = s + x` 反复拼接产生 O(n²) 中间字符串
（D310 实测：10 万次 81 秒 → Builder 15 毫秒）。`handlers/pages.nsr`
全程使用 `strlib.NewBuilder()`。

### 多行调用不要混用逗号

Nsoar 规定：单行调用用逗号分隔，多行调用用**换行**分隔，两者不能混用；
多行时 `(` 后必须换行，`)` 独占一行。

```nsr
// 正确
r> http.BuildJSON(
    200
    "{\"ok\":true}"
)

// 错误：混用了逗号与换行
r> http.BuildJSON(200,
    "{\"ok\":true}")
```

## 已知限制

- **`platform.OS()` 是运行时启发式**：用 `os.Getenv("OS")` 判断（Windows
  通常有 `OS=Windows_NT`）。它足够展示用，但不是权威探测。理想方案是编译器
  提供 `__builtin_os_name()` 这类内建——目前没有。
- **`//build:` 标签在导入包内不能跨文件去重**：主包可以按标签分文件，但被
  `import` 的包若多个文件声明同名函数，语义分析阶段就报「重复定义」。
  所以 `platform/` 只放了一个文件。
- 只支持 HTTP/1.1 简单请求（`Connection: close`，无 keep-alive、无 chunked）。
- 没有超时控制与请求体大小限制——这是示例，不是生产服务器。
