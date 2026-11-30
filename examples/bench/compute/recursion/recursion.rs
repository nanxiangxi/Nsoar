use std::env;
use std::time::Instant;

// 朴素递归斐波那契 —— 函数调用开销基准。与 Nsoar/Go 逐运算对齐。
fn fib(n: i64) -> i64 {
    if n < 2 {
        return n;
    }
    fib(n - 1) + fib(n - 2)
}

fn main() {
    let n: i64 = env::args().nth(1).unwrap().parse().unwrap();
    let begin = Instant::now();
    let r = fib(n);
    println!("result={}", r);
    println!("us={}", begin.elapsed().as_micros());
}
