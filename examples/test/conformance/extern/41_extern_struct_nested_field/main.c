/* 嵌套 extern struct（如 sockaddr_in 里嵌 in_addr） */
struct InAddr { long long s_addr; };
struct SockAddrIn { long long sin_family; long long sin_port; struct InAddr sin_addr; };
static struct SockAddrIn g = { 2, 80, { 0x0100007f } };
int sa_fill(struct SockAddrIn *sa) { *sa = g; return 0; }
long long sa_addr(struct SockAddrIn *sa) { return sa->sin_addr.s_addr; }
