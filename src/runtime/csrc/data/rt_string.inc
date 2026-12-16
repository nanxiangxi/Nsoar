/* ============================================================================
 * 字符串 ARC（运行时自举 D222 / D235 / D249）
 *
 * 布局：[rc:8][len:8][bytes...]，指针指向 bytes 起点（即 mem+16）。
 * rc == -1 是静态字面量哨兵（retain/release 空操作、永不 free）。
 *
 * **实现全部在 Nsoar**（src/runtime/nsr/str.nsr）：new / copy / concat /
 * eq / cmp / at / byte_at / substr / index / to_int / int_to_string /
 * uint_to_string / retain / release。codegen 按名字直接发 call，不需要声明。
 *
 * 本文件只剩一条声明：C 侧仍在读文件/环境变量/目录等处构造字符串。
 * ============================================================================ */

char* nsoar_string_new(const char* lit, long long len);
