package main

import (
	"fmt"
	"os"
	"strconv"
	"time"
)

// 与 longlived.nsr 逐运算对齐：K 个长生命周期 goroutine，每个跑 M 轮，
// 每轮 make([]int,L) 填充求和；结束把累计值发给结果通道。
func worker(res chan int, id, iters, L int) {
	acc := 0
	for i := 0; i < iters; i++ {
		a := make([]int, L)
		for j := 0; j < L; j++ {
			a[j] = j + id
		}
		s := 0
		for k := 0; k < L; k++ {
			s += a[k]
		}
		acc += s
	}
	res <- acc
}

func main() {
	K, _ := strconv.Atoi(os.Args[1])
	M, _ := strconv.Atoi(os.Args[2])
	L, _ := strconv.Atoi(os.Args[3])
	res := make(chan int, 1024)
	begin := time.Now()
	total := 0
	for t := 0; t < K; t++ {
		go worker(res, t, M, L)
	}
	for r := 0; r < K; r++ {
		total += <-res
	}
	fmt.Printf("K=%d M=%d L=%d\n", K, M, L)
	fmt.Printf("us=%d\n", time.Since(begin).Microseconds())
	fmt.Printf("result=%d\n", total)
}
