package core

import (
	"fmt"
	"sync/atomic"
)

// ============================================================================
// 源码位置 & 节点标识
// ============================================================================

// SourcePos 源码位置
type SourcePos struct {
	File   string
	Line   int
	Column int
}

// String 返回可读的位置字符串
func (p SourcePos) String() string {
	return fmt.Sprintf("%s %d:%d", p.File, p.Line, p.Column)
}

// NodeID AST 节点唯一标识符
// 用于关联 MemoryMarkers 和其他分析结果，而不修改 AST 节点本身
type NodeID int

const InvalidNodeID NodeID = 0

// NodeIDGenerator 节点 ID 生成器
//
// ID 来自进程级全局计数器：每个 parser.Parse 都会新建一个生成器，
// 但 MemoryMarkers 表是跨文件共享的（主程序 + 所有 import 的包文件）。
// 若按文件从 1 重新计数，不同文件的 NodeID 会冲突，
// 导致 marker 的 VarName/FuncName/IsMoved 等字段被互相覆盖
// （表现为包内变量静默泄漏、drop 标记丢失）。
type NodeIDGenerator struct{}

// NewNodeIDGenerator 创建新的 ID 生成器（共享全局计数）
func NewNodeIDGenerator() *NodeIDGenerator {
	return &NodeIDGenerator{}
}

var globalNodeID atomic.Int64

// Next 生成下一个全局唯一 ID
func (g *NodeIDGenerator) Next() NodeID {
	return NodeID(globalNodeID.Add(1))
}
