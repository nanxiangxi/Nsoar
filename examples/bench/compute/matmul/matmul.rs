use std::env;
use std::time::Instant;

// 整数矩阵乘（扁平 N×N）：C[i,j] = sum_k A[i,k]*B[k,j]。与 Nsoar/Go 逐运算对齐。
fn main() {
    let n: usize = env::args().nth(1).unwrap().parse().unwrap();
    let nn = n * n;
    let mut a = vec![0i64; nn];
    let mut b = vec![0i64; nn];
    for i in 0..nn {
        a[i] = ((i as i64 * 7) % 1000) as i64;
        b[i] = ((i as i64 * 13 + 1) % 1000) as i64;
    }
    let begin = Instant::now();
    let mut c = vec![0i64; nn];
    for r in 0..n {
        for col in 0..n {
            let mut s: i64 = 0;
            for k in 0..n {
                s += a[r * n + k] * b[k * n + col];
            }
            c[r * n + col] = s;
        }
    }
    let mut total: i64 = 0;
    for i in 0..nn {
        total += c[i];
    }
    println!("result={}", total);
    println!("us={}", begin.elapsed().as_micros());
}
