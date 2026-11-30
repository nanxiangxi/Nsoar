package main

import (
	"fmt"
	"time"
)

// Mandelbrot 基准（Go 版）
// 与 bench/mandel.nsr / mandel.rs 逐运算对齐

func mandel(width, height, maxIter int) int {
	total := 0
	escaped := 0
	xScale := 3.0 / float64(width)
	yScale := 2.4 / float64(height)
	for py := 0; py < height; py++ {
		ci := -1.2 + float64(py)*yScale
		for px := 0; px < width; px++ {
			cr := -2.0 + float64(px)*xScale
			var zr, zi float64
			k := 0
			for k < maxIter {
				if zr*zr+zi*zi > 4.0 {
					break
				}
				newZr := zr*zr - zi*zi + cr
				newZi := 2*zr*zi + ci
				zr = newZr
				zi = newZi
				k++
			}
			total += k
			if k < maxIter {
				escaped++
			}
		}
	}
	return total + escaped*1000000
}

func main() {
	t0 := time.Now()
	r := mandel(3200, 2400, 500)
	t1 := time.Now()
	fmt.Printf("result=%d\n", r)
	fmt.Printf("time_ms=%d\n", int64(t1.Sub(t0)/time.Millisecond))
}
