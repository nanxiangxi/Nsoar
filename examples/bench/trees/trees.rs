// Binary Trees 基准（Rust 版，CLBG 经典内存压力测试）
//
// 与 trees.nsr / trees.go 逐运算对齐：**扁平下标表示**。
// Nsoar 是值语义 + 无裸指针，自引用结构体无法直接表达，
// 因此三方统一用「节点数组 + 子节点下标（-1 = 空）」。
// 工作量、节点数、访问模式与指针版完全一致。

use std::time::Instant;

struct Node {
    left: i64,
    right: i64,
    item: i64,
}

/// 构建深度 d 的满二叉树，节点追加到 nodes，返回根下标。
fn build(nodes: &mut Vec<Node>, depth: i64) -> i64 {
    if depth == 0 {
        let idx = nodes.len() as i64;
        nodes.push(Node { left: -1, right: -1, item: 1 });
        return idx;
    }
    let l = build(nodes, depth - 1);
    let r = build(nodes, depth - 1);
    let idx = nodes.len() as i64;
    nodes.push(Node { left: l, right: r, item: depth });
    idx
}

fn total(nodes: &Vec<Node>, n: i64, depth: i64) -> i64 {
    if depth == 0 {
        return nodes[n as usize].item;
    }
    let nd = &nodes[n as usize];
    total(nodes, nd.left, depth - 1) + total(nodes, nd.right, depth - 1)
}

fn bench(min_depth: i64, max_depth: i64) -> i64 {
    let mut sum: i64 = 0;

    let stretch_depth = max_depth + 1;
    let mut stretch_nodes: Vec<Node> = Vec::new();
    let stretch_root = build(&mut stretch_nodes, stretch_depth);
    sum += total(&stretch_nodes, stretch_root, stretch_depth);

    let mut d = min_depth;
    while d <= max_depth {
        let iterations: i64 = 1 << (max_depth - d + 1);
        let mut j: i64 = 0;
        while j < iterations {
            let mut nodes: Vec<Node> = Vec::new();
            let root = build(&mut nodes, d);
            sum += total(&nodes, root, d);
            j += 1;
        }
        d += 1;
    }
    sum
}

fn main() {
    let t0 = Instant::now();
    let r = bench(4, 20);
    let ms = t0.elapsed().as_millis();
    println!("result={}", r);
    println!("time_ms={}", ms);
}
