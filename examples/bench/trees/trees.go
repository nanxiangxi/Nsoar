package main

import (
	"fmt"
	"time"
)

// Binary Trees 基准（Go 版，CLBG 经典内存压力测试）
//
// 与 trees.nsr / trees.rs 逐运算对齐：**扁平下标表示**。
// Nsoar 是值语义 + 无裸指针，自引用结构体无法直接表达，
// 因此三方统一用「节点数组 + 子节点下标（-1 = 空）」。
// 工作量、节点数、访问模式与指针版完全一致。

type node struct {
	left  int
	right int
	item  int
}

// build 构建深度 d 的满二叉树，节点追加到 nodes，返回根下标。
func build(nodes *[]node, depth int) int {
	if depth == 0 {
		idx := len(*nodes)
		*nodes = append(*nodes, node{-1, -1, 1})
		return idx
	}
	l := build(nodes, depth-1)
	r := build(nodes, depth-1)
	idx := len(*nodes)
	*nodes = append(*nodes, node{l, r, depth})
	return idx
}

func total(nodes []node, n int, depth int) int {
	if depth == 0 {
		return nodes[n].item
	}
	nd := nodes[n]
	return total(nodes, nd.left, depth-1) + total(nodes, nd.right, depth-1)
}

func bench(minDepth, maxDepth int) int {
	sum := 0

	stretchDepth := maxDepth + 1
	var stretchNodes []node
	stretchRoot := build(&stretchNodes, stretchDepth)
	sum += total(stretchNodes, stretchRoot, stretchDepth)

	for d := minDepth; d <= maxDepth; d++ {
		iterations := 1 << (maxDepth - d + 1)
		for j := 0; j < iterations; j++ {
			var nodes []node
			root := build(&nodes, d)
			sum += total(nodes, root, d)
		}
	}
	return sum
}

func main() {
	t0 := time.Now()
	r := bench(4, 20)
	ms := time.Since(t0).Milliseconds()
	fmt.Printf("result=%d\n", r)
	fmt.Printf("time_ms=%d\n", ms)
}
