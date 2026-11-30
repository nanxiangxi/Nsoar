use std::env;
use std::time::Instant;

// 整数 ALU 密集：线性同余累加，取模保持不溢出。与 Nsoar/Go 逐运算对齐。
fn kernel(n: i64) -> i64 {
    let mut acc: i64 = 0;
    let mut i: i64 = 0;
    while i < n {
        acc = (acc * 2654435761 + i) % 1000000007;
        i += 1;
    }
    acc
}

fn main() {
    let n: i64 = env::args().nth(1).unwrap().parse().unwrap();
    let begin = Instant::now();
    let r = kernel(n);
    println!("result={}", r);
    println!("us={}", begin.elapsed().as_micros());
}
