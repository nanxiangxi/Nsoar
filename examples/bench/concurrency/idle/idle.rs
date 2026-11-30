use std::env;
use std::sync::{mpsc, Arc, Mutex};
use std::thread;
use std::time::Instant;

// 与 idle.nsr 对齐：K 个线程各自阻塞在通道 recv 上（同时挂起），
// 主线程发送 K 个值逐个唤醒，任务把值回发到结果通道。
// 注意：Rust std 的「任务」= OS 线程；K 个线程同时 park 时，每线程的栈
// （默认预留 8MB 虚拟、按需提交）与内核对象的内存足迹会随 K 线性增长——
// 这正是「大量长生命周期挂起任务」下 OS 线程模型的弱点。
fn main() {
    let args: Vec<String> = env::args().collect();
    let k: usize = args[1].parse().unwrap();
    let (ctx, crx) = mpsc::channel::<i64>();
    let crx = Arc::new(Mutex::new(crx));
    let (rtx, rrx) = mpsc::channel::<i64>();
    let begin = Instant::now();
    for _ in 0..k {
        let crx = crx.clone();
        let rtx = rtx.clone();
        thread::spawn(move || {
            let v = crx.lock().unwrap().recv().unwrap();
            rtx.send(v).unwrap();
        });
    }
    for s in 0..k {
        ctx.send(s as i64).unwrap();
    }
    drop(ctx);
    let mut total: i64 = 0;
    for _ in 0..k {
        total += rrx.recv().unwrap();
    }
    println!("us={}", begin.elapsed().as_micros());
    println!("result={}", total);
}
