package nir

// ============================================================================
// NIR Builder — 指令构建器
// ============================================================================

// Builder NIR 指令构建器
type Builder struct {
	vrCounter int
}

// NewBuilder 创建新的构建器
func NewBuilder() *Builder {
	return &Builder{}
}

// NewVR 创建新的虚拟寄存器 ID
func (b *Builder) NewVR() int {
	id := b.vrCounter
	b.vrCounter++
	return id
}
