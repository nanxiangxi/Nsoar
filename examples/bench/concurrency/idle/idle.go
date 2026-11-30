package main

import (
	"fmt"
	"os"
	"strconv"
	"time"
)

// 与 idle.nsr 对齐：K 个 goroutine 各自阻塞在空通道 recv 上（同时挂起），
// 主线程发送 K 个值逐个唤醒，任务把值回发到结果通道。
func waiter(ch chan int, res chan int) {
	res <- <-ch
}

func main() {
	K, _ := strconv.Atoi(os.Args[1])
	ch := make(chan int, 1024)
	res := make(chan int, 1024)
	begin := time.Now()
	for t := 0; t < K; t++ {
		go waiter(ch, res)
	}
	total := 0
	for s := 0; s < K; s++ {
		ch <- s
	}
	for r := 0; r < K; r++ {
		total += <-res
	}
	fmt.Printf("us=%d\n", time.Since(begin).Microseconds())
	fmt.Printf("result=%d\n", total)
}
