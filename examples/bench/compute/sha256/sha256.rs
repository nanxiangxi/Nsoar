// 与 sha256.nsr / sha256.go 逐运算对齐的简化版（无 padding，只处理完整块）。
use std::env;

fn rotr(x: u32, n: u32) -> u32 { x.rotate_right(n) }

const K: [u32; 64] = [
    0x428a2f98, 0x71374491, 0xb5c0fbcf, 0xe9b5dba5,
    0x3956c25b, 0x59f111f1, 0x923f82a4, 0xab1c5ed5,
    0xd807aa98, 0x12835b01, 0x243185be, 0x550c7dc3,
    0x72be5d74, 0x80deb1fe, 0x9bdc06a7, 0xc19bf174,
    0xe49b69c1, 0xefbe4786, 0x0fc19dc6, 0x240ca1cc,
    0x2de92c6f, 0x4a7484aa, 0x5cb0a9dc, 0x76f988da,
    0x983e5152, 0xa831c66d, 0xb00327c8, 0xbf597fc7,
    0xc6e00bf3, 0xd5a79147, 0x06ca6351, 0x14292967,
    0x27b70a85, 0x2e1b2138, 0x4d2c6dfc, 0x53380d13,
    0x650a7354, 0x766a0abb, 0x81c2c92e, 0x92722c85,
    0xa2bfe8a1, 0xa81a664b, 0xc24b8b70, 0xc76c51a3,
    0xd192e819, 0xd6990624, 0xf40e3585, 0x106aa070,
    0x19a4c116, 0x1e376c08, 0x2748774c, 0x34b0bcb5,
    0x391c0cb3, 0x4ed8aa4a, 0x5b9cca4f, 0x682e6ff3,
    0x748f82ee, 0x78a5636f, 0x84c87814, 0x8cc70208,
    0x90befffa, 0xa4506ceb, 0xbef9a3f7, 0xc67178f2,
];

fn main() {
    let a: Vec<String> = env::args().collect();
    let nbytes: usize = a[1].parse().unwrap();
    let rounds: usize = a[2].parse().unwrap();

    let buf: Vec<u32> = (0..nbytes).map(|i| (i & 0xFF) as u32).collect();

    let (mut h0, mut h1, mut h2, mut h3) = (0x6a09e667u32, 0xbb67ae85u32, 0x3c6ef372u32, 0xa54ff53au32);
    let (mut h4, mut h5, mut h6, mut h7) = (0x510e527fu32, 0x9b05688cu32, 0x1f83d9abu32, 0x5be0cd19u32);

    let mut w = [0u32; 64];
    let nblocks = nbytes / 64;

    for _ in 0..rounds {
        for blk in 0..nblocks {
            for t in 0..16 {
                let base = blk * 64 + t * 4;
                w[t] = (buf[base] << 24) | (buf[base + 1] << 16) | (buf[base + 2] << 8) | buf[base + 3];
            }
            for t in 16..64 {
                let s0 = rotr(w[t - 15], 7) ^ rotr(w[t - 15], 18) ^ (w[t - 15] >> 3);
                let s1 = rotr(w[t - 2], 17) ^ rotr(w[t - 2], 19) ^ (w[t - 2] >> 10);
                w[t] = w[t - 16].wrapping_add(s0).wrapping_add(w[t - 7]).wrapping_add(s1);
            }
            let (mut aa, mut bb, mut cc, mut dd) = (h0, h1, h2, h3);
            let (mut e, mut f, mut g, mut h) = (h4, h5, h6, h7);
            for i in 0..64 {
                let s1 = rotr(e, 6) ^ rotr(e, 11) ^ rotr(e, 25);
                let ch = (e & f) ^ ((!e) & g);
                let temp1 = h.wrapping_add(s1).wrapping_add(ch).wrapping_add(K[i]).wrapping_add(w[i]);
                let s0 = rotr(aa, 2) ^ rotr(aa, 13) ^ rotr(aa, 22);
                let maj = (aa & bb) ^ (aa & cc) ^ (bb & cc);
                let temp2 = s0.wrapping_add(maj);
                h = g; g = f; f = e;
                e = dd.wrapping_add(temp1);
                dd = cc; cc = bb; bb = aa;
                aa = temp1.wrapping_add(temp2);
            }
            h0 = h0.wrapping_add(aa);
            h1 = h1.wrapping_add(bb);
            h2 = h2.wrapping_add(cc);
            h3 = h3.wrapping_add(dd);
            h4 = h4.wrapping_add(e);
            h5 = h5.wrapping_add(f);
            h6 = h6.wrapping_add(g);
            h7 = h7.wrapping_add(h);
        }
    }
    println!("hash={:08x}{:08x}{:08x}{:08x}{:08x}{:08x}{:08x}{:08x}",
             h0, h1, h2, h3, h4, h5, h6, h7);
    let mut num_sum: i64 = 0;
    for v in [h0, h1, h2, h3, h4, h5, h6, h7].iter() {
        num_sum = num_sum.wrapping_mul(31).wrapping_add(*v as i64);
    }
    println!("sum={}", num_sum);
}
