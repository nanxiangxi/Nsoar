/* 回调用例的 C 侧：调用传进来的函数指针 */
long long nsoar_cb_apply(long long (*cb)(long long, long long), long long a, long long b) {
    return cb(a, b);
}
