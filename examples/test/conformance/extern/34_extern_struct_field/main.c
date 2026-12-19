/* extern struct 用例的 C 侧：C 结构体与 Nsoar 的 extern struct 同布局 */
struct Timeval { long long tv_sec; long long tv_usec; };
static struct Timeval g_tv = { 12345, 678 };

int tv_fill(struct Timeval *tv) { *tv = g_tv; return 0; }
long long tv_sum(struct Timeval *tv) { return tv->tv_sec + tv->tv_usec; }
