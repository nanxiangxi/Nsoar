/* ============================================================================
 * ECDSA P-256（平台后端）
 *
 * Windows：BCrypt（ECDSA_P256，P1363 格式 r||s，64 字节）
 * POSIX  ：OpenSSL/LibreSSL EVP（DER 签名 ⇄ P1363 在 C 侧转换）
 *
 * Nsoar 侧完成 PEM/DER 解析，把原始分量/SPKI DER 传进来。
 * ========================================================================== */

#ifdef _WIN32

#define NS_ECDSA_SIGNATURE_FORMAT 0x00000008
#define NS_ECDSA_P256_MAGIC       0x32534345 /* "ECS2" */
#define NS_ECDSA_P256_PUBLIC      0x31534345 /* "ECS1" */

typedef struct {
    unsigned long Magic;
    unsigned long cbKey;
} nsoar_eckey_blob_hdr;

static int nsoar_ecdsa_sign_win(const unsigned char* x, const unsigned char* y,
                                const unsigned char* d, long long keylen,
                                const unsigned char* msg, long long msglen,
                                unsigned char** outSig, long long* outLen) {
    void* alg = NULL;
    void* key = NULL;
    unsigned char* blob;
    unsigned long blobLen, got = 0;
    nsoar_rstatus st;
    nsoar_sha256_ctx sc;
    unsigned char hash[32];
    unsigned char* sig;
    if (!nsoar_bcrypt_load() || !nsoar_rsa_load()) return 0; /* 同一 bcrypt.dll 函数表 */
    if (keylen != 32) return 0;
    blobLen = (unsigned long)(sizeof(nsoar_eckey_blob_hdr) + 96);
    blob = (unsigned char*)malloc(blobLen);
    if (!blob) return 0;
    {
        nsoar_eckey_blob_hdr h;
        h.Magic = NS_ECDSA_P256_MAGIC;
        h.cbKey = 32;
        memcpy(blob, &h, sizeof(h));
    }
    memcpy(blob + sizeof(nsoar_eckey_blob_hdr), x, 32);
    memcpy(blob + sizeof(nsoar_eckey_blob_hdr) + 32, y, 32);
    memcpy(blob + sizeof(nsoar_eckey_blob_hdr) + 64, d, 32);
    if (g_r_open(&alg, L"ECDSA_P256", NULL, 0) != 0) { free(blob); return 0; }
    st = g_r_import(alg, NULL, L"ECCPRIVATEBLOB", &key, blob, blobLen, 0);
    free(blob);
    if (st != 0 || !key) { g_r_close(alg); return 0; }
    {
        /* P1363 是密钥属性，不是 BCryptSignHash 的 dwFlags。 */
        unsigned long fmt = NS_ECDSA_SIGNATURE_FORMAT;
        g_bc_prop((void*)key, L"ECDSAFormat", (unsigned char*)&fmt, (unsigned long)sizeof(fmt), 0);
    }
    nsoar_sha256_init(&sc);
    nsoar_sha256_update(&sc, msg, (size_t)msglen);
    nsoar_sha256_final(&sc, hash);
    sig = (unsigned char*)malloc(64);
    if (!sig) { g_r_destroy(key); g_r_close(alg); return 0; }
    st = g_r_sign(key, NULL, hash, 32, sig, 64, &got, 0);
    g_r_destroy(key);
    g_r_close(alg);
    if (st != 0 || got != 64) { free(sig); return 0; }
    *outSig = sig;
    *outLen = 64;
    return 1;
}

static int nsoar_ecdsa_verify_win(const unsigned char* x, const unsigned char* y,
                                  long long keylen, const unsigned char* msg,
                                  long long msglen, const unsigned char* sig,
                                  long long siglen) {
    void* alg = NULL;
    void* key = NULL;
    unsigned char* blob;
    unsigned long blobLen;
    nsoar_rstatus st;
    nsoar_sha256_ctx sc;
    unsigned char hash[32];
    if (!nsoar_bcrypt_load() || !nsoar_rsa_load()) return 0;
    if (keylen != 32 || siglen != 64) return 0;
    blobLen = (unsigned long)(sizeof(nsoar_eckey_blob_hdr) + 64);
    blob = (unsigned char*)malloc(blobLen);
    if (!blob) return 0;
    {
        nsoar_eckey_blob_hdr h;
        h.Magic = NS_ECDSA_P256_PUBLIC;
        h.cbKey = 32;
        memcpy(blob, &h, sizeof(h));
    }
    memcpy(blob + sizeof(nsoar_eckey_blob_hdr), x, 32);
    memcpy(blob + sizeof(nsoar_eckey_blob_hdr) + 32, y, 32);
    if (g_r_open(&alg, L"ECDSA_P256", NULL, 0) != 0) { free(blob); return 0; }
    st = g_r_import(alg, NULL, L"ECCPUBLICBLOB", &key, blob, blobLen, 0);
    free(blob);
    if (st != 0 || !key) { g_r_close(alg); return 0; }
    {
        /* P1363 是密钥属性，不是 BCryptSignHash 的 dwFlags。 */
        unsigned long fmt = NS_ECDSA_SIGNATURE_FORMAT;
        g_bc_prop((void*)key, L"ECDSAFormat", (unsigned char*)&fmt, (unsigned long)sizeof(fmt), 0);
    }
    nsoar_sha256_init(&sc);
    nsoar_sha256_update(&sc, msg, (size_t)msglen);
    nsoar_sha256_final(&sc, hash);
    st = g_r_verify(key, NULL, hash, 32, (unsigned char*)sig, (unsigned long)siglen, 0);
    g_r_destroy(key);
    g_r_close(alg);
    return st == 0;
}

#else /* POSIX: OpenSSL EVP + DER ⇄ P1363 */

#include <dlfcn.h>

typedef void* (*nsoar_d2i_priv_fn)(void**, const unsigned char**, long);
typedef void* (*nsoar_d2i_pub_fn)(void**, const unsigned char**, long);
typedef void (*nsoar_pkey_free_fn)(void*);

static nsoar_d2i_priv_fn g_d2i_priv;
static nsoar_d2i_pub_fn g_d2i_pub;
static nsoar_pkey_free_fn g_pkey_free;
static int g_ec_ready = 0;

static int nsoar_ecdsa_load_posix(void) {
    if (g_ec_ready) return 1;
    if (!nsoar_evp_load()) return 0;
    /* 签名/校验所需的 gp_md_new/gp_sign_init/gp_sha256 等在 rt_rsa.inc
     * 的 POSIX 分支里加载；ECDSA 必须与 RSA 共用这张符号表。 */
    if (!nsoar_rsa_load_posix()) return 0;
    g_d2i_priv = (__typeof__(g_d2i_priv))dlsym(g_evp.lib, "d2i_AutoPrivateKey");
    g_d2i_pub = (__typeof__(g_d2i_pub))dlsym(g_evp.lib, "d2i_PUBKEY");
    g_pkey_free = (__typeof__(g_pkey_free))dlsym(g_evp.lib, "EVP_PKEY_free");
    if (!g_d2i_priv || !g_d2i_pub || !g_pkey_free) return 0;
    g_ec_ready = 1;
    return 1;
}

/* DER SEQUENCE{INTEGER r, INTEGER s} → 64 字节 r||s。 */
static int nsoar_der_sig_to_raw(const unsigned char* der, unsigned long n, unsigned char* raw) {
    unsigned long p, rl, sl, dst;
    const unsigned char* r;
    const unsigned char* s;
    if (n < 8 || der[0] != 0x30 || der[1] != (unsigned char)(n - 2)) return 0;
    p = 2;
    if (der[p] != 0x02) return 0;
    rl = der[p + 1];
    if (rl < 1 || p + 2 + rl > n) return 0;
    r = der + p + 2;
    p = p + 2 + rl;
    if (der[p] != 0x02) return 0;
    sl = der[p + 1];
    if (sl < 1 || p + 2 + sl > n) return 0;
    s = der + p + 2;
    while (rl > 0 && *r == 0) { r++; rl--; }
    while (sl > 0 && *s == 0) { s++; sl--; }
    if (rl > 32 || sl > 32) return 0;
    memset(raw, 0, 64);
    dst = 32 - rl;
    memcpy(raw + dst, r, rl);
    dst = 64 - sl;
    memcpy(raw + dst, s, sl);
    return 1;
}

/* 64 字节 r||s → DER SEQUENCE{INTEGER r, INTEGER s}。 */
static unsigned long nsoar_raw_sig_to_der(const unsigned char* raw, unsigned char* out) {
    const unsigned char* r = raw;
    const unsigned char* s = raw + 32;
    unsigned long rl = 32, sl = 32, p = 0;
    while (rl > 1 && *r == 0) { r++; rl--; }
    while (sl > 1 && *s == 0) { s++; sl--; }
    out[p++] = 0x30;
    out[p++] = (unsigned char)(4 + rl + sl + ((r[0] & 0x80) ? 1 : 0) + ((s[0] & 0x80) ? 1 : 0));
    out[p++] = 0x02;
    out[p++] = (unsigned char)(rl + ((r[0] & 0x80) ? 1 : 0));
    if (r[0] & 0x80) { out[p++] = 0; }
    memcpy(out + p, r, rl); p += rl;
    out[p++] = 0x02;
    out[p++] = (unsigned char)(sl + ((s[0] & 0x80) ? 1 : 0));
    if (s[0] & 0x80) { out[p++] = 0; }
    memcpy(out + p, s, sl); p += sl;
    return p;
}

static int nsoar_ecdsa_sign_posix(const unsigned char* privDer, long long privLen,
                                  const unsigned char* msg, long long msglen,
                                  unsigned char** outSig, long long* outLen) {
    const unsigned char* p = privDer;
    void* pkey = NULL;
    void* mctx = NULL;
    void* pctx = NULL;
    size_t slen = 0;
    unsigned char* der;
    unsigned char* raw;
    if (!nsoar_ecdsa_load_posix()) return 0;
    pkey = g_d2i_priv(NULL, &p, (long)privLen);
    if (!pkey) return 0;
    mctx = gp_md_new();
    if (!mctx) { g_pkey_free(pkey); return 0; }
    if (!gp_sign_init(mctx, &pctx, gp_sha256(), NULL, pkey)) goto fail;
    if (!gp_sign(mctx, NULL, &slen, NULL, 0)) goto fail;
    der = (unsigned char*)malloc(slen);
    if (!der) goto fail;
    if (!gp_sign(mctx, der, &slen, msg, (size_t)msglen)) { free(der); goto fail; }
    raw = (unsigned char*)malloc(64);
    if (!raw) { free(der); goto fail; }
    if (!nsoar_der_sig_to_raw(der, (unsigned long)slen, raw)) { free(der); free(raw); goto fail; }
    free(der);
    gp_md_free(mctx);
    g_pkey_free(pkey);
    *outSig = raw;
    *outLen = 64;
    return 1;
fail:
    gp_md_free(mctx);
    g_pkey_free(pkey);
    return 0;
}

static int nsoar_ecdsa_verify_posix(const unsigned char* pubDer, long long pubLen,
                                    const unsigned char* msg, long long msglen,
                                    const unsigned char* sig, long long siglen) {
    const unsigned char* p = pubDer;
    void* pkey = NULL;
    void* mctx = NULL;
    void* pctx = NULL;
    unsigned char der[80];
    unsigned long dlen;
    int ok = 0;
    if (!nsoar_ecdsa_load_posix()) return 0;
    if (siglen != 64) return 0;
    pkey = g_d2i_pub(NULL, &p, (long)pubLen);
    if (!pkey) return 0;
    dlen = nsoar_raw_sig_to_der(sig, der);
    mctx = gp_md_new();
    if (!mctx) { g_pkey_free(pkey); return 0; }
    if (gp_verify_init(mctx, &pctx, gp_sha256(), NULL, pkey) &&
        gp_verify(mctx, der, (size_t)dlen, msg, (size_t)msglen) == 1) {
        ok = 1;
    }
    gp_md_free(mctx);
    g_pkey_free(pkey);
    return ok;
}
#endif

#ifdef __APPLE__
static int nsoar_apple_ecdsa_sign(const unsigned char* derKey, long long derLen,
                                  const unsigned char* d, long long dlen,
                                  const unsigned char* x, const unsigned char* y,
                                  long long klen,
                                  const unsigned char* msg, long long msglen,
                                  unsigned char** outSig, long long* outLen);
static int nsoar_apple_ecdsa_verify(const unsigned char* x, const unsigned char* y,
                                    long long klen,
                                    const unsigned char* msg, long long msglen,
                                    const unsigned char* sig, long long siglen);
#endif

int nsoar_ecdsa_p256_available(void);
int nsoar_ecdsa_p256_available(void) {
#ifdef _WIN32
    return nsoar_rsa_load();
#elif defined(__APPLE__)
    return 1;
#else
    return nsoar_ecdsa_load_posix();
#endif
}

char* nsoar_ecdsa_p256_sign_str(const char* privDer, const char* x, const char* y,
                                const char* d, const char* msg);
char* nsoar_ecdsa_p256_sign_str(const char* privDer, const char* x, const char* y,
                                const char* d, const char* msg) {
    unsigned char* sig = NULL;
    long long n = 0;
    char* out;
    int ok;
    long long kl = nsoar_cstr_len(x);
#ifdef _WIN32
    ok = nsoar_ecdsa_sign_win((const unsigned char*)x, (const unsigned char*)y,
                              (const unsigned char*)d, kl,
                              (const unsigned char*)msg, nsoar_cstr_len(msg), &sig, &n);
#elif defined(__APPLE__)
    ok = nsoar_apple_ecdsa_sign((const unsigned char*)privDer, nsoar_cstr_len(privDer),
                                (const unsigned char*)d, nsoar_cstr_len(d),
                                (const unsigned char*)x, (const unsigned char*)y, kl,
                                (const unsigned char*)msg, nsoar_cstr_len(msg), &sig, &n);
#else
    (void)x; (void)y; (void)d;
    ok = nsoar_ecdsa_sign_posix((const unsigned char*)privDer, nsoar_cstr_len(privDer),
                                (const unsigned char*)msg, nsoar_cstr_len(msg), &sig, &n);
#endif
    if (!ok || !sig) {
        if (sig) free(sig);
        return nsoar_string_new("", 0);
    }
    out = nsoar_string_new((const char*)sig, n);
    free(sig);
    return out;
}

long long nsoar_ecdsa_p256_verify_str(const char* pubDer, const char* x, const char* y,
                                      const char* msg, const char* sig);
long long nsoar_ecdsa_p256_verify_str(const char* pubDer, const char* x, const char* y,
                                      const char* msg, const char* sig) {
    long long kl = nsoar_cstr_len(x);
#ifdef _WIN32
    return nsoar_ecdsa_verify_win((const unsigned char*)x, (const unsigned char*)y, kl,
                                  (const unsigned char*)msg, nsoar_cstr_len(msg),
                                  (const unsigned char*)sig, nsoar_cstr_len(sig));
#elif defined(__APPLE__)
    return nsoar_apple_ecdsa_verify((const unsigned char*)x, (const unsigned char*)y, kl,
                                    (const unsigned char*)msg, nsoar_cstr_len(msg),
                                    (const unsigned char*)sig, nsoar_cstr_len(sig));
#else
    (void)x; (void)y;
    return nsoar_ecdsa_verify_posix((const unsigned char*)pubDer, nsoar_cstr_len(pubDer),
                                    (const unsigned char*)msg, nsoar_cstr_len(msg),
                                    (const unsigned char*)sig, nsoar_cstr_len(sig));
#endif
}

#ifdef __APPLE__
/* ============================================================================
 * macOS：Security.framework（SecKey）ECDSA P-256 后端。
 * 私钥优先用 Nsoar 侧解析出的 SEC1/PKCS#8 DER；公钥用 x9.63（04||X||Y）。
 * 签名格式在 DER 与 P1363（r||s）之间转换。
 * ========================================================================== */
#include <Security/Security.h>

static int nsoar_apple_ec_der_to_raw(const unsigned char* der, unsigned long n,
                                     unsigned char* raw) {
    unsigned long p, rl, sl, dst;
    const unsigned char* r;
    const unsigned char* s;
    if (n < 8 || der[0] != 0x30 || der[1] != (unsigned char)(n - 2)) return 0;
    p = 2;
    if (der[p] != 0x02) return 0;
    rl = der[p + 1];
    if (rl < 1 || p + 2 + rl > n) return 0;
    r = der + p + 2;
    p = p + 2 + rl;
    if (der[p] != 0x02) return 0;
    sl = der[p + 1];
    if (sl < 1 || p + 2 + sl > n) return 0;
    s = der + p + 2;
    while (rl > 0 && *r == 0) { r++; rl--; }
    while (sl > 0 && *s == 0) { s++; sl--; }
    if (rl > 32 || sl > 32) return 0;
    memset(raw, 0, 64);
    dst = 32 - rl;
    memcpy(raw + dst, r, rl);
    dst = 64 - sl;
    memcpy(raw + dst, s, sl);
    return 1;
}

static unsigned long nsoar_apple_ec_raw_to_der(const unsigned char* raw, unsigned char* out) {
    const unsigned char* r = raw;
    const unsigned char* s = raw + 32;
    unsigned long rl = 32, sl = 32, p = 0;
    while (rl > 1 && *r == 0) { r++; rl--; }
    while (sl > 1 && *s == 0) { s++; sl--; }
    out[p++] = 0x30;
    out[p++] = (unsigned char)(4 + rl + sl + ((r[0] & 0x80) ? 1 : 0) + ((s[0] & 0x80) ? 1 : 0));
    out[p++] = 0x02;
    out[p++] = (unsigned char)(rl + ((r[0] & 0x80) ? 1 : 0));
    if (r[0] & 0x80) { out[p++] = 0; }
    memcpy(out + p, r, rl); p += rl;
    out[p++] = 0x02;
    out[p++] = (unsigned char)(sl + ((s[0] & 0x80) ? 1 : 0));
    if (s[0] & 0x80) { out[p++] = 0; }
    memcpy(out + p, s, sl); p += sl;
    return p;
}

/* 从 d/X/Y 构造 SEC1 ECPrivateKey DER（导入失败时的兜底）。 */
static unsigned char* nsoar_apple_ec_sec1(const unsigned char* x, const unsigned char* y,
                                          const unsigned char* d, long long klen,
                                          long long* outLen) {
    unsigned char* out;
    unsigned long p = 0, bodyLen;
    if (klen != 32) return NULL;
    out = (unsigned char*)malloc(128);
    if (!out) return NULL;
    /* SEQUENCE 长度 = 3(ver) + 34(d) + 12(params) + 70(pub) = 119 */
    bodyLen = 3 + (2 + 32) + 12 + 70;
    out[p++] = 0x30;
    out[p++] = 0x81;
    out[p++] = (unsigned char)bodyLen;
    out[p++] = 0x02; out[p++] = 0x01; out[p++] = 0x01;
    out[p++] = 0x04; out[p++] = 0x20;
    memcpy(out + p, d, 32); p += 32;
    out[p++] = 0xA0; out[p++] = 0x0A;
    out[p++] = 0x06; out[p++] = 0x08;
    out[p++] = 0x2A; out[p++] = 0x86; out[p++] = 0x48;
    out[p++] = 0xCE; out[p++] = 0x3D; out[p++] = 0x03;
    out[p++] = 0x01; out[p++] = 0x07;
    out[p++] = 0xA1; out[p++] = 0x44;
    out[p++] = 0x03; out[p++] = 0x42; out[p++] = 0x00;
    out[p++] = 0x04;
    memcpy(out + p, x, 32); p += 32;
    memcpy(out + p, y, 32); p += 32;
    *outLen = (long long)p;
    return out;
}

static SecKeyRef nsoar_apple_ec_key(int priv,
                                    const unsigned char* der, long long derLen,
                                    const unsigned char* d, long long dlen,
                                    const unsigned char* x, const unsigned char* y,
                                    long long klen) {
    CFDataRef data;
    CFMutableDictionaryRef attrs;
    CFNumberRef bits;
    CFErrorRef err = NULL;
    SecKeyRef key;
    int bitlen = 256;
    unsigned char pub[65];
    unsigned char* sec1 = NULL;
    long long sec1Len = 0;
    if (!priv) {
        if (klen != 32 || !x || !y) return NULL;
        pub[0] = 0x04;
        memcpy(pub + 1, x, 32);
        memcpy(pub + 33, y, 32);
        data = CFDataCreate(NULL, pub, 65);
    } else {
        /* Apple 的 EC 私钥导入格式是 x9.63：04||X||Y||D（97 字节）。 */
        if (klen == 32 && x && y && d) {
            unsigned char p97[97];
            p97[0] = 0x04;
            memcpy(p97 + 1, x, 32);
            memcpy(p97 + 33, y, 32);
            memcpy(p97 + 65, d, 32);
            data = CFDataCreate(NULL, p97, 97);
        } else {
            data = CFDataCreate(NULL, der, (CFIndex)derLen);
        }
    }
    if (!data) return NULL;
    attrs = CFDictionaryCreateMutable(NULL, 0, &kCFTypeDictionaryKeyCallBacks,
                                      &kCFTypeDictionaryValueCallBacks);
    bits = CFNumberCreate(NULL, kCFNumberIntType, &bitlen);
    if (!attrs || !bits) {
        if (attrs) CFRelease(attrs);
        if (bits) CFRelease(bits);
        CFRelease(data);
        return NULL;
    }
    CFDictionaryAddValue(attrs, kSecAttrKeyType, kSecAttrKeyTypeECSECPrimeRandom);
    CFDictionaryAddValue(attrs, kSecAttrKeyClass,
                         priv ? kSecAttrKeyClassPrivate : kSecAttrKeyClassPublic);
    CFDictionaryAddValue(attrs, kSecAttrKeySizeInBits, bits);
    key = SecKeyCreateWithData(data, attrs, &err);
    if (!key && getenv("NSOAR_ECC_DEBUG")) { fprintf(stderr, "[ecc] import failed: "); if (err) CFShow(err); fprintf(stderr, "\n"); }
    CFRelease(bits);
    CFRelease(attrs);
    CFRelease(data);
    if (err) CFRelease(err);
    if (!key && priv && x && y) {
        sec1 = nsoar_apple_ec_sec1(x, y, d, dlen, &sec1Len);
        if (sec1) {
            CFDataRef d2 = CFDataCreate(NULL, sec1, (CFIndex)sec1Len);
            free(sec1);
            if (d2) {
                attrs = CFDictionaryCreateMutable(NULL, 0, &kCFTypeDictionaryKeyCallBacks,
                                                  &kCFTypeDictionaryValueCallBacks);
                bits = CFNumberCreate(NULL, kCFNumberIntType, &bitlen);
                if (attrs && bits) {
                    CFDictionaryAddValue(attrs, kSecAttrKeyType, kSecAttrKeyTypeECSECPrimeRandom);
                    CFDictionaryAddValue(attrs, kSecAttrKeyClass, kSecAttrKeyClassPrivate);
                    CFDictionaryAddValue(attrs, kSecAttrKeySizeInBits, bits);
                    err = NULL;
                    key = SecKeyCreateWithData(d2, attrs, &err);
                    if (err) CFRelease(err);
                }
                if (bits) CFRelease(bits);
                if (attrs) CFRelease(attrs);
                CFRelease(d2);
            }
        }
    }
    return key;
}

static int nsoar_apple_ecdsa_sign(const unsigned char* derKey, long long derLen,
                                  const unsigned char* d, long long dlen,
                                  const unsigned char* x, const unsigned char* y,
                                  long long klen,
                                  const unsigned char* msg, long long msglen,
                                  unsigned char** outSig, long long* outLen) {
    SecKeyRef key = nsoar_apple_ec_key(1, derKey, derLen, d, dlen, x, y, klen);
    CFDataRef m, sig;
    CFErrorRef err = NULL;
    const UInt8* bp;
    CFIndex ln;
    unsigned char* raw;
    if (!key) return 0;
    m = CFDataCreate(NULL, msg, (CFIndex)msglen);
    if (!m) { CFRelease(key); return 0; }
    sig = SecKeyCreateSignature(key, kSecKeyAlgorithmECDSASignatureMessageX962SHA256, m, &err);
    CFRelease(m);
    CFRelease(key);
    if (err) CFRelease(err);
    if (!sig) return 0;
    bp = CFDataGetBytePtr(sig);
    ln = CFDataGetLength(sig);
    raw = (unsigned char*)malloc(64);
    if (raw) {
        if (nsoar_apple_ec_der_to_raw(bp, (unsigned long)ln, raw)) {
            *outSig = raw;
            *outLen = 64;
        } else {
            free(raw);
            raw = NULL;
        }
    }
    CFRelease(sig);
    return raw != NULL;
}

static int nsoar_apple_ecdsa_verify(const unsigned char* x, const unsigned char* y,
                                    long long klen,
                                    const unsigned char* msg, long long msglen,
                                    const unsigned char* sig, long long siglen) {
    SecKeyRef key = nsoar_apple_ec_key(0, NULL, 0, NULL, 0, x, y, klen);
    CFDataRef m, s;
    unsigned char der[80];
    unsigned long derLen;
    Boolean ok;
    CFErrorRef err = NULL;
    if (!key || siglen != 64) { if (key) CFRelease(key); return 0; }
    m = CFDataCreate(NULL, msg, (CFIndex)msglen);
    derLen = nsoar_apple_ec_raw_to_der(sig, der);
    s = CFDataCreate(NULL, der, (CFIndex)derLen);
    if (!m || !s) {
        if (m) CFRelease(m);
        if (s) CFRelease(s);
        CFRelease(key);
        return 0;
    }
    ok = SecKeyVerifySignature(key, kSecKeyAlgorithmECDSASignatureMessageX962SHA256, m, s, &err);
    CFRelease(m);
    CFRelease(s);
    CFRelease(key);
    if (err) CFRelease(err);
    return ok ? 1 : 0;
}
#endif /* __APPLE__ */
