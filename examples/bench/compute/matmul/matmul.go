package main

import (
	"fmt"
	"os"
	"strconv"
	"time"
)

// 整数矩阵乘（扁平 N×N）：C[i,j] = sum_k A[i,k]*B[k,j]。与 Nsoar/Rust 逐运算对齐。
func main() {
	N, _ := strconv.Atoi(os.Args[1])
	nn := N * N
	A := make([]int64, nn)
	B := make([]int64, nn)
	for i := 0; i < nn; i++ {
		A[i] = int64((i * 7) % 1000)
		B[i] = int64((i*13 + 1) % 1000)
	}
	begin := time.Now()
	C := make([]int64, nn)
	for r := 0; r < N; r++ {
		for c := 0; c < N; c++ {
			var s int64 = 0
			for k := 0; k < N; k++ {
				s += A[r*N+k] * B[k*N+c]
			}
			C[r*N+c] = s
		}
	}
	var total int64 = 0
	for i := 0; i < nn; i++ {
		total += C[i]
	}
	fmt.Printf("result=%d\n", total)
	fmt.Printf("us=%d\n", time.Since(begin).Microseconds())
}
