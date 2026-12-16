package main

import (
	"fmt"
	"os"
	"strconv"
)

func main() {
	n, _ := strconv.Atoi(os.Args[1])
	flags := make([]int, n+1)
	for i := 0; i <= n; i++ {
		flags[i] = 1
	}
	flags[0] = 0
	if n >= 1 {
		flags[1] = 0
	}
	for p := 2; p*p <= n; p++ {
		if flags[p] == 1 {
			for m := p * p; m <= n; m += p {
				flags[m] = 0
			}
		}
	}
	count := 0
	for k := 0; k <= n; k++ {
		count += flags[k]
	}
	fmt.Printf("count=%d\n", count)
}
