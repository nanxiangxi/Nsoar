package main

import (
    "flag"
    "fmt"
    "time"
)

func main() {
    n := flag.Int("n", 1000000, "")
    flag.Parse()
    ch := make(chan int, 1024)
    start := time.Now()
    go func() { for i := 0; i < *n; i++ { ch <- i }; close(ch) }()
    sum := 0
    for v := range ch { sum += v }
    fmt.Printf("n=%d ms=%d sum=%d\n", *n, time.Since(start).Milliseconds(), sum)
}
