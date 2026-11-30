use std::collections::HashMap;
use std::env;

fn main() {
    let n: usize = env::args().nth(1).unwrap().parse().unwrap();
    let mask: i64 = 65535;
    let mut m: HashMap<i64, i64> = HashMap::with_capacity(n);
    let mut total: i64 = 0;
    for i in 0..n {
        let k = (i as i64).wrapping_mul(2654435761) & mask;
        m.insert(k, i as i64);
    }
    for j in 0..n {
        let k = (j as i64).wrapping_mul(2654435761) & mask;
        total += *m.get(&k).unwrap_or(&0);
    }
    for d in 0..n {
        let k = (d as i64).wrapping_mul(2654435761) & mask;
        m.remove(&k);
    }
    println!("len={} total={} x=0", m.len(), total);
}
