package main

import (
	"fmt"
	"os"
	"strconv"
	"time"
)

// 朴素递归斐波那契 —— 函数调用开销基准。与 Nsoar/Rust 逐运算对齐。
func fib(n int) int {
	if n < 2 {
		return n
	}
	return fib(n-1) + fib(n-2)
}

func main() {
	n, _ := strconv.Atoi(os.Args[1])
	begin := time.Now()
	r := fib(n)
	fmt.Printf("result=%d\n", r)
	fmt.Printf("us=%d\n", time.Since(begin).Microseconds())
}
