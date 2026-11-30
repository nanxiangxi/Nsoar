package codegen

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"testing"
)

func TestLLVMFPLitBoundaries(t *testing.T) {
	values := []float64{
		0, math.Copysign(0, -1), math.SmallestNonzeroFloat64, -math.SmallestNonzeroFloat64,
		math.Float64frombits(0x000fffffffffffff), math.Float64frombits(0x0010000000000000),
		math.MaxFloat64, -math.MaxFloat64, math.Inf(1), math.Inf(-1),
		math.Float64frombits(0x7ff8000000000042), 1, -1, 0.1,
		// 十进制格式化会截断/产生带符号指数的量级（D364 回归样本）：
		// 旧实现 `%f` 把 1e-7 写成 0.000000；`%.17g` 会给出 e-08（LLVM 不接受）。
		1e-7, 0.0000001, 1e6, 1e300, 123456789, 1e-300, 2.5e-10,
	}
	for _, v := range values {
		t.Run(fmt.Sprintf("%016x", math.Float64bits(v)), func(t *testing.T) {
			lit := llvmFPLit(v)
			// 统一十六进制位模式：精确、无格式歧义、LLVM 接受。
			if !strings.HasPrefix(lit, "0x") || len(lit) != 18 {
				t.Fatalf("期望 0x + 16 位十六进制，得到 %q", lit)
			}
			bits, err := strconv.ParseUint(lit[2:], 16, 64)
			if err != nil {
				t.Fatal(err)
			}
			if bits != math.Float64bits(v) {
				t.Fatalf("%s changes bits to %016x", lit, bits)
			}
		})
	}
}
