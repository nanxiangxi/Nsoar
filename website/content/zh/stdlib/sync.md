---
title: sync
---

并发同步原语。

```nsr
impt "sync"
```

| 类型 | 方法 | 说明 |
|---|---|---|
| `Mutex` | `Lock()` / `Unlock()` | 互斥锁 |
| `Atomic` | `Load` / `Store` / `Swap` / `Cas` / `FetchAdd` / `Add` | 原子整数 |
| `WaitGroup` | `Add(n)` / `Done()` / `Wait()` / `Count()` | 等待一组任务 |
| `Semaphore` | `Acquire()` / `Release()` / `ReleaseAll()` | 信号量 |
| `Once` | `Do(fn)` | 只执行一次 |

```nsr
val mut m := sync.Mutex {}
m.Lock()
// 临界区
m.Unlock()
```
