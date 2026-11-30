package main

import (
    "flag"
    "fmt"
    "sync"
    "time"
)

func main() {
    n := flag.Int("n", 100000, "")
    flag.Parse()
    // 容量 = n：与 Rust 的 sync_channel(n)、Nsoar 的 chan.new(n) 对齐。
    // 容量足够大，三方都不会在通道上阻塞，比的是任务派发本身。
    ch := make(chan int, *n)
    start := time.Now()
    var wg sync.WaitGroup
    for i := 0; i < *n; i++ {
        wg.Add(1)
        go func(id int) { defer wg.Done(); ch <- id + 1 }(i)
    }
    go func() { wg.Wait(); close(ch) }()
    sum := 0
    for v := range ch { sum += v }
    fmt.Printf("n=%d ms=%d sum=%d\n", *n, time.Since(start).Milliseconds(), sum)
}
