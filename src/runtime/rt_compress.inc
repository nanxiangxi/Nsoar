/* ============================================================================
 * gzip / DEFLATE（std/compress 后端）
 *
 * 自包含 RFC 1951 inflate + 简化 deflate（固定 Huffman + LZ77 哈希链）
 * 与 RFC 1952 gzip 包装。安全边界：解压必须带输出上限；CRC32/ISIZE 校验。
 * ========================================================================== */

static uint32_t nsoar_crc32_table[256];
static int nsoar_crc32_ready = 0;

static void nsoar_crc32_init(void) {
    uint32_t i, j, c;
    if (nsoar_crc32_ready) return;
    for (i = 0; i < 256; i++) {
        c = i;
        for (j = 0; j < 8; j++) c = (c & 1) ? 0xedb88320u ^ (c >> 1) : (c >> 1);
        nsoar_crc32_table[i] = c;
    }
    nsoar_crc32_ready = 1;
}

static uint32_t nsoar_crc32_update(uint32_t crc, const unsigned char* d, size_t n) {
    size_t i;
    nsoar_crc32_init();
    crc = ~crc;
    for (i = 0; i < n; i++) crc = nsoar_crc32_table[(crc ^ d[i]) & 0xff] ^ (crc >> 8);
    return ~crc;
}

/* 错误码：0 成功 / 1 头错误 / 2 数据错误 / 3 超上限 / 4 CRC 或长度不匹配 */
NSOAR_THREAD_LOCAL long long nsoar_gzip_last_error = 0;

typedef struct {
    const unsigned char* in;
    size_t inlen;
    size_t pos;
    uint32_t bitbuf;
    int bitcnt;
    int bad;
} nsoar_br;

static int br_bits(nsoar_br* b, int need) {
    uint32_t v;
    while (b->bitcnt < need) {
        if (b->pos >= b->inlen) { b->bad = 1; return 0; }
        b->bitbuf |= (uint32_t)b->in[b->pos++] << b->bitcnt;
        b->bitcnt += 8;
    }
    v = b->bitbuf & ((1u << need) - 1);
    b->bitbuf >>= need;
    b->bitcnt -= need;
    return (int)v;
}

typedef struct { short count[16]; short symbol[288]; } nsoar_huff;

static int huff_build(nsoar_huff* h, const unsigned char* lengths, int n) {
    int i, len, left;
    short offs[16];
    for (len = 0; len < 16; len++) h->count[len] = 0;
    for (i = 0; i < n; i++) h->count[lengths[i]]++;
    if (h->count[0] == n) return 0; /* 全零：允许（空距离树） */
    left = 1;
    for (len = 1; len < 16; len++) {
        left <<= 1;
        left -= h->count[len];
        if (left < 0) return -1; /* 过度订阅 */
    }
    offs[1] = 0;
    for (len = 1; len < 15; len++) offs[len + 1] = (short)(offs[len] + h->count[len]);
    for (i = 0; i < n; i++)
        if (lengths[i]) h->symbol[offs[lengths[i]]++] = (short)i;
    return 0;
}

static int huff_decode(nsoar_br* b, const nsoar_huff* h) {
    int code = 0, first = 0, index = 0, len;
    for (len = 1; len < 16; len++) {
        code |= br_bits(b, 1);
        if (b->bad) return -1;
        if (code - first < h->count[len]) return h->symbol[index + (code - first)];
        index += h->count[len];
        first = (first + h->count[len]) << 1;
        code <<= 1;
    }
    return -1;
}

static const short nsoar_len_base[29] = {3,4,5,6,7,8,9,10,11,13,15,17,19,23,27,31,35,43,51,59,67,83,99,115,131,163,195,227,258};
static const short nsoar_len_extra[29] = {0,0,0,0,0,0,0,0,1,1,1,1,2,2,2,2,3,3,3,3,4,4,4,4,5,5,5,5,0};
static const short nsoar_dist_base[30] = {1,2,3,4,5,7,9,13,17,25,33,49,65,97,129,193,257,385,513,769,1025,1537,2049,3073,4097,6145,8193,12289,16385,24577};
static const short nsoar_dist_extra[30] = {0,0,0,0,1,1,2,2,3,3,4,4,5,5,6,6,7,7,8,8,9,9,10,10,11,11,12,12,13,13};

typedef struct { unsigned char* p; size_t n; size_t cap; size_t max; int err; } nsoar_ob;

static int ob_put(nsoar_ob* o, unsigned char c) {
    if (o->n >= o->max) { o->err = 3; return -1; }
    if (o->n >= o->cap) {
        size_t nc = o->cap ? o->cap * 2 : 65536;
        unsigned char* np;
        if (nc > o->max) nc = o->max;
        if (nc <= o->n) { o->err = 3; return -1; }
        np = (unsigned char*)realloc(o->p, nc);
        if (!np) { o->err = 3; return -1; }
        o->p = np; o->cap = nc;
    }
    o->p[o->n++] = c;
    return 0;
}

static int nsoar_inflate_block(nsoar_br* b, nsoar_ob* o) {
    nsoar_huff lit, dist;
    unsigned char lengths[320];
    int i, sym;
    for (;;) {
        int hdr = br_bits(b, 3);
        int type = (hdr >> 1) & 3;
        if (b->bad) { o->err = 2; return -1; }
        if (type == 0) {
            unsigned len, nlen;
            b->bitbuf = 0; b->bitcnt = 0;
            if (b->pos + 4 > b->inlen) { o->err = 2; return -1; }
            len = (unsigned)b->in[b->pos] | ((unsigned)b->in[b->pos+1] << 8);
            nlen = (unsigned)b->in[b->pos+2] | ((unsigned)b->in[b->pos+3] << 8);
            b->pos += 4;
            if ((len ^ 0xffff) != nlen) { o->err = 2; return -1; }
            if (b->pos + len > b->inlen) { o->err = 2; return -1; }
            while (len--) {
                if (ob_put(o, b->in[b->pos++]) < 0) return -1;
            }
        } else if (type == 1) {
            int n = 0;
            for (i = 0; i < 144; i++) lengths[n++] = 8;
            for (; i < 256; i++) lengths[n++] = 9;
            for (; i < 280; i++) lengths[n++] = 7;
            for (; i < 288; i++) lengths[n++] = 8;
            if (huff_build(&lit, lengths, 288) < 0) { o->err = 2; return -1; }
            for (i = 0; i < 30; i++) lengths[i] = 5;
            if (huff_build(&dist, lengths, 30) < 0) { o->err = 2; return -1; }
            for (;;) {
                int d;
                sym = huff_decode(b, &lit);
                if (sym < 0) { o->err = 2; return -1; }
                if (sym < 256) {
                    if (ob_put(o, (unsigned char)sym) < 0) return -1;
                } else if (sym == 256) {
                    break;
                } else {
                    int li = sym - 257, extra, len2, di, dbits;
                    if (li >= 29) { o->err = 2; return -1; }
                    extra = nsoar_len_extra[li];
                    len2 = nsoar_len_base[li] + (extra ? br_bits(b, extra) : 0);
                    di = huff_decode(b, &dist);
                    if (di < 0 || di >= 30) { o->err = 2; return -1; }
                    dbits = nsoar_dist_extra[di];
                    d = nsoar_dist_base[di] + (dbits ? br_bits(b, dbits) : 0);
                    if (b->bad || (size_t)d > o->n) { o->err = 2; return -1; }
                    while (len2-- > 0) {
                        if (ob_put(o, o->p[o->n - (size_t)d]) < 0) return -1;
                    }
                }
            }
        } else if (type == 2) {
            int hlit, hdist, hclen, n = 0;
            static const short order[19] = {16,17,18,0,8,7,9,6,10,5,11,4,12,3,13,2,14,1,15};
            unsigned char clen[19];
            nsoar_huff clh;
            hlit = br_bits(b, 5) + 257;
            hdist = br_bits(b, 5) + 1;
            hclen = br_bits(b, 4) + 4;
            if (b->bad || hlit > 286 || hdist > 30) { o->err = 2; return -1; }
            for (i = 0; i < 19; i++) clen[i] = 0;
            for (i = 0; i < hclen; i++) clen[order[i]] = (unsigned char)br_bits(b, 3);
            if (b->bad || huff_build(&clh, clen, 19) < 0) { o->err = 2; return -1; }
            while (n < hlit + hdist) {
                int c = huff_decode(b, &clh);
                if (c < 0) { o->err = 2; return -1; }
                if (c < 16) {
                    lengths[n++] = (unsigned char)c;
                } else {
                    int rep, val = 0;
                    if (c == 16) {
                        if (n == 0) { o->err = 2; return -1; }
                        val = lengths[n - 1];
                        rep = 3 + br_bits(b, 2);
                    } else if (c == 17) rep = 3 + br_bits(b, 3);
                    else rep = 11 + br_bits(b, 7);
                    if (b->bad || n + rep > hlit + hdist) { o->err = 2; return -1; }
                    while (rep-- > 0) lengths[n++] = (unsigned char)val;
                }
            }
            if (huff_build(&lit, lengths, hlit) < 0) { o->err = 2; return -1; }
            if (huff_build(&dist, lengths + hlit, hdist) < 0) { o->err = 2; return -1; }
            for (;;) {
                int extra, len2, di, dbits, d;
                sym = huff_decode(b, &lit);
                if (sym < 0) { o->err = 2; return -1; }
                if (sym < 256) {
                    if (ob_put(o, (unsigned char)sym) < 0) return -1;
                } else if (sym == 256) {
                    break;
                } else {
                    int li = sym - 257;
                    if (li >= 29) { o->err = 2; return -1; }
                    extra = nsoar_len_extra[li];
                    len2 = nsoar_len_base[li] + (extra ? br_bits(b, extra) : 0);
                    di = huff_decode(b, &dist);
                    if (di < 0 || di >= 30) { o->err = 2; return -1; }
                    dbits = nsoar_dist_extra[di];
                    d = nsoar_dist_base[di] + (dbits ? br_bits(b, dbits) : 0);
                    if (b->bad || (size_t)d > o->n) { o->err = 2; return -1; }
                    while (len2-- > 0) {
                        if (ob_put(o, o->p[o->n - (size_t)d]) < 0) return -1;
                    }
                }
            }
        } else {
            o->err = 2;
            return -1;
        }
        if (b->bad) { o->err = 2; return -1; }
        if (hdr & 1) break;
    }
    return 0;
}

/* gzip 解压：返回 malloc 缓冲与长度；失败返回 NULL 并设置错误码。 */
char* nsoar_gzip_decompress(const char* data, long long inlen, long long maxOut, long long* outLen);
char* nsoar_gzip_decompress(const char* data, long long inlen, long long maxOut, long long* outLen) {
    nsoar_br b;
    nsoar_ob o;
    const unsigned char* in = (const unsigned char*)data;
    size_t pos = 0;
    uint32_t crc_expect, isize_expect;
    if (outLen) *outLen = 0;
    nsoar_gzip_last_error = 0;
    if (!data || inlen < 18) { nsoar_gzip_last_error = 1; return NULL; }
    if (in[0] != 0x1f || in[1] != 0x8b || in[2] != 8) { nsoar_gzip_last_error = 1; return NULL; }
    {
        unsigned flg = in[3];
        pos = 10;
        if (flg & 4) {
            unsigned xlen;
            if (pos + 2 > (size_t)inlen) { nsoar_gzip_last_error = 1; return NULL; }
            xlen = (unsigned)in[pos] | ((unsigned)in[pos+1] << 8);
            pos += 2 + xlen;
        }
        if (flg & 8) {
            while (pos < (size_t)inlen && in[pos]) pos++;
            pos++;
        }
        if (flg & 16) {
            while (pos < (size_t)inlen && in[pos]) pos++;
            pos++;
        }
        if (flg & 2) pos += 2;
        if (pos > (size_t)inlen - 8) { nsoar_gzip_last_error = 1; return NULL; }
    }
    crc_expect = (uint32_t)in[inlen-8] | ((uint32_t)in[inlen-7] << 8) | ((uint32_t)in[inlen-6] << 16) | ((uint32_t)in[inlen-5] << 24);
    isize_expect = (uint32_t)in[inlen-4] | ((uint32_t)in[inlen-3] << 8) | ((uint32_t)in[inlen-2] << 16) | ((uint32_t)in[inlen-1] << 24);

    memset(&b, 0, sizeof(b));
    b.in = in; b.inlen = (size_t)inlen - 8; b.pos = pos;
    memset(&o, 0, sizeof(o));
    if (maxOut <= 0) maxOut = 64 * 1024 * 1024;
    o.max = (size_t)maxOut;
    if (nsoar_inflate_block(&b, &o) < 0) {
        free(o.p);
        nsoar_gzip_last_error = o.err ? o.err : 2;
        return NULL;
    }
    if (nsoar_crc32_update(0, o.p, o.n) != crc_expect || (uint32_t)o.n != isize_expect) {
        free(o.p);
        nsoar_gzip_last_error = 4;
        return NULL;
    }
    if (outLen) *outLen = (long long)o.n;
    return (char*)o.p;
}

long long nsoar_gzip_error(void);
long long nsoar_gzip_error(void) { return nsoar_gzip_last_error; }

/* ---- deflate（固定 Huffman + 贪心 LZ77 哈希链） ---- */
typedef struct { unsigned char* p; size_t n; size_t cap; uint32_t bits; int nbits; int err; } nsoar_bw;

static void bw_byte(nsoar_bw* w, unsigned char c) {
    if (w->n >= w->cap) {
        size_t nc = w->cap ? w->cap * 2 : 65536;
        unsigned char* np = (unsigned char*)realloc(w->p, nc);
        if (!np) { w->err = 1; return; }
        w->p = np; w->cap = nc;
    }
    w->p[w->n++] = c;
}

static void bw_bits(nsoar_bw* w, uint32_t v, int n) {
    w->bits |= v << w->nbits;
    w->nbits += n;
    while (w->nbits >= 8) {
        bw_byte(w, (unsigned char)(w->bits & 0xff));
        w->bits >>= 8;
        w->nbits -= 8;
    }
}

static void bw_flush(nsoar_bw* w) {
    if (w->nbits > 0) bw_byte(w, (unsigned char)(w->bits & 0xff));
    w->bits = 0;
    w->nbits = 0;
}

static void fixed_lit_code(int sym, uint32_t* code, int* len) {
    if (sym < 144) { *code = 0x30 + (uint32_t)sym; *len = 8; }
    else if (sym < 256) { *code = 0x190 + (uint32_t)(sym - 144); *len = 9; }
    else if (sym < 280) { *code = (uint32_t)(sym - 256); *len = 7; }
    else { *code = 0xc0 + (uint32_t)(sym - 280); *len = 8; }
}

static void bw_huff(nsoar_bw* w, int sym) {
    uint32_t c; int l;
    fixed_lit_code(sym, &c, &l);
    {
        uint32_t rev = 0; int i;
        for (i = 0; i < l; i++) rev |= ((c >> (l - 1 - i)) & 1u) << i;
        bw_bits(w, rev, l);
    }
}

static int len_code(int len, int* extra_bits, int* extra_val) {
    int i;
    for (i = 0; i < 29; i++) {
        int base = nsoar_len_base[i], ex = nsoar_len_extra[i];
        if (len >= base && len <= base + ((1 << ex) - 1)) {
            *extra_bits = ex; *extra_val = len - base;
            return 257 + i;
        }
    }
    return -1;
}

static int dist_code(int d, int* extra_bits, int* extra_val) {
    int i;
    for (i = 0; i < 30; i++) {
        int base = nsoar_dist_base[i], ex = nsoar_dist_extra[i];
        if (d >= base && d <= base + ((1 << ex) - 1)) {
            *extra_bits = ex; *extra_val = d - base;
            return i;
        }
    }
    return -1;
}

char* nsoar_gzip_compress(const char* data, long long inlen, long long* outLen);
char* nsoar_gzip_compress(const char* data, long long inlen, long long* outLen) {
    const unsigned char* s = (const unsigned char*)data;
    size_t n = (size_t)inlen;
    size_t i;
    long long* head;
    long long* prev;
    nsoar_bw w;
    uint32_t crc;
    if (outLen) *outLen = 0;
    memset(&w, 0, sizeof(w));
    bw_byte(&w, 0x1f); bw_byte(&w, 0x8b); bw_byte(&w, 8); bw_byte(&w, 0);
    bw_byte(&w, 0); bw_byte(&w, 0); bw_byte(&w, 0); bw_byte(&w, 0);
    bw_byte(&w, 0); bw_byte(&w, 3);
    bw_bits(&w, 1, 1);
    bw_bits(&w, 1, 2);
    head = (long long*)malloc(sizeof(long long) * 65536);
    prev = (long long*)malloc(sizeof(long long) * 32768);
    if (!head || !prev) { free(head); free(prev); free(w.p); return NULL; }
    for (i = 0; i < 65536; i++) head[i] = -1;
    for (i = 0; i < 32768; i++) prev[i] = -1;
    i = 0;
    while (i < n && !w.err) {
        int bestLen = 0, bestDist = 0;
        if (i + 2 < n) {
            uint32_t h = (((uint32_t)s[i] << 10) ^ ((uint32_t)s[i+1] << 5) ^ (uint32_t)s[i+2]) & 0xffff;
            long long cand = head[h];
            int chain = 0;
            while (cand >= 0 && chain < 32) {
                size_t d = i - (size_t)cand;
                size_t maxl, l;
                if (d == 0 || d > 32768) break;
                maxl = n - i; if (maxl > 258) maxl = 258;
                l = 0;
                while (l < maxl && s[(size_t)cand + l] == s[i + l]) l++;
                if ((int)l > bestLen) { bestLen = (int)l; bestDist = (int)d; if (l == maxl) break; }
                cand = prev[cand & 32767];
                chain++;
            }
            prev[i & 32767] = head[h];
            head[h] = (long long)i;
        }
        if (bestLen >= 3) {
            int lb, lv, db, dv, lc, dc;
            lc = len_code(bestLen, &lb, &lv);
            dc = dist_code(bestDist, &db, &dv);
            if (lc < 0 || dc < 0) { bestLen = 0; }
            else {
                bw_huff(&w, lc);
                if (lb) bw_bits(&w, (uint32_t)lv, lb);
                {
                    /* 距离码是 5 位固定 Huffman，按 MSB 优先写入。 */
                    uint32_t rev = 0; int k;
                    for (k = 0; k < 5; k++) rev |= ((uint32_t)((dc >> (4 - k)) & 1)) << k;
                    bw_bits(&w, rev, 5);
                }
                if (db) bw_bits(&w, (uint32_t)dv, db);
                i += (size_t)bestLen;
                continue;
            }
        }
        bw_huff(&w, (int)s[i]);
        i++;
    }
    bw_huff(&w, 256);
    bw_flush(&w);
    crc = nsoar_crc32_update(0, s, n);
    bw_byte(&w, (unsigned char)(crc & 0xff));
    bw_byte(&w, (unsigned char)((crc >> 8) & 0xff));
    bw_byte(&w, (unsigned char)((crc >> 16) & 0xff));
    bw_byte(&w, (unsigned char)((crc >> 24) & 0xff));
    bw_byte(&w, (unsigned char)(n & 0xff));
    bw_byte(&w, (unsigned char)((n >> 8) & 0xff));
    bw_byte(&w, (unsigned char)((n >> 16) & 0xff));
    bw_byte(&w, (unsigned char)((n >> 24) & 0xff));
    free(head); free(prev);
    if (w.err) { free(w.p); return NULL; }
    if (outLen) *outLen = (long long)w.n;
    return (char*)w.p;
}

/* Nsoar 字符串包装：解压失败返回空串，错误码由 nsoar_gzip_error 读取。 */
char* nsoar_gzip_decompress_str(const char* data, long long maxOut);
char* nsoar_gzip_decompress_str(const char* data, long long maxOut) {
    long long n = 0;
    char* p = nsoar_gzip_decompress(data, nsoar_cstr_len(data), maxOut, &n);
    if (!p) return nsoar_string_new("", 0);
    {
        char* s = nsoar_string_new(p, n);
        free(p);
        return s;
    }
}

char* nsoar_gzip_compress_str(const char* data);
char* nsoar_gzip_compress_str(const char* data) {
    long long n = 0;
    char* p = nsoar_gzip_compress(data, nsoar_cstr_len(data), &n);
    if (!p) return nsoar_string_new("", 0);
    {
        char* s = nsoar_string_new(p, n);
        free(p);
        return s;
    }
}

/* 原始 DEFLATE 解压（zip 条目用；无 gzip 头/尾）。 */
char* nsoar_inflate_raw_str(const char* data, long long maxOut);
char* nsoar_inflate_raw_str(const char* data, long long maxOut) {
    nsoar_br b;
    nsoar_ob o;
    char* s;
    nsoar_gzip_last_error = 0;
    if (maxOut <= 0) maxOut = 64 * 1024 * 1024;
    memset(&b, 0, sizeof(b));
    b.in = (const unsigned char*)data;
    b.inlen = (size_t)nsoar_cstr_len(data);
    memset(&o, 0, sizeof(o));
    o.max = (size_t)maxOut;
    if (nsoar_inflate_block(&b, &o) < 0) {
        free(o.p);
        nsoar_gzip_last_error = o.err ? o.err : 2;
        return nsoar_string_new("", 0);
    }
    s = nsoar_string_new((const char*)o.p, (long long)o.n);
    free(o.p);
    return s;
}
