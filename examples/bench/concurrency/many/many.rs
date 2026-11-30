// many 的 Rust 实现：固定线程池执行 N 个空任务（M:N 的线程池类比）。
// 对照 many.go（goroutine）与 many.nsr（任务）：固定 K 个 worker 从共享队列
// 取任务，测「任务派发 + 执行」成本，而不是 OS 线程创建成本。
use std::env;
use std::sync::mpsc::{channel, Receiver};
use std::sync::{Arc, Mutex};
use std::thread;
use std::time::Instant;

fn main() {
    let n: usize = env::args().nth(1).unwrap_or("1000000".into()).parse().unwrap();
    let k = thread::available_parallelism().map(|v| v.get()).unwrap_or(4);

    let (task_tx, task_rx) = channel::<usize>();
    let task_rx = Arc::new(Mutex::new(task_rx));

    let start = Instant::now();

    let mut handles = Vec::with_capacity(k);
    for _ in 0..k {
        let rx = Arc::clone(&task_rx);
        handles.push(thread::spawn(move || {
            let mut acc: u64 = 0;
            loop {
                let job = {
                    let g = rx.lock().unwrap();
                    g.recv()
                };
                match job {
                    Ok(i) => {
                        acc = acc.wrapping_add((i as u64) + 1);
                    }
                    Err(_) => break,
                }
            }
            acc
        }));
    }

    for i in 0..n {
        task_tx.send(i).unwrap();
    }
    drop(task_tx);

    let mut sum: u64 = 0;
    for h in handles {
        sum = sum.wrapping_add(h.join().unwrap());
    }

    // sum 仅用于防止优化掉；many 基准只关心耗时
    println!("n={} us={} sum={}", n, start.elapsed().as_micros(), sum);
}
