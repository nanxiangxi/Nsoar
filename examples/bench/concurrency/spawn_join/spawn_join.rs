// spawn_join 的 Rust 实现：固定线程池（M:N 的线程池类比），不是每任务一 OS 线程。
//
// 为什么用线程池：`std::thread::spawn` 每任务创建一条 OS 线程（8MB 栈 + 内核
// 调度），20 万任务会测成「OS 线程上限」而不是并发能力。Rust 标准库没有 M:N
// 绿色线程；惯用高并发解法是 async 运行时（tokio）或线程池（rayon）。
//
// 本文件用 std 现成组件搭一个任务池：K 个 worker 线程从共享队列取任务执行，
// 语义与 Nsoar 的 scope+spawn 池化、Go 的 goroutine 调度最接近。校验和与其它
// 实现一致（sum = n(n+1)/2），可直接对照。
use std::env;
use std::sync::mpsc::{channel, Receiver};
use std::sync::{Arc, Mutex};
use std::thread;
use std::time::Instant;

fn main() {
    let n: usize = env::args().nth(1).unwrap_or("100000".into()).parse().unwrap();
    let k = thread::available_parallelism().map(|v| v.get()).unwrap_or(4);

    let (task_tx, task_rx) = channel::<usize>();
    let task_rx = Arc::new(Mutex::new(task_rx));
    let (res_tx, res_rx) = channel::<u64>();

    let start = Instant::now();

    let mut handles = Vec::with_capacity(k);
    for _ in 0..k {
        let rx = Arc::clone(&task_rx);
        let tx = res_tx.clone();
        handles.push(thread::spawn(move || loop {
            // 锁只保护「取下一个任务」这一步，执行在锁外
            let job = {
                let g = rx.lock().unwrap();
                g.recv()
            };
            match job {
                Ok(i) => {
                    let _ = tx.send((i + 1) as u64);
                }
                Err(_) => break, // 任务队列关闭
            }
        }));
    }
    drop(res_tx); // 主线程不发送结果

    for i in 0..n {
        task_tx.send(i).unwrap();
    }
    drop(task_tx); // 关闭任务队列，worker 收尾退出

    let mut sum: u64 = 0;
    for v in res_rx {
        sum += v;
    }
    for h in handles {
        let _ = h.join();
    }

    println!("n={} ms={} sum={}", n, start.elapsed().as_millis(), sum);
}
