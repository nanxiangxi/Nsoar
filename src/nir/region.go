package nir

// ============================================================================
// S6 region 元数据（编译期；运行时零状态）
//
// MAL §5.2/§9.2/§9.6：每个 region 的 (Born, Dies) 与依赖边全部在编译期；
// 运行时 mark 槽不记录 region id，也不存在 region 表。
//
// 编号口径（见 docs/开发流程/内存管理/设计-S6跨region与聚类.md）：
//   - RegionID：**每函数内** DFS 前序 1..N，函数边界重置；
//   - Born/Dies：进入/退出作用域时的单调括号编号；
//   - 包含：A ⊇ B ⟺ A.Born ≤ B.Born ∧ B.Dies ≤ A.Dies。
// ============================================================================

// RegionClass region 的类别。S6-1 只区分作用域与静态；循环/聚类类别
// 由后续阶段细化。
type RegionClass int

const (
	// RegionScope 普通词法作用域 arena。
	RegionScope RegionClass = iota
	// RegionLoopBody 循环体作用域（每轮 mark/release）。
	RegionLoopBody
	// RegionStatic 静态 region（全局/非 arena 堆）：进程终身。
	RegionStatic
	// RegionUnknown 无法确定（形参/未知调用）：不参与任何证明。
	RegionUnknown
)

// RegionInfo 一个编译期 region 的生命周期区间。
type RegionInfo struct {
	ID     int // 函数内唯一（1..N），与 ScopeBeginInst.RegionID 对齐
	Parent int // 父作用域 ID；0 = 函数根
	Born   int // 进入作用域时的括号编号
	Dies   int // 退出作用域时的括号编号；未回填 = 0
	Class  RegionClass
}

// VarRegion 的哨兵值：0 = 静态 region（进程终身），-1 = 未知。
// 大于 0 的值是 RegionInfo.ID。
const (
	VarRegionStatic  = 0
	VarRegionUnknown = -1
)
