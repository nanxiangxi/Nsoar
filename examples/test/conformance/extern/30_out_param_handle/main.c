/* out 出参用例的 C 侧：int open_db(DB** out) 往槽里写句柄 */
struct DB { int tag; };
static struct DB g_db;
int nsoar_out_open(struct DB **out) { *out = &g_db; return 0; }
int nsoar_out_tag(struct DB *db) { return db ? db->tag : -1; }
int nsoar_out_close(struct DB *db) { (void)db; return 0; }
