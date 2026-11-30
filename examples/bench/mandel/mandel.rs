// Mandelbrot 基准（Rust 版）
// 与 bench/mandel.nsr / mandel.go 逐运算对齐

use std::time::Instant;

fn mandel(width: i64, height: i64, max_iter: i64) -> i64 {
    let mut total: i64 = 0;
    let mut escaped: i64 = 0;
    let x_scale = 3.0 / (width as f64);
    let y_scale = 2.4 / (height as f64);
    let mut py: i64 = 0;
    while py < height {
        let ci = -1.2 + (py as f64) * y_scale;
        let mut px: i64 = 0;
        while px < width {
            let cr = -2.0 + (px as f64) * x_scale;
            let mut zr = 0.0f64;
            let mut zi = 0.0f64;
            let mut k: i64 = 0;
            while k < max_iter {
                if zr * zr + zi * zi > 4.0 {
                    break;
                }
                let new_zr = zr * zr - zi * zi + cr;
                let new_zi = 2.0 * zr * zi + ci;
                zr = new_zr;
                zi = new_zi;
                k += 1;
            }
            total += k;
            if k < max_iter {
                escaped += 1;
            }
            px += 1;
        }
        py += 1;
    }
    total + escaped * 1_000_000
}

fn main() {
    let t0 = Instant::now();
    let r = mandel(3200, 2400, 500);
    let dt = t0.elapsed();
    println!("result={}", r);
    println!("time_ms={}", dt.as_millis());
}
