/* ============================================================================
 * 裸指针原语（unsafe 支持，文档 01_语法/19_unsafe.md §4/§5）
 *
 * Nsoar 里 ptr<T> 恒为一个机器字（i8*），元素类型只决定 load/store 的读写
 * 宽度——那一侧由 codegen 直接发 load/store，无需运行时介入。这里只提供
 * 需要 C 语义的少数原语：指针算术、mem.alloc/free 等。
 *
 * 安全边界：这些函数**只**由 unsafe 块内的显式调用产生（语义层强制），
 * 因此运行时不为它们做任何边界检查——检查的成本与语义应全部落在使用者的
 * 显式意图上。唯一的例外是 free(NULL) 与 zero/move 的 n<=0 短路。
 * ============================================================================ */

/* ============================================================================
 * 平台薄垫片（D248）
 *
 * 这些**只**容纳跨平台的 `#ifdef` 差异（Windows 的 _aligned_* vs POSIX 的
 * posix_memalign），语义本身没有差别。算法与所有权规则已全部归 Nsoar
 * （src/runtime/nsr/mem.nsr）——这里不再有任何策略。
 * ============================================================================ */

/* nsoar_plat_aligned_alloc：对齐分配（Nsoar 侧 memAllocAligned 的底层）。 */
void* nsoar_plat_aligned_alloc(long long n, long long align) {
    if (n <= 0) n = 1;
    if (align < 8) align = 8;
#ifdef _WIN32
    return _aligned_malloc((size_t)n, (size_t)align);
#else
    void* p = NULL;
    if (posix_memalign(&p, (size_t)align, (size_t)n) != 0) return NULL;
    return p;
#endif
}

/* nsoar_plat_aligned_free：释放 nsoar_plat_aligned_alloc 的产物。 */
void nsoar_plat_aligned_free(void* p) {
    if (!p) return;
#ifdef _WIN32
    _aligned_free(p);
#else
    free(p);
#endif
}
/* `mem.*` 族的实现已全部迁到 Nsoar（src/runtime/nsr/mem.nsr，D248）：
 *   ptr_offset / alloc / zeroed / free / realloc / copy / move / zero /
 *   alloc_aligned / free_aligned / string_from / rt_strdup
 *
 * 它们都只是 libc 的薄转发，Nsoar 用 `extern fn` 直接调 libc 即可——
 * 「用 C 写的」不等于「必须用 C」。运行时作为编译器的私有内核，让 Nsoar
 * 自己掌握「谁分配、谁释放、边界在哪」，才是自举的实际意义。
 *
 * 本文件只剩上面那两处跨平台 #ifdef 垫片：它们承载的是**构建期**差异
 * （Windows 的 _aligned_* vs POSIX 的 posix_memalign），不含任何策略。 */
