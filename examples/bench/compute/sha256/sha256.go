package main

// 与 sha256.nsr 逐运算对齐的简化版：同一 K 常量、同一压缩函数、
// 不做 padding（只处理 64 字节整除的块）。目的是比较位运算吞吐，
// 不是验证密码学实现——真实 SHA-256 见 crypto/sha256。
import (
	"fmt"
	"os"
	"strconv"
)

func rotr(x uint32, n uint) uint32 { return (x >> n) | (x << (32 - n)) }

var k = [64]uint32{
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
}

func main() {
	nbytes, _ := strconv.Atoi(os.Args[1])
	rounds, _ := strconv.Atoi(os.Args[2])

	buf := make([]uint32, nbytes)
	for i := range buf {
		buf[i] = uint32(i & 0xFF)
	}

	h0, h1, h2, h3 := uint32(0x6a09e667), uint32(0xbb67ae85), uint32(0x3c6ef372), uint32(0xa54ff53a)
	h4, h5, h6, h7 := uint32(0x510e527f), uint32(0x9b05688c), uint32(0x1f83d9ab), uint32(0x5be0cd19)

	var w [64]uint32
	nblocks := nbytes / 64

	for r := 0; r < rounds; r++ {
		for blk := 0; blk < nblocks; blk++ {
			for t := 0; t < 16; t++ {
				base := blk*64 + t*4
				w[t] = (buf[base] << 24) | (buf[base+1] << 16) | (buf[base+2] << 8) | buf[base+3]
			}
			for t := 16; t < 64; t++ {
				s0 := rotr(w[t-15], 7) ^ rotr(w[t-15], 18) ^ (w[t-15] >> 3)
				s1 := rotr(w[t-2], 17) ^ rotr(w[t-2], 19) ^ (w[t-2] >> 10)
				w[t] = w[t-16] + s0 + w[t-7] + s1
			}
			a, b, c, d := h0, h1, h2, h3
			e, f, g, h := h4, h5, h6, h7
			for i := 0; i < 64; i++ {
				S1 := rotr(e, 6) ^ rotr(e, 11) ^ rotr(e, 25)
				ch := (e & f) ^ (^e & g)
				temp1 := h + S1 + ch + k[i] + w[i]
				S0 := rotr(a, 2) ^ rotr(a, 13) ^ rotr(a, 22)
				maj := (a & b) ^ (a & c) ^ (b & c)
				temp2 := S0 + maj
				h = g
				g = f
				f = e
				e = d + temp1
				d = c
				c = b
				b = a
				a = temp1 + temp2
			}
			h0 += a
			h1 += b
			h2 += c
			h3 += d
			h4 += e
			h5 += f
			h6 += g
			h7 += h
		}
	}
	fmt.Printf("hash=%08x%08x%08x%08x%08x%08x%08x%08x\n", h0, h1, h2, h3, h4, h5, h6, h7)
	var numSum int64
	for _, v := range []uint32{h0, h1, h2, h3, h4, h5, h6, h7} {
		numSum = numSum*31 + int64(v)
	}
	fmt.Printf("sum=%d\n", numSum)
}
