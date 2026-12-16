use std::env;
use std::sync::mpsc;
use std::time::Instant;

fn main() {
    let n: usize = env::args().nth(1).unwrap_or("1000000".into()).parse().unwrap();
    let (tx, rx) = mpsc::sync_channel(1024);
    let start = Instant::now();
    let producer = std::thread::spawn(move || {
        for i in 0..n { let _ = tx.send(i); }
        drop(tx);
    });
    let mut sum: u64 = 0;
    for v in rx { sum += v as u64; }
    let _ = producer.join();
    println!("n={} ms={} sum={}", n, start.elapsed().as_millis(), sum);
}
