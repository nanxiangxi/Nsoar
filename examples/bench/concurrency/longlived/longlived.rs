use std::env;
use std::sync::mpsc::channel;
use std::thread;
use std::time::Instant;

// 与 longlived.nsr 对齐：K 个长生命周期任务，每个跑 M 轮，
// 每轮 Vec<i64> 长度 L 填充求和；结束把累计值发给结果通道。
// 注意：Rust std 的「任务」= OS 线程（1:1），K 大时线程创建/栈成本会暴露；
// tokio 可把任务做成 M:N future，本基准用 std 仅作「每任务一线程」下界参考。
fn worker(tx: std::sync::mpsc::Sender<i64>, id: i64, iters: usize, l: usize) {
    let mut acc: i64 = 0;
    for _ in 0..iters {
        // 与 Nsoar/Go 对齐：从零容量开始 push 增长，**不用 collect/with_capacity**。
        // 以前这里用 `(0..l).map(...).collect()`，它按 size_hint 一次分配
        // 精确容量——等于免费拿到了 with_capacity，把「增长策略」这个
        // 变量从对比里抹掉了（README 里明令避免的偏差）。
        let mut a: Vec<i64> = Vec::new();
        for j in 0..l { a.push(j as i64 + id); }
        let s: i64 = a.iter().sum();
        acc += s;
    }
    tx.send(acc).unwrap();
}

fn main() {
    let args: Vec<String> = env::args().collect();
    let k: usize = args[1].parse().unwrap();
    let m: usize = args[2].parse().unwrap();
    let l: usize = args[3].parse().unwrap();
    let (tx, rx) = channel();
    let begin = Instant::now();
    for id in 0..k {
        let tx = tx.clone();
        thread::spawn(move || worker(tx, id as i64, m, l));
    }
    drop(tx);
    let mut total: i64 = 0;
    for _ in 0..k {
        total += rx.recv().unwrap();
    }
    println!("K={} M={} L={}", k, m, l);
    println!("us={}", begin.elapsed().as_micros());
    println!("result={}", total);
}
