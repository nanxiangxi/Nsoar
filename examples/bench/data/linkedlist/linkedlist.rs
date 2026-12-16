use std::env;

fn main() {
    let a: Vec<String> = env::args().collect();
    let n: usize = a[1].parse().unwrap();
    let rounds: usize = a[2].parse().unwrap();
    let mut next = vec![0i64; n];
    for i in 0..n {
        next[i] = if i + 1 < n { (i + 1) as i64 } else { -1 };
    }
    let mut head: i64 = 0;
    let mut total: i64 = 0;
    for _ in 0..rounds {
        let mut prev: i64 = -1;
        let mut cur: i64 = head;
        while cur >= 0 {
            let nxt = next[cur as usize];
            next[cur as usize] = prev;
            prev = cur;
            cur = nxt;
        }
        head = prev;
        let mut s: i64 = 0;
        let mut p = head;
        while p >= 0 { s += p; p = next[p as usize]; }
        total += s;
    }
    println!("total={} head={} x=0", total, head);
}
