use std::env;

fn main() {
    let iters: usize = env::args().nth(1).unwrap().parse().unwrap();
    let prog: [i64; 16] = [62, 43, 62, 43, 62, 43, 62, 43, 60, 60, 60, 60, 43, 45, 43, 45];
    let plen = prog.len();
    let dlen = 16usize;
    let mut tape = vec![0i64; dlen];
    let mut total_steps: i64 = 0;
    let mut check: i64 = 0;
    for _ in 0..iters {
        for t in tape.iter_mut() { *t = 0; }
        let (mut pc, mut dp) = (0usize, 0usize);
        let mut steps: i64 = 0;
        while pc < plen {
            let c = prog[pc];
            if c == 62 { dp += 1; if dp >= dlen { dp = 0; } }
            else if c == 60 { if dp == 0 { dp = dlen - 1; } else { dp -= 1; } }
            else if c == 43 { tape[dp] = (tape[dp] + 1) & 0xFF; }
            else if c == 45 { tape[dp] = (tape[dp] - 1) & 0xFF; }
            pc += 1;
            steps += 1;
        }
        total_steps += steps;
        check += tape[0] + tape[1] + tape[2] + tape[3];
    }
    println!("steps={} check={} x=0", total_steps, check);
}
