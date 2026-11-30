package main

import (
	"fmt"
	"os"
	"strconv"
)

func main() {
	n, _ := strconv.Atoi(os.Args[1])
	mask := int64(65535)
	m := make(map[int64]int64, n)
	var total int64
	for i := 0; i < n; i++ {
		k := (int64(i) * 2654435761) & mask
		m[k] = int64(i)
	}
	for j := 0; j < n; j++ {
		k := (int64(j) * 2654435761) & mask
		total += m[k]
	}
	for d := 0; d < n; d++ {
		k := (int64(d) * 2654435761) & mask
		delete(m, k)
	}
	fmt.Printf("len=%d total=%d x=0\n", len(m), total)
}
