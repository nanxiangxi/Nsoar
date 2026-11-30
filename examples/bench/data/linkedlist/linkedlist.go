package main

import (
	"fmt"
	"os"
	"strconv"
)

func main() {
	n, _ := strconv.Atoi(os.Args[1])
	rounds, _ := strconv.Atoi(os.Args[2])
	next := make([]int64, n)
	for i := 0; i < n; i++ {
		if i+1 < n {
			next[i] = int64(i + 1)
		} else {
			next[i] = -1
		}
	}
	head := 0
	var total int64
	for r := 0; r < rounds; r++ {
		prev := -1
		cur := head
		for cur >= 0 {
			nxt := next[cur]
			next[cur] = int64(prev)
			prev = cur
			cur = int(nxt)
		}
		head = prev
		var s int64
		p := head
		for p >= 0 {
			s += int64(p)
			p = int(next[p])
		}
		total += s
	}
	fmt.Printf("total=%d head=%d x=0\n", total, head)
}
