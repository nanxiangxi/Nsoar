use std::env;

fn main() {
    let n: usize = env::args().nth(1).unwrap().parse().unwrap();
    let mut parts: Vec<String> = Vec::with_capacity(n);
    for i in 0..n {
        parts.push(format!("a{}", i));
    }
    let mut total_len: usize = 0;
    for j in 0..n {
        let r = parts[j].replace("a", "bb");
        total_len += r.len();
    }
    println!("n={} totalLen={} x=0", parts.len(), total_len);
}
