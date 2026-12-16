package nir

// MapEntrySuffix 按键类型选 Map 运行时入口的单态化后缀（D353）：
//
//	字符串键 → "_s"（DJB2 + 内容比较）
//	其余键   → "_i"（值混合 + 按位比较）
//	未知键类型（空串）→ ""（调用方回退通用入口）
//
// 这是把「按键类型分派」从运行时移到编译期的关键——每个 get/set 省掉一次
// 内存加载 + 一次分支。nir/lower（降级）、nir/gen（翻译）、codegen（发射）
// 三处曾各自复制一份相同实现，收敛到此处单一来源，避免口径漂移。
func MapEntrySuffix(keyType string) string {
	if keyType == "" {
		return ""
	}
	if keyType == "string" {
		return "_s"
	}
	return "_i"
}
