package main

import (
	"fmt"
	"os"
	"strconv"
	"sync"
	"time"
)

func main() {
	n, _ := strconv.Atoi(os.Args[1])
	begin := time.Now()
	var wg sync.WaitGroup
	wg.Add(n)
	for i := 0; i < n; i++ {
		go func(id int) {
			_ = id + 1
			wg.Done()
		}(i)
	}
	wg.Wait()
	fmt.Printf("n=%d us=%d\n", n, time.Since(begin).Microseconds())
}
