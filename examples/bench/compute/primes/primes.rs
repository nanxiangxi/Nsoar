use std::env;
use std::time::Instant;

fn main() {
    let n: usize = env::args().nth(1).unwrap().parse().unwrap();
    let mut flags = vec![1i64; n + 1];
    flags[0] = 0;
    if n >= 1 { flags[1] = 0; }
    let mut p = 2usize;
    while p * p <= n {
        if flags[p] == 1 {
            let mut m = p * p;
            while m <= n { flags[m] = 0; m += p; }
        }
        p += 1;
    }
    let count: i64 = flags.iter().sum();
    println!("count={}", count);
}
