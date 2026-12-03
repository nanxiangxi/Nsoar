/* ============================================================================
 * RSA-PSS（SHA-256, salt=32）平台后端
 *
 * 输入是 PKCS#1 原始分量（大端字节串），DER/PEM 解析在 Nsoar 侧完成。
 * Windows：BCrypt（BCRYPT_RSAPRIVATE_BLOB / RSA1 公钥 blob）
 * POSIX  ：OpenSSL/LibreSSL EVP（RSA_set0_* + PSS padding）
 * ========================================================================== */

#ifdef _WIN32

typedef long nsoar_rstatus;
typedef void* nsoar_rsa_alg;
typedef void* nsoar_rsa_key;

typedef nsoar_rstatus (WINAPI* nsoar_r_fn_open)(nsoar_rsa_alg*, const WCHAR*, const WCHAR*, unsigned long);
typedef nsoar_rstatus (WINAPI* nsoar_r_fn_import)(nsoar_rsa_alg, nsoar_rsa_key, const WCHAR*, nsoar_rsa_key*, unsigned char*, unsigned long, unsigned long);
typedef nsoar_rstatus (WINAPI* nsoar_r_fn_sign)(nsoar_rsa_key, void*, unsigned char*, unsigned long, unsigned char*, unsigned long, unsigned long*, unsigned long);
typedef nsoar_rstatus (WINAPI* nsoar_r_fn_verify)(nsoar_rsa_key, void*, unsigned char*, unsigned long, unsigned char*, unsigned long, unsigned long);
typedef nsoar_rstatus (WINAPI* nsoar_r_fn_destroy)(nsoar_rsa_key);
typedef nsoar_rstatus (WINAPI* nsoar_r_fn_close)(nsoar_rsa_alg);

typedef struct {
    unsigned long Magic;
    unsigned long BitLength;
    unsigned long cbPublicExp;
    unsigned long cbModulus;
    unsigned long cbPrime1;
    unsigned long cbPrime2;
} nsoar_rsa_blob_hdr;

typedef struct {
    const WCHAR* pszAlgId;
    unsigned long cbSalt;
} nsoar_pss_info;

static nsoar_r_fn_open g_r_open;
static nsoar_r_fn_import g_r_import;
static nsoar_r_fn_sign g_r_sign;
static nsoar_r_fn_verify g_r_verify;
static nsoar_r_fn_destroy g_r_destroy;
static nsoar_r_fn_close g_r_close;
static int g_r_state = 0;

static int nsoar_rsa_load(void) {
    HMODULE h;
    if (g_r_state) return g_r_state == 1;
    g_r_state = 2;
    h = LoadLibraryA("bcrypt.dll");
    if (!h) return 0;
    g_r_open = (nsoar_r_fn_open)(void*)GetProcAddress(h, "BCryptOpenAlgorithmProvider");
    g_r_import = (nsoar_r_fn_import)(void*)GetProcAddress(h, "BCryptImportKeyPair");
    g_r_sign = (nsoar_r_fn_sign)(void*)GetProcAddress(h, "BCryptSignHash");
    g_r_verify = (nsoar_r_fn_verify)(void*)GetProcAddress(h, "BCryptVerifySignature");
    g_r_destroy = (nsoar_r_fn_destroy)(void*)GetProcAddress(h, "BCryptDestroyKey");
    g_r_close = (nsoar_r_fn_close)(void*)GetProcAddress(h, "BCryptCloseAlgorithmProvider");
    if (!g_r_open || !g_r_import || !g_r_sign || !g_r_verify || !g_r_destroy || !g_r_close)
        return 0;
    g_r_state = 1;
    return 1;
}

static unsigned long nsoar_rsa_bitlen(const unsigned char* n, long long nlen) {
    unsigned long bits = (unsigned long)(nlen * 8);
    if (nlen > 0 && n[0] == 0) bits = (unsigned long)((nlen - 1) * 8);
    return bits;
}

static int nsoar_rsa_sign_win(const unsigned char* n, long long nlen,
                              const unsigned char* e, long long elen,
                              const unsigned char* d, long long dlen,
                              const unsigned char* p, long long plen,
                              const unsigned char* q, long long qlen,
                              const unsigned char* dp, long long dplen,
                              const unsigned char* dq, long long dqlen,
                              const unsigned char* qi, long long qilen,
                              const unsigned char* msg, long long msglen,
                              unsigned char** outSig, long long* outLen) {
    nsoar_rsa_alg alg = NULL;
    nsoar_rsa_key key = NULL;
    nsoar_rsa_blob_hdr hdr;
    unsigned char* blob;
    unsigned long blobLen, got = 0;
    nsoar_rstatus st;
    nsoar_sha256_ctx sc;
    unsigned char hash[32];
    nsoar_pss_info pss;
    unsigned char* sig;
    unsigned long cap;
    long long off;
    (void)d; (void)dlen;
    if (!nsoar_rsa_load()) return 0;
    if (nlen <= 0 || elen <= 0 || plen <= 0 || qlen <= 0) return 0;
    blobLen = (unsigned long)(sizeof(hdr) + elen + nlen + plen + qlen + dplen + dqlen + qilen);
    blob = (unsigned char*)malloc(blobLen);
    if (!blob) return 0;
    hdr.Magic = 0x32415352; /* RSA2 */
    hdr.BitLength = nsoar_rsa_bitlen(n, nlen);
    hdr.cbPublicExp = (unsigned long)elen;
    hdr.cbModulus = (unsigned long)nlen;
    hdr.cbPrime1 = (unsigned long)plen;
    hdr.cbPrime2 = (unsigned long)qlen;
    memcpy(blob, &hdr, sizeof(hdr));
    off = (long long)sizeof(hdr);
    memcpy(blob + off, e, (size_t)elen); off += elen;
    memcpy(blob + off, n, (size_t)nlen); off += nlen;
    memcpy(blob + off, p, (size_t)plen); off += plen;
    memcpy(blob + off, q, (size_t)qlen); off += qlen;
    memcpy(blob + off, dp, (size_t)dplen); off += dplen;
    memcpy(blob + off, dq, (size_t)dqlen); off += dqlen;
    memcpy(blob + off, qi, (size_t)qilen); off += qilen;
    if (g_r_open(&alg, L"RSA", NULL, 0) != 0) { free(blob); return 0; }
    st = g_r_import(alg, NULL, L"RSAPRIVATEBLOB", &key, blob, blobLen, 0);
    free(blob);
    if (st != 0 || !key) { g_r_close(alg); return 0; }
    nsoar_sha256_init(&sc);
    nsoar_sha256_update(&sc, msg, (size_t)msglen);
    nsoar_sha256_final(&sc, hash);
    pss.pszAlgId = L"SHA256";
    pss.cbSalt = 32;
    cap = (unsigned long)nlen;
    sig = (unsigned char*)malloc(cap);
    if (!sig) { g_r_destroy(key); g_r_close(alg); return 0; }
    st = g_r_sign(key, &pss, hash, 32, sig, cap, &got, 8 /* BCRYPT_PAD_PSS */);
    g_r_destroy(key);
    g_r_close(alg);
    if (st != 0) { free(sig); return 0; }
    *outSig = sig;
    *outLen = (long long)got;
    return 1;
}

static int nsoar_rsa_verify_win(const unsigned char* n, long long nlen,
                                const unsigned char* e, long long elen,
                                const unsigned char* msg, long long msglen,
                                const unsigned char* sig, long long siglen) {
    nsoar_rsa_alg alg = NULL;
    nsoar_rsa_key key = NULL;
    nsoar_rsa_blob_hdr hdr;
    unsigned char* blob;
    unsigned long blobLen;
    nsoar_rstatus st;
    nsoar_sha256_ctx sc;
    unsigned char hash[32];
    nsoar_pss_info pss;
    if (!nsoar_rsa_load()) return 0;
    if (nlen <= 0 || elen <= 0 || siglen <= 0) return 0;
    blobLen = (unsigned long)(sizeof(hdr) + elen + nlen);
    blob = (unsigned char*)malloc(blobLen);
    if (!blob) return 0;
    hdr.Magic = 0x31415352; /* RSA1 */
    hdr.BitLength = nsoar_rsa_bitlen(n, nlen);
    hdr.cbPublicExp = (unsigned long)elen;
    hdr.cbModulus = (unsigned long)nlen;
    hdr.cbPrime1 = 0;
    hdr.cbPrime2 = 0;
    memcpy(blob, &hdr, sizeof(hdr));
    memcpy(blob + sizeof(hdr), e, (size_t)elen);
    memcpy(blob + sizeof(hdr) + elen, n, (size_t)nlen);
    if (g_r_open(&alg, L"RSA", NULL, 0) != 0) { free(blob); return 0; }
    st = g_r_import(alg, NULL, L"RSAPUBLICBLOB", &key, blob, blobLen, 0);
    free(blob);
    if (st != 0 || !key) { g_r_close(alg); return 0; }
    nsoar_sha256_init(&sc);
    nsoar_sha256_update(&sc, msg, (size_t)msglen);
    nsoar_sha256_final(&sc, hash);
    pss.pszAlgId = L"SHA256";
    pss.cbSalt = 32;
    st = g_r_verify(key, &pss, hash, 32, (unsigned char*)sig, (unsigned long)siglen, 8);
    g_r_destroy(key);
    g_r_close(alg);
    return st == 0;
}

#else /* POSIX: OpenSSL */

typedef void* nsoar_bn;
typedef void* nsoar_rsa;

typedef nsoar_rsa (*r_fn_rsa_new)(void);
typedef void (*r_fn_rsa_free)(nsoar_rsa);
typedef nsoar_bn (*r_fn_bn_bin2bn)(const unsigned char*, int, nsoar_bn);
typedef void (*r_fn_bn_free)(nsoar_bn);
typedef int (*r_fn_set0_key)(nsoar_rsa, nsoar_bn, nsoar_bn, nsoar_bn);
typedef int (*r_fn_set0_factors)(nsoar_rsa, nsoar_bn, nsoar_bn);
typedef int (*r_fn_set0_crt)(nsoar_rsa, nsoar_bn, nsoar_bn, nsoar_bn);
typedef void* (*r_fn_pkey_new)(void);
typedef void (*r_fn_pkey_free)(void*);
typedef int (*r_fn_pkey_assign_rsa)(void*, nsoar_rsa);
typedef const void* (*r_fn_sha256)(void);
typedef void* (*r_fn_md_ctx_new)(void);
typedef void (*r_fn_md_ctx_free)(void*);
typedef int (*r_fn_digest_sign_init)(void*, void**, const void*, void*, void*);
typedef int (*r_fn_digest_verify_init)(void*, void**, const void*, void*, void*);
typedef int (*r_fn_digest_sign)(void*, unsigned char*, size_t*, const unsigned char*, size_t);
typedef int (*r_fn_digest_verify)(void*, const unsigned char*, size_t, const unsigned char*, size_t);
typedef int (*r_fn_ctx_set_padding)(void*, int);
typedef int (*r_fn_ctx_set_saltlen)(void*, int);

#define NS_RSA_PSS_PADDING 6
#define NS_RSA_PSS_SALT_DIGEST (-1)

static r_fn_rsa_new gp_rsa_new; static r_fn_rsa_free gp_rsa_free;
static r_fn_bn_bin2bn gp_bn_bin2bn; static r_fn_bn_free gp_bn_free;
static r_fn_set0_key gp_set0_key; static r_fn_set0_factors gp_set0_factors;
static r_fn_set0_crt gp_set0_crt;
static r_fn_pkey_new gp_pkey_new; static r_fn_pkey_free gp_pkey_free;
static r_fn_pkey_assign_rsa gp_assign_rsa;
static r_fn_sha256 gp_sha256;
static r_fn_md_ctx_new gp_md_new; static r_fn_md_ctx_free gp_md_free;
static r_fn_digest_sign_init gp_sign_init; static r_fn_digest_verify_init gp_verify_init;
static r_fn_digest_sign gp_sign; static r_fn_digest_verify gp_verify;
static r_fn_ctx_set_padding gp_pad; static r_fn_ctx_set_saltlen gp_salt;
static int g_rsa_ready = 0;

static int nsoar_rsa_load_posix(void) {
#define NS_RSYM(var, name) var = (__typeof__(var))dlsym(g_evp.lib, name)
    if (g_rsa_ready) return 1;
    if (!nsoar_evp_load()) return 0;
    NS_RSYM(gp_rsa_new, "RSA_new");
    NS_RSYM(gp_rsa_free, "RSA_free");
    NS_RSYM(gp_bn_bin2bn, "BN_bin2bn");
    NS_RSYM(gp_bn_free, "BN_free");
    NS_RSYM(gp_set0_key, "RSA_set0_key");
    NS_RSYM(gp_set0_factors, "RSA_set0_factors");
    NS_RSYM(gp_set0_crt, "RSA_set0_crt_params");
    NS_RSYM(gp_pkey_new, "EVP_PKEY_new");
    NS_RSYM(gp_pkey_free, "EVP_PKEY_free");
    NS_RSYM(gp_assign_rsa, "EVP_PKEY_assign_RSA");
    NS_RSYM(gp_sha256, "EVP_sha256");
    NS_RSYM(gp_md_new, "EVP_MD_CTX_new");
    NS_RSYM(gp_md_free, "EVP_MD_CTX_free");
    NS_RSYM(gp_sign_init, "EVP_DigestSignInit");
    NS_RSYM(gp_verify_init, "EVP_DigestVerifyInit");
    NS_RSYM(gp_sign, "EVP_DigestSign");
    NS_RSYM(gp_verify, "EVP_DigestVerify");
    NS_RSYM(gp_pad, "EVP_PKEY_CTX_set_rsa_padding");
    NS_RSYM(gp_salt, "EVP_PKEY_CTX_set_rsa_pss_saltlen");
#undef NS_RSYM
    if (!gp_rsa_new || !gp_rsa_free || !gp_bn_bin2bn || !gp_bn_free || !gp_set0_key ||
        !gp_set0_factors || !gp_set0_crt || !gp_pkey_new || !gp_pkey_free ||
        !gp_assign_rsa || !gp_sha256 || !gp_md_new || !gp_md_free || !gp_sign_init ||
        !gp_verify_init || !gp_sign || !gp_verify || !gp_pad || !gp_salt) return 0;
    g_rsa_ready = 1;
    return 1;
}

static nsoar_bn r_bn(const unsigned char* p, long long n) {
    return gp_bn_bin2bn(p, (int)n, NULL);
}

static nsoar_rsa r_build(const unsigned char* n, long long nlen,
                         const unsigned char* e, long long elen,
                         const unsigned char* d, long long dlen,
                         const unsigned char* p, long long plen,
                         const unsigned char* q, long long qlen,
                         const unsigned char* dp, long long dplen,
                         const unsigned char* dq, long long dqlen,
                         const unsigned char* qi, long long qilen,
                         int priv) {
    nsoar_rsa rsa = gp_rsa_new();
    nsoar_bn bn_n, bn_e, bn_d = NULL, bn_p = NULL, bn_q = NULL, bn_dp = NULL, bn_dq = NULL, bn_qi = NULL;
    if (!rsa) return NULL;
    bn_n = r_bn(n, nlen);
    bn_e = r_bn(e, elen);
    if (!bn_n || !bn_e) { if (bn_n) gp_bn_free(bn_n); if (bn_e) gp_bn_free(bn_e); gp_rsa_free(rsa); return NULL; }
    if (priv) {
        bn_d = r_bn(d, dlen);
        bn_p = r_bn(p, plen);
        bn_q = r_bn(q, qlen);
        bn_dp = r_bn(dp, dplen);
        bn_dq = r_bn(dq, dqlen);
        bn_qi = r_bn(qi, qilen);
        if (!bn_d || !bn_p || !bn_q || !bn_dp || !bn_dq || !bn_qi) {
            gp_bn_free(bn_n); gp_bn_free(bn_e); gp_bn_free(bn_d); gp_bn_free(bn_p);
            gp_bn_free(bn_q); gp_bn_free(bn_dp); gp_bn_free(bn_dq); gp_bn_free(bn_qi);
            gp_rsa_free(rsa);
            return NULL;
        }
        gp_set0_key(rsa, bn_n, bn_e, bn_d);
        gp_set0_factors(rsa, bn_p, bn_q);
        gp_set0_crt(rsa, bn_dp, bn_dq, bn_qi);
    } else {
        gp_set0_key(rsa, bn_n, bn_e, NULL);
    }
    return rsa;
}

static int nsoar_rsa_pss_sign_posix(const unsigned char* n, long long nlen,
                                    const unsigned char* e, long long elen,
                                    const unsigned char* d, long long dlen,
                                    const unsigned char* p, long long plen,
                                    const unsigned char* q, long long qlen,
                                    const unsigned char* dp, long long dplen,
                                    const unsigned char* dq, long long dqlen,
                                    const unsigned char* qi, long long qilen,
                                    const unsigned char* msg, long long msglen,
                                    unsigned char** outSig, long long* outLen) {
    nsoar_rsa rsa;
    void* pkey;
    void* mctx;
    void* pctx = NULL;
    size_t slen = 0;
    unsigned char* sig;
    if (!nsoar_rsa_load_posix()) return 0;
    rsa = r_build(n, nlen, e, elen, d, dlen, p, plen, q, qlen, dp, dplen, dq, dqlen, qi, qilen, 1);
    if (!rsa) return 0;
    pkey = gp_pkey_new();
    if (!pkey) { gp_rsa_free(rsa); return 0; }
    if (!gp_assign_rsa(pkey, rsa)) { gp_pkey_free(pkey); gp_rsa_free(rsa); return 0; }
    mctx = gp_md_new();
    if (!mctx) { gp_pkey_free(pkey); return 0; }
    if (!gp_sign_init(mctx, &pctx, gp_sha256(), NULL, pkey)) goto fail;
    if (!gp_pad(pctx, NS_RSA_PSS_PADDING)) goto fail;
    if (!gp_salt(pctx, NS_RSA_PSS_SALT_DIGEST)) goto fail;
    if (!gp_sign(mctx, NULL, &slen, NULL, 0)) goto fail;
    sig = (unsigned char*)malloc(slen);
    if (!sig) goto fail;
    if (!gp_sign(mctx, sig, &slen, msg, (size_t)msglen)) { free(sig); goto fail; }
    gp_md_free(mctx);
    gp_pkey_free(pkey);
    *outSig = sig;
    *outLen = (long long)slen;
    return 1;
fail:
    gp_md_free(mctx);
    gp_pkey_free(pkey);
    return 0;
}

static int nsoar_rsa_pss_verify_posix(const unsigned char* n, long long nlen,
                                      const unsigned char* e, long long elen,
                                      const unsigned char* msg, long long msglen,
                                      const unsigned char* sig, long long siglen) {
    nsoar_rsa rsa;
    void* pkey;
    void* mctx;
    void* pctx = NULL;
    int ok;
    if (!nsoar_rsa_load_posix()) return 0;
    rsa = r_build(n, nlen, e, elen, NULL, 0, NULL, 0, NULL, 0, NULL, 0, NULL, 0, NULL, 0, 0);
    if (!rsa) return 0;
    pkey = gp_pkey_new();
    if (!pkey) { gp_rsa_free(rsa); return 0; }
    if (!gp_assign_rsa(pkey, rsa)) { gp_pkey_free(pkey); gp_rsa_free(rsa); return 0; }
    mctx = gp_md_new();
    if (!mctx) { gp_pkey_free(pkey); return 0; }
    ok = 0;
    if (gp_verify_init(mctx, &pctx, gp_sha256(), NULL, pkey) &&
        gp_pad(pctx, NS_RSA_PSS_PADDING) &&
        gp_salt(pctx, NS_RSA_PSS_SALT_DIGEST) &&
        gp_verify(mctx, sig, (size_t)siglen, msg, (size_t)msglen) == 1) {
        ok = 1;
    }
    gp_md_free(mctx);
    gp_pkey_free(pkey);
    return ok;
}
#endif

/* Nsoar 字符串包装。 */

char* nsoar_rsa_pss_sign_str(const char* n, const char* e, const char* d,
                             const char* p, const char* q, const char* dp,
                             const char* dq, const char* qi, const char* msg);
char* nsoar_rsa_pss_sign_str(const char* n, const char* e, const char* d,
                             const char* p, const char* q, const char* dp,
                             const char* dq, const char* qi, const char* msg) {
    unsigned char* sig = NULL;
    long long sigLen = 0;
    char* out;
    int ok;
#ifdef _WIN32
    ok = nsoar_rsa_sign_win((const unsigned char*)n, nsoar_cstr_len(n),
                            (const unsigned char*)e, nsoar_cstr_len(e),
                            (const unsigned char*)d, nsoar_cstr_len(d),
                            (const unsigned char*)p, nsoar_cstr_len(p),
                            (const unsigned char*)q, nsoar_cstr_len(q),
                            (const unsigned char*)dp, nsoar_cstr_len(dp),
                            (const unsigned char*)dq, nsoar_cstr_len(dq),
                            (const unsigned char*)qi, nsoar_cstr_len(qi),
                            (const unsigned char*)msg, nsoar_cstr_len(msg), &sig, &sigLen);
#else
    ok = nsoar_rsa_pss_sign_posix((const unsigned char*)n, nsoar_cstr_len(n),
                                  (const unsigned char*)e, nsoar_cstr_len(e),
                                  (const unsigned char*)d, nsoar_cstr_len(d),
                                  (const unsigned char*)p, nsoar_cstr_len(p),
                                  (const unsigned char*)q, nsoar_cstr_len(q),
                                  (const unsigned char*)dp, nsoar_cstr_len(dp),
                                  (const unsigned char*)dq, nsoar_cstr_len(dq),
                                  (const unsigned char*)qi, nsoar_cstr_len(qi),
                                  (const unsigned char*)msg, nsoar_cstr_len(msg), &sig, &sigLen);
#endif
    if (!ok || !sig) {
        if (sig) free(sig);
        return nsoar_string_new("", 0);
    }
    out = nsoar_string_new((const char*)sig, sigLen);
    free(sig);
    return out;
}

long long nsoar_rsa_pss_verify_str(const char* n, const char* e, const char* msg, const char* sig);
long long nsoar_rsa_pss_verify_str(const char* n, const char* e, const char* msg, const char* sig) {
#ifdef _WIN32
    return nsoar_rsa_verify_win((const unsigned char*)n, nsoar_cstr_len(n),
                                (const unsigned char*)e, nsoar_cstr_len(e),
                                (const unsigned char*)msg, nsoar_cstr_len(msg),
                                (const unsigned char*)sig, nsoar_cstr_len(sig));
#else
    return nsoar_rsa_pss_verify_posix((const unsigned char*)n, nsoar_cstr_len(n),
                                      (const unsigned char*)e, nsoar_cstr_len(e),
                                      (const unsigned char*)msg, nsoar_cstr_len(msg),
                                      (const unsigned char*)sig, nsoar_cstr_len(sig));
#endif
}

int nsoar_rsa_pss_available(void);
int nsoar_rsa_pss_available(void) {
#ifdef _WIN32
    return nsoar_rsa_load();
#else
    return nsoar_rsa_load_posix();
#endif
}
