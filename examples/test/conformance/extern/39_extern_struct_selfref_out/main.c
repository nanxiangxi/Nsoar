/* 自引用 extern struct（链表节点，如 addrinfo） + out 出参 */
struct Node { struct Node *next; long long port; };
static struct Node n2 = { 0, 443 };
static struct Node n1 = { &n2, 80 };
int head_out(struct Node **out) { *out = &n1; return 0; }
long long port_of(struct Node *n) { return n->port; }
