package main

import (
	"fmt"
	"os"
	"strconv"
)

func main() {
	iters, _ := strconv.Atoi(os.Args[1])
	prog := []int64{62, 43, 62, 43, 62, 43, 62, 43, 60, 60, 60, 60, 43, 45, 43, 45}
	plen := len(prog)
	dlen := 16
	tape := make([]int64, dlen)
	var totalSteps, check int64
	for it := 0; it < iters; it++ {
		for i := range tape {
			tape[i] = 0
		}
		pc, dp, steps := 0, 0, int64(0)
		for pc < plen {
			c := prog[pc]
			if c == 62 {
				dp++
				if dp >= dlen { dp = 0 }
			} else if c == 60 {
				dp--
				if dp < 0 { dp = dlen - 1 }
			} else if c == 43 {
				tape[dp] = (tape[dp] + 1) & 0xFF
			} else if c == 45 {
				tape[dp] = (tape[dp] - 1) & 0xFF
			}
			pc++
			steps++
		}
		totalSteps += steps
		check += tape[0] + tape[1] + tape[2] + tape[3]
	}
	fmt.Printf("steps=%d check=%d x=%d\n", totalSteps, check, 0)
}
