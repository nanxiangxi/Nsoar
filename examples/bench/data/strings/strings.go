package main

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

func main() {
	n, _ := strconv.Atoi(os.Args[1])
	parts := make([]string, 0, n)
	for i := 0; i < n; i++ {
		parts = append(parts, "a"+strconv.Itoa(i))
	}
	totalLen := 0
	for j := 0; j < n; j++ {
		r := strings.ReplaceAll(parts[j], "a", "bb")
		totalLen += len(r)
	}
	fmt.Printf("n=%d totalLen=%d x=0\n", len(parts), totalLen)
}
