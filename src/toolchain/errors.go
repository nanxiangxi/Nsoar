package toolchain

import "errors"

var (
	// errNotInstalled 表示未定位到 clang。
	errNotInstalled = errors.New("llvm toolchain not found")
	// errNotRunnable 表示 clang 存在但无法执行 --version。
	errNotRunnable = errors.New("llvm toolchain not runnable")
	// errVersionMismatch 表示随附 VERSION 与实际 clang 版本不一致。
	errVersionMismatch = errors.New("llvm toolchain version mismatch")
	// errTargetNotEmpty 表示打包目标目录非空且未指定 --force。
	errTargetNotEmpty = errors.New("target directory not empty")
	// errBadSource 表示 --from 指向的不是 LLVM 工具链根目录。
	errBadSource = errors.New("invalid llvm source root")
)
