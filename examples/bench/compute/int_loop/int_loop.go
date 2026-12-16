package main

import (
	"fmt"
	"os"
	"strconv"
	"time"
)

// 整数 ALU 密集：线性同余累加，取模保持不溢出。与 Nsoar/Rust 逐运算对齐。
func kernel(n int64) int64 {
	var acc int64 = 0
	for i := int64(0); i < n; i++ {
		acc = (acc*2654435761 + i) % 1000000007
	}
	return acc
}

func main() {
	n, _ := strconv.ParseInt(os.Args[1], 10, 64)
	begin := time.Now()
	r := kernel(n)
	fmt.Printf("result=%d\n", r)
	fmt.Printf("us=%d\n", time.Since(begin).Microseconds())
}
