/* ============================================================================
 * AES-GCM（平台后端）
 *
 * Windows：BCrypt（bcrypt.dll 动态解析，不新增导入库）
 * POSIX  ：OpenSSL/LibreSSL EVP（dlopen libcrypto）
 *
 * 输出布局：ciphertext || 16 字节 tag（加密）；
 * 解密输入同一布局。失败返回空串 / 空结果。
 * ========================================================================== */

#ifdef _WIN32

typedef long nsoar_ntstatus;
typedef void* nsoar_bcrypt_alg;
typedef void* nsoar_bcrypt_key;

typedef nsoar_ntstatus (WINAPI* nsoar_fn_bcrypt_open)(nsoar_bcrypt_alg*, const WCHAR*, const WCHAR*, unsigned long);
typedef nsoar_ntstatus (WINAPI* nsoar_fn_bcrypt_prop)(void*, const WCHAR*, unsigned char*, unsigned long, unsigned long);
typedef nsoar_ntstatus (WINAPI* nsoar_fn_bcrypt_genkey)(void*, nsoar_bcrypt_key*, unsigned char*, unsigned long, unsigned char*, unsigned long, unsigned long);
typedef nsoar_ntstatus (WINAPI* nsoar_fn_bcrypt_crypt)(void*, unsigned char*, unsigned long, void*, unsigned char*, unsigned long, unsigned char*, unsigned long, unsigned long*, unsigned long);
typedef nsoar_ntstatus (WINAPI* nsoar_fn_bcrypt_destroy)(nsoar_bcrypt_key);
typedef nsoar_ntstatus (WINAPI* nsoar_fn_bcrypt_close)(nsoar_bcrypt_alg);

typedef struct {
    unsigned long cbSize;
    unsigned long dwInfoVersion;
    unsigned char* pbNonce;
    unsigned long cbNonce;
    unsigned char* pbAuthData;
    unsigned long cbAuthData;
    unsigned char* pbTag;
    unsigned long cbTag;
    unsigned char* pbMacContext;
    unsigned long cbMacContext;
    unsigned long cbAAD;
    unsigned long long cbData;
    unsigned long dwFlags;
} nsoar_bcrypt_auth_info;

static nsoar_fn_bcrypt_open g_bc_open;
static nsoar_fn_bcrypt_prop g_bc_prop;
static nsoar_fn_bcrypt_genkey g_bc_genkey;
static nsoar_fn_bcrypt_crypt g_bc_encrypt;
static nsoar_fn_bcrypt_crypt g_bc_decrypt;
static nsoar_fn_bcrypt_destroy g_bc_destroy;
static nsoar_fn_bcrypt_close g_bc_close;
static int g_bc_state = 0;

static int nsoar_bcrypt_load(void) {
    HMODULE h;
    if (g_bc_state) return g_bc_state == 1;
    g_bc_state = 2;
    h = LoadLibraryA("bcrypt.dll");
    if (!h) return 0;
    g_bc_open = (nsoar_fn_bcrypt_open)(void*)GetProcAddress(h, "BCryptOpenAlgorithmProvider");
    g_bc_prop = (nsoar_fn_bcrypt_prop)(void*)GetProcAddress(h, "BCryptSetProperty");
    g_bc_genkey = (nsoar_fn_bcrypt_genkey)(void*)GetProcAddress(h, "BCryptGenerateSymmetricKey");
    g_bc_encrypt = (nsoar_fn_bcrypt_crypt)(void*)GetProcAddress(h, "BCryptEncrypt");
    g_bc_decrypt = (nsoar_fn_bcrypt_crypt)(void*)GetProcAddress(h, "BCryptDecrypt");
    g_bc_destroy = (nsoar_fn_bcrypt_destroy)(void*)GetProcAddress(h, "BCryptDestroyKey");
    g_bc_close = (nsoar_fn_bcrypt_close)(void*)GetProcAddress(h, "BCryptCloseAlgorithmProvider");
    if (!g_bc_open || !g_bc_prop || !g_bc_genkey || !g_bc_encrypt || !g_bc_decrypt || !g_bc_destroy || !g_bc_close)
        return 0;
    g_bc_state = 1;
    return 1;
}

static int nsoar_aead_win(int kind, int enc, const unsigned char* key, int keylen,
                              const unsigned char* iv, int ivlen,
                              const unsigned char* aad, int aadlen,
                              const unsigned char* in, int n,
                              unsigned char* out, unsigned char* tag) {
    nsoar_bcrypt_alg alg = NULL;
    nsoar_bcrypt_key k = NULL;
    nsoar_bcrypt_auth_info info;
    unsigned long got = 0;
    nsoar_ntstatus st;
    if (!nsoar_bcrypt_load()) return 0;
    if (g_bc_open(&alg, kind ? L"CHACHA20_POLY1305" : L"AES", NULL, 0) != 0) return 0;
    if (!kind && g_bc_prop((void*)alg, L"ChainingMode", (unsigned char*)L"ChainingModeGCM", (unsigned long)sizeof(L"ChainingModeGCM"), 0) != 0) {
        g_bc_close(alg);
        return 0;
    }
    if (g_bc_genkey((void*)alg, &k, NULL, 0, (unsigned char*)key, (unsigned long)keylen, 0) != 0) {
        g_bc_close(alg);
        return 0;
    }
    memset(&info, 0, sizeof(info));
    info.cbSize = (unsigned long)sizeof(info);
    info.dwInfoVersion = 1;
    info.pbNonce = (unsigned char*)iv;
    info.cbNonce = (unsigned long)ivlen;
    info.pbAuthData = (unsigned char*)aad;
    info.cbAuthData = (unsigned long)aadlen;
    info.pbTag = tag;
    info.cbTag = 16;
    if (enc)
        st = g_bc_encrypt((void*)k, (unsigned char*)in, (unsigned long)n, &info, NULL, 0,
                          out, (unsigned long)n, &got, 0);
    else
        st = g_bc_decrypt((void*)k, (unsigned char*)in, (unsigned long)n, &info, NULL, 0,
                          out, (unsigned long)n, &got, 0);
    g_bc_destroy(k);
    g_bc_close(alg);
    return st == 0 && got == (unsigned long)n;
}

#else /* POSIX: OpenSSL / LibreSSL EVP */

#include <dlfcn.h>

typedef struct { void* lib; int ready; int tried; } nsoar_evp_lib;
static nsoar_evp_lib g_evp;

typedef void* (*fn_evp_ctx_new)(void);
typedef void (*fn_evp_ctx_free)(void*);
typedef const void* (*fn_evp_cipher)(void);
typedef int (*fn_evp_init)(void*, const void*, void*, const unsigned char*, const unsigned char*);
typedef int (*fn_evp_update)(void*, unsigned char*, int*, const unsigned char*, int);
typedef int (*fn_evp_final)(void*, unsigned char*, int*);
typedef int (*fn_evp_ctrl)(void*, int, int, void*);
typedef int (*fn_evp_ctrl_ptr)(void*, int, int, void*);

static fn_evp_ctx_new e_new; static fn_evp_ctx_free e_free;
static fn_evp_cipher e_aes128, e_aes192, e_aes256, e_chacha;
static fn_evp_init e_enc_init, e_dec_init;
static fn_evp_update e_enc_upd, e_dec_upd;
static fn_evp_final e_enc_fin, e_dec_fin;
static fn_evp_ctrl e_ctrl;

#define NS_EVP_CTRL_GCM_SET_IVLEN 0x9
#define NS_EVP_CTRL_GCM_GET_TAG 0x10
#define NS_EVP_CTRL_GCM_SET_TAG 0x11

static int nsoar_evp_load(void) {
#ifdef __APPLE__
    /* Apple 系统 libcrypto 是 LibreSSL，dlopen 会直接 abort
     * （"loading libcrypto in an unsafe way"），SDK 也无 stub 可链接。
     * macOS 的加密后端必须走 Security/CommonCrypto；这里让 EVP 路径
     * 明确不可用，避免进程被系统直接终止。 */
    return 0;
#endif
    const char* names[] = {"libcrypto.so.3", "libcrypto.so.1.1", "libcrypto.so", "libcrypto.dylib", NULL};
    int i;
    if (g_evp.tried) return g_evp.ready;
    g_evp.tried = 1;
    for (i = 0; names[i] && !g_evp.lib; i++) g_evp.lib = dlopen(names[i], RTLD_NOW | RTLD_LOCAL);
    if (!g_evp.lib) return 0;
#define NS_EVP_SYM(var, name) var = (__typeof__(var))dlsym(g_evp.lib, name)
    NS_EVP_SYM(e_new, "EVP_CIPHER_CTX_new");
    NS_EVP_SYM(e_free, "EVP_CIPHER_CTX_free");
    NS_EVP_SYM(e_aes128, "EVP_aes_128_gcm");
    NS_EVP_SYM(e_aes192, "EVP_aes_192_gcm");
    NS_EVP_SYM(e_aes256, "EVP_aes_256_gcm");
    NS_EVP_SYM(e_chacha, "EVP_chacha20_poly1305");
    NS_EVP_SYM(e_enc_init, "EVP_EncryptInit_ex");
    NS_EVP_SYM(e_dec_init, "EVP_DecryptInit_ex");
    NS_EVP_SYM(e_enc_upd, "EVP_EncryptUpdate");
    NS_EVP_SYM(e_dec_upd, "EVP_DecryptUpdate");
    NS_EVP_SYM(e_enc_fin, "EVP_EncryptFinal_ex");
    NS_EVP_SYM(e_dec_fin, "EVP_DecryptFinal_ex");
    NS_EVP_SYM(e_ctrl, "EVP_CIPHER_CTX_ctrl");
#undef NS_EVP_SYM
    if (!e_new || !e_free || !e_aes128 || !e_aes192 || !e_aes256 ||
        !e_enc_init || !e_dec_init || !e_enc_upd || !e_dec_upd ||
        !e_enc_fin || !e_dec_fin || !e_ctrl) return 0;
    g_evp.ready = 1;
    return 1;
}

static const void* nsoar_evp_cipher_for(int kind, int keylen) {
    if (kind) return e_chacha ? e_chacha() : NULL;
    if (keylen == 16) return e_aes128();
    if (keylen == 24) return e_aes192();
    if (keylen == 32) return e_aes256();
    return NULL;
}

static int nsoar_aead_posix(int kind, int enc, const unsigned char* key, int keylen,
                               const unsigned char* iv, int ivlen,
                               const unsigned char* aad, int aadlen,
                               const unsigned char* in, int n,
                               unsigned char* out, unsigned char* tag) {
    void* ctx;
    const void* cipher;
    /* aadout 必须与 len 分开：EVP_*Update 处理 AAD 时按 OpenSSL 约定把
     * outl 置成 AAD 长度（实测 aadlen=12 → outl=12）。若沿用同一个 len，
     * 「非空 AAD + 空明文」就会把 12 当密文长度：total=12，out+12 越过
     * 输出缓冲（解密缓冲只有 cn+1 字节），且最终 total==n 判定失败 →
     * 空明文 + 非空 AAD 的 AEAD 在 OpenSSL 后端上必然失败。 */
    int len = 0, total = 0, aadout = 0;
    unsigned char one = 0;
    if (!nsoar_evp_load()) return 0;
    cipher = nsoar_evp_cipher_for(kind, keylen);
    if (!cipher || ivlen <= 0) return 0;
    ctx = e_new();
    if (!ctx) return 0;
    if (enc) {
        if (!e_enc_init(ctx, cipher, NULL, NULL, NULL)) goto fail;
        if (!e_ctrl(ctx, NS_EVP_CTRL_GCM_SET_IVLEN, ivlen, NULL)) goto fail;
        if (!e_enc_init(ctx, NULL, NULL, key, iv)) goto fail;
        if (aadlen > 0 && !e_enc_upd(ctx, NULL, &aadout, aad, aadlen)) goto fail;
        if (n > 0 && !e_enc_upd(ctx, out, &len, in, n)) goto fail;
        total = len;
        if (!e_enc_fin(ctx, out + total, &len)) goto fail;
        total += len;
        if (!e_ctrl(ctx, NS_EVP_CTRL_GCM_GET_TAG, 16, tag)) goto fail;
        e_free(ctx);
        return total == n;
    }
    if (!e_dec_init(ctx, cipher, NULL, NULL, NULL)) goto fail;
    if (!e_ctrl(ctx, NS_EVP_CTRL_GCM_SET_IVLEN, ivlen, NULL)) goto fail;
    if (!e_dec_init(ctx, NULL, NULL, key, iv)) goto fail;
    if (aadlen > 0 && !e_dec_upd(ctx, NULL, &aadout, aad, aadlen)) goto fail;
    if (n > 0 && !e_dec_upd(ctx, out, &len, in, n)) goto fail;
    total = len;
    if (!e_ctrl(ctx, NS_EVP_CTRL_GCM_SET_TAG, 16, tag)) goto fail;
    if (!e_dec_fin(ctx, out + total, &len)) goto fail;
    total += len;
    e_free(ctx);
    return total == n;
fail:
    e_free(ctx);
    (void)one;
    return 0;
}
#endif

int nsoar_aes_gcm_available(void);
int nsoar_aes_gcm_available(void) {
#ifdef _WIN32
    return nsoar_bcrypt_load();
#elif defined(__APPLE__)
    return 1;
#else
    return nsoar_evp_load();
#endif
}

static int nsoar_apple_aes_gcm(int enc, const unsigned char* key, int keylen,
                               const unsigned char* iv, int ivlen,
                               const unsigned char* aad, int aadlen,
                               const unsigned char* in, int n,
                               unsigned char* out, unsigned char* tag);
static int nsoar_apple_chacha(int enc, const unsigned char* key, int keylen,
                              const unsigned char* iv, int ivlen,
                              const unsigned char* aad, int aadlen,
                              const unsigned char* in, int n,
                              unsigned char* out, unsigned char* tag);

static int nsoar_aead_run(int kind, int enc, const unsigned char* key, int keylen,
                             const unsigned char* iv, int ivlen,
                             const unsigned char* aad, int aadlen,
                             const unsigned char* in, int n,
                             unsigned char* out, unsigned char* tag) {
#ifdef _WIN32
    return nsoar_aead_win(kind, enc, key, keylen, iv, ivlen, aad, aadlen, in, n, out, tag);
#elif defined(__APPLE__)
    if (kind == 0) return nsoar_apple_aes_gcm(enc, key, keylen, iv, ivlen, aad, aadlen, in, n, out, tag);
    return nsoar_apple_chacha(enc, key, keylen, iv, ivlen, aad, aadlen, in, n, out, tag);
#else
    return nsoar_aead_posix(kind, enc, key, keylen, iv, ivlen, aad, aadlen, in, n, out, tag);
#endif
}

/* 加密：返回 ciphertext || tag(16)；失败返回空串。 */
char* nsoar_aes_gcm_encrypt_str(const char* key, const char* iv, const char* aad, const char* pt);
char* nsoar_aes_gcm_encrypt_str(const char* key, const char* iv, const char* aad, const char* pt) {
    long long kl = nsoar_cstr_len(key), il = nsoar_cstr_len(iv);
    long long al = nsoar_cstr_len(aad), n = nsoar_cstr_len(pt);
    unsigned char* buf;
    char* s;
    if (n < 0 || n > 0x7fffffff) return nsoar_string_new("", 0);
    buf = (unsigned char*)malloc((size_t)n + 16);
    if (!buf) return nsoar_string_new("", 0);
    if (!nsoar_aead_run(0, 1, (const unsigned char*)key, (int)kl, (const unsigned char*)iv, (int)il,
                           (const unsigned char*)aad, (int)al, (const unsigned char*)pt, (int)n,
                           buf, buf + n)) {
        free(buf);
        return nsoar_string_new("", 0);
    }
    s = nsoar_string_new((const char*)buf, n + 16);
    free(buf);
    return s;
}

/* 解密：输入 ciphertext || tag(16)；成功返回 "\x01" + 明文（区分空明文），失败返回空串。 */
char* nsoar_aes_gcm_decrypt_str(const char* key, const char* iv, const char* aad, const char* data);
char* nsoar_aes_gcm_decrypt_str(const char* key, const char* iv, const char* aad, const char* data) {
    long long kl = nsoar_cstr_len(key), il = nsoar_cstr_len(iv);
    long long al = nsoar_cstr_len(aad), n = nsoar_cstr_len(data);
    long long cn;
    unsigned char* buf;
    char* s;
    if (n < 16 || n > 0x7fffffff) return nsoar_string_new("", 0);
    cn = n - 16;
    buf = (unsigned char*)malloc((size_t)cn + 1);
    if (!buf) return nsoar_string_new("", 0);
    if (!nsoar_aead_run(0, 0, (const unsigned char*)key, (int)kl, (const unsigned char*)iv, (int)il,
                           (const unsigned char*)aad, (int)al, (const unsigned char*)data, (int)cn,
                           buf, (unsigned char*)data + cn)) {
        free(buf);
        return nsoar_string_new("", 0);
    }
    buf[cn] = 1;
    /* 把标志放在末尾，避免与明文前缀冲突。 */
    s = nsoar_string_new((const char*)buf, cn + 1);
    free(buf);
    return s;
}

/* Windows：BCrypt 的 CHACHA20_POLY1305 是**独立算法标识符**，老系统上
 * BCryptOpenAlgorithmProvider 会失败（AES provider 存在不等于 ChaCha 存在）。
 * 直接探测一次并缓存，避免把 AES 的可用性当成 ChaCha 的。 */
#ifdef _WIN32
static int g_bc_chacha_state = 0;
static int nsoar_bcrypt_chacha_probe(void) {
    nsoar_bcrypt_alg alg = NULL;
    if (g_bc_chacha_state) return g_bc_chacha_state == 1;
    g_bc_chacha_state = 2;
    if (!nsoar_bcrypt_load()) return 0;
    if (g_bc_open(&alg, L"CHACHA20_POLY1305", NULL, 0) != 0) return 0;
    g_bc_close(alg);
    g_bc_chacha_state = 1;
    return 1;
}
#endif

/* ChaCha20-Poly1305（同为平台后端；key 必须 32 字节）。 */
int nsoar_chacha20_poly1305_available(void);
int nsoar_chacha20_poly1305_available(void) {
#ifdef __APPLE__
    return 1;
#elif defined(_WIN32)
    return nsoar_bcrypt_chacha_probe();
#else
    /* POSIX EVP：AES-GCM 与 ChaCha20-Poly1305 是两个**独立的 cipher 符号**，
     * 不能把 AES 的可用性当成 ChaCha 的。libcrypto 的实现并不总是两者
     * 都提供旧式 EVP_CIPHER 接口——Android 的 libcrypto 是 BoringSSL，
     * 只有 EVP_AEAD_* API，没有 EVP_chacha20_poly1305。
     *
     * 沿用 AES 可用性会在这种后端上**谎报**可用：加密因为拿不到符号而回落
     * 纯 Nsoar 实现（密文仍正确），解密却会认定「后端说可用，所以空结果
     * 一定是认证失败」→ 能加密、不能解密（2026-12-09 Android CI 实测：
     * 77/92_chacha20_poly1305 的密文与 RFC 8439 向量逐字节一致，但所有
     * 解密都 AuthFailed）。因此这里必须显式要求 ChaCha 符号本身已解析。 */
    if (!nsoar_evp_load()) return 0;
    return e_chacha != NULL;
#endif
}

char* nsoar_chacha20_poly1305_encrypt_str(const char* key, const char* iv, const char* aad, const char* pt);
char* nsoar_chacha20_poly1305_encrypt_str(const char* key, const char* iv, const char* aad, const char* pt) {
    long long kl = nsoar_cstr_len(key), il = nsoar_cstr_len(iv);
    long long al = nsoar_cstr_len(aad), n = nsoar_cstr_len(pt);
    unsigned char* buf;
    char* s;
    if (kl != 32 || n < 0 || n > 0x7fffffff) return nsoar_string_new("", 0);
    buf = (unsigned char*)malloc((size_t)n + 16);
    if (!buf) return nsoar_string_new("", 0);
    if (!nsoar_aead_run(1, 1, (const unsigned char*)key, (int)kl, (const unsigned char*)iv, (int)il,
                        (const unsigned char*)aad, (int)al, (const unsigned char*)pt, (int)n,
                        buf, buf + n)) {
        free(buf);
        return nsoar_string_new("", 0);
    }
    s = nsoar_string_new((const char*)buf, n + 16);
    free(buf);
    return s;
}

char* nsoar_chacha20_poly1305_decrypt_str(const char* key, const char* iv, const char* aad, const char* data);
char* nsoar_chacha20_poly1305_decrypt_str(const char* key, const char* iv, const char* aad, const char* data) {
    long long kl = nsoar_cstr_len(key), il = nsoar_cstr_len(iv);
    long long al = nsoar_cstr_len(aad), n = nsoar_cstr_len(data);
    long long cn;
    unsigned char* buf;
    char* s;
    if (kl != 32 || n < 16 || n > 0x7fffffff) return nsoar_string_new("", 0);
    cn = n - 16;
    buf = (unsigned char*)malloc((size_t)cn + 1);
    if (!buf) return nsoar_string_new("", 0);
    if (!nsoar_aead_run(1, 0, (const unsigned char*)key, (int)kl, (const unsigned char*)iv, (int)il,
                        (const unsigned char*)aad, (int)al, (const unsigned char*)data, (int)cn,
                        buf, (unsigned char*)data + cn)) {
        free(buf);
        return nsoar_string_new("", 0);
    }
    buf[cn] = 1;
    s = nsoar_string_new((const char*)buf, cn + 1);
    free(buf);
    return s;
}

#ifdef __APPLE__
/* ============================================================================
 * macOS：Apple 系统 libcrypto 禁止 dlopen（直接 abort），AES-GCM 改用
 * CommonCrypto 的 AES-CTR/ECB 后端 + 纯 C 常量时间 GHASH。
 * ========================================================================== */
#include <CommonCrypto/CommonCryptor.h>

static void nsoar_apple_aes_ecb(const unsigned char* key, int keylen,
                                const unsigned char* in, unsigned char* out) {
    size_t moved = 0;
    (void)CCCrypt(kCCEncrypt, kCCAlgorithmAES, kCCOptionECBMode,
                  key, (size_t)keylen, NULL, in, 16, out, 16, &moved);
}

static int nsoar_apple_aes_ctr(const unsigned char* key, int keylen,
                               const unsigned char* iv, const unsigned char* in,
                               size_t n, unsigned char* out) {
    CCCryptorRef ref = NULL;
    size_t moved = 0, total = 0;
    CCCryptorStatus st = CCCryptorCreateWithMode(kCCEncrypt, kCCModeCTR,
                                                kCCAlgorithmAES, ccNoPadding,
                                                iv, key, (size_t)keylen,
                                                NULL, 0, 0, kCCModeOptionCTR_BE, &ref);
    if (st != kCCSuccess || !ref) return 0;
    st = CCCryptorUpdate(ref, in, n, out, n, &moved);
    if (st == kCCSuccess) total = moved;
    CCCryptorRelease(ref);
    return st == kCCSuccess && total == n;
}

/* GF(2^128) 乘法（GCM 的 GHASH），无秘密相关分支。 */
static void nsoar_apple_gf_mul(unsigned long long xh, unsigned long long xl,
                               unsigned long long hh, unsigned long long hl,
                               unsigned long long* zh, unsigned long long* zl) {
    unsigned long long a = 0, b = 0, vh = hh, vl = hl;
    int i;
    for (i = 127; i >= 0; --i) {
        unsigned long long bit = (i >= 64) ? ((xh >> (i - 64)) & 1ULL) : ((xl >> i) & 1ULL);
        unsigned long long mask = 0ULL - bit;
        unsigned long long lsb;
        a ^= vh & mask;
        b ^= vl & mask;
        lsb = vl & 1ULL;
        vl = (vl >> 1) | (vh << 63);
        vh >>= 1;
        vh ^= 0xe100000000000000ULL & (0ULL - lsb);
    }
    *zh = a;
    *zl = b;
}

static void nsoar_apple_ghash_update(unsigned long long* yh, unsigned long long* yl,
                                     const unsigned char* blk, unsigned long long hh,
                                     unsigned long long hl) {
    int i;
    unsigned long long xh = 0, xl = 0;
    /* 大端装载 16 字节块。 */
    for (i = 0; i < 8; i++) xh = (xh << 8) | blk[i];
    for (i = 8; i < 16; i++) xl = (xl << 8) | blk[i];
    xh ^= *yh;
    xl ^= *yl;
    nsoar_apple_gf_mul(xh, xl, hh, hl, yh, yl);
}

static void nsoar_apple_ghash_pad(unsigned long long* yh, unsigned long long* yl,
                                  const unsigned char* p, size_t n,
                                  unsigned long long hh, unsigned long long hl) {
    unsigned char blk[16];
    while (n >= 16) {
        nsoar_apple_ghash_update(yh, yl, p, hh, hl);
        p += 16;
        n -= 16;
    }
    if (n > 0) {
        memset(blk, 0, 16);
        memcpy(blk, p, n);
        nsoar_apple_ghash_update(yh, yl, blk, hh, hl);
    }
}

static int nsoar_apple_aes_gcm(int enc, const unsigned char* key, int keylen,
                               const unsigned char* iv, int ivlen,
                               const unsigned char* aad, int aadlen,
                               const unsigned char* in, int n,
                               unsigned char* out, unsigned char* tag) {
    unsigned char h[16], j0[16], ctr[16], s[16];
    unsigned char lenblk[16];
    unsigned long long yh = 0, yl = 0, hh = 0, hl = 0;
    int i;
    if (ivlen != 12 || (keylen != 16 && keylen != 24 && keylen != 32)) return 0;
    memset(h, 0, 16);
    nsoar_apple_aes_ecb(key, keylen, h, h);
    for (i = 0; i < 8; i++) hh = (hh << 8) | h[i];
    for (i = 8; i < 16; i++) hl = (hl << 8) | h[i];
    memcpy(j0, iv, 12);
    j0[12] = 0; j0[13] = 0; j0[14] = 0; j0[15] = 1;
    memcpy(ctr, iv, 12);
    ctr[12] = 0; ctr[13] = 0; ctr[14] = 0; ctr[15] = 2;
    if (enc) {
        if (n > 0 && !nsoar_apple_aes_ctr(key, keylen, ctr, in, (size_t)n, out)) return 0;
    }
    nsoar_apple_ghash_pad(&yh, &yl, aad, (size_t)aadlen, hh, hl);
    nsoar_apple_ghash_pad(&yh, &yl, enc ? out : in, (size_t)n, hh, hl);
    memset(lenblk, 0, 16);
    {
        unsigned long long abits = (unsigned long long)aadlen * 8ULL;
        unsigned long long cbits = (unsigned long long)n * 8ULL;
        for (i = 0; i < 8; i++) lenblk[i] = (unsigned char)(abits >> (56 - i * 8));
        for (i = 0; i < 8; i++) lenblk[8 + i] = (unsigned char)(cbits >> (56 - i * 8));
    }
    nsoar_apple_ghash_update(&yh, &yl, lenblk, hh, hl);
    nsoar_apple_aes_ecb(key, keylen, j0, s);
    {
        unsigned char calc[16];
        for (i = 0; i < 8; i++) calc[i] = (unsigned char)(yh >> (56 - i * 8));
        for (i = 0; i < 8; i++) calc[8 + i] = (unsigned char)(yl >> (56 - i * 8));
        for (i = 0; i < 16; i++) calc[i] ^= s[i];
        if (enc) {
            memcpy(tag, calc, 16);
        } else {
            unsigned char diff = 0;
            for (i = 0; i < 16; i++) diff |= (unsigned char)(calc[i] ^ tag[i]);
            if (diff != 0) return 0;
            if (n > 0 && !nsoar_apple_aes_ctr(key, keylen, ctr, in, (size_t)n, out)) return 0;
        }
    }
    return 1;
}
#endif /* __APPLE__ */

#ifdef __APPLE__
/* ============================================================================
 * macOS：CommonCrypto 没有 ChaCha20-Poly1305，这里用纯 C 的 ARX 实现
 * （RFC 8439；无秘密相关查表/分支）。
 * ========================================================================== */
static unsigned int nsoar_ch_ld32(const unsigned char* p) {
    return (unsigned int)p[0] | ((unsigned int)p[1] << 8) |
           ((unsigned int)p[2] << 16) | ((unsigned int)p[3] << 24);
}
static void nsoar_ch_st32(unsigned char* p, unsigned int v) {
    p[0] = (unsigned char)v; p[1] = (unsigned char)(v >> 8);
    p[2] = (unsigned char)(v >> 16); p[3] = (unsigned char)(v >> 24);
}
static unsigned int nsoar_ch_rotl(unsigned int v, int c) {
    return (v << c) | (v >> (32 - c));
}
#define NS_CH_QR(a, b, c, d) \
    a += b; d ^= a; d = nsoar_ch_rotl(d, 16); \
    c += d; b ^= c; b = nsoar_ch_rotl(b, 12); \
    a += b; d ^= a; d = nsoar_ch_rotl(d, 8); \
    c += d; b ^= c; b = nsoar_ch_rotl(b, 7);

static void nsoar_ch_block(const unsigned int in[16], unsigned int out[16]) {
    unsigned int x[16];
    int i;
    for (i = 0; i < 16; i++) x[i] = in[i];
    for (i = 0; i < 10; i++) {
        NS_CH_QR(x[0], x[4], x[8], x[12]);
        NS_CH_QR(x[1], x[5], x[9], x[13]);
        NS_CH_QR(x[2], x[6], x[10], x[14]);
        NS_CH_QR(x[3], x[7], x[11], x[15]);
        NS_CH_QR(x[0], x[5], x[10], x[15]);
        NS_CH_QR(x[1], x[6], x[11], x[12]);
        NS_CH_QR(x[2], x[7], x[8], x[13]);
        NS_CH_QR(x[3], x[4], x[9], x[14]);
    }
    for (i = 0; i < 16; i++) out[i] = x[i] + in[i];
}

static void nsoar_ch_xor(const unsigned char* key, const unsigned char* nonce,
                         unsigned int counter, const unsigned char* in,
                         size_t n, unsigned char* out) {
    unsigned int st[16], blk[16];
    unsigned char ks[64];
    size_t i;
    st[0] = 0x61707865; st[1] = 0x3320646e; st[2] = 0x79622d32; st[3] = 0x6b206574;
    for (i = 0; i < 8; i++) st[4 + i] = nsoar_ch_ld32(key + i * 4);
    st[12] = counter;
    st[13] = nsoar_ch_ld32(nonce);
    st[14] = nsoar_ch_ld32(nonce + 4);
    st[15] = nsoar_ch_ld32(nonce + 8);
    while (n > 0) {
        size_t take = n > 64 ? 64 : n;
        nsoar_ch_block(st, blk);
        for (i = 0; i < 16; i++) nsoar_ch_st32(ks + i * 4, blk[i]);
        for (i = 0; i < take; i++) out[i] = in[i] ^ ks[i];
        out += take; in += take; n -= take;
        st[12]++;
    }
}

/* Poly1305（5×26 位） */
typedef struct {
    unsigned int r[5];
    unsigned int h[5];
    unsigned int pad[4];
} nsoar_poly;

static void nsoar_poly_init(nsoar_poly* p, const unsigned char* key) {
    p->r[0] = nsoar_ch_ld32(key + 0) & 0x3ffffff;
    p->r[1] = (nsoar_ch_ld32(key + 3) >> 2) & 0x3ffff03;
    p->r[2] = (nsoar_ch_ld32(key + 6) >> 4) & 0x3ffc0ff;
    p->r[3] = (nsoar_ch_ld32(key + 9) >> 6) & 0x3f03fff;
    p->r[4] = (nsoar_ch_ld32(key + 12) >> 8) & 0x00fffff;
    p->h[0] = p->h[1] = p->h[2] = p->h[3] = p->h[4] = 0;
    p->pad[0] = nsoar_ch_ld32(key + 16);
    p->pad[1] = nsoar_ch_ld32(key + 20);
    p->pad[2] = nsoar_ch_ld32(key + 24);
    p->pad[3] = nsoar_ch_ld32(key + 28);
}

static void nsoar_poly_blocks(nsoar_poly* p, const unsigned char* m, size_t bytes, unsigned int hibit) {
    const unsigned int r0 = p->r[0], r1 = p->r[1], r2 = p->r[2], r3 = p->r[3], r4 = p->r[4];
    const unsigned int s1 = r1 * 5, s2 = r2 * 5, s3 = r3 * 5, s4 = r4 * 5;
    unsigned int h0 = p->h[0], h1 = p->h[1], h2 = p->h[2], h3 = p->h[3], h4 = p->h[4];
    while (bytes >= 16) {
        unsigned long long d0, d1, d2, d3, d4;
        unsigned int c;
        h0 += nsoar_ch_ld32(m + 0) & 0x3ffffff;
        h1 += (nsoar_ch_ld32(m + 3) >> 2) & 0x3ffffff;
        h2 += (nsoar_ch_ld32(m + 6) >> 4) & 0x3ffffff;
        h3 += (nsoar_ch_ld32(m + 9) >> 6) & 0x3ffffff;
        h4 += (nsoar_ch_ld32(m + 12) >> 8) | hibit;
        d0 = (unsigned long long)h0 * r0 + (unsigned long long)h1 * s4 + (unsigned long long)h2 * s3 + (unsigned long long)h3 * s2 + (unsigned long long)h4 * s1;
        d1 = (unsigned long long)h0 * r1 + (unsigned long long)h1 * r0 + (unsigned long long)h2 * s4 + (unsigned long long)h3 * s3 + (unsigned long long)h4 * s2;
        d2 = (unsigned long long)h0 * r2 + (unsigned long long)h1 * r1 + (unsigned long long)h2 * r0 + (unsigned long long)h3 * s4 + (unsigned long long)h4 * s3;
        d3 = (unsigned long long)h0 * r3 + (unsigned long long)h1 * r2 + (unsigned long long)h2 * r1 + (unsigned long long)h3 * r0 + (unsigned long long)h4 * s4;
        d4 = (unsigned long long)h0 * r4 + (unsigned long long)h1 * r3 + (unsigned long long)h2 * r2 + (unsigned long long)h3 * r1 + (unsigned long long)h4 * r0;
        c = (unsigned int)(d0 >> 26); h0 = (unsigned int)d0 & 0x3ffffff;
        d1 += c; c = (unsigned int)(d1 >> 26); h1 = (unsigned int)d1 & 0x3ffffff;
        d2 += c; c = (unsigned int)(d2 >> 26); h2 = (unsigned int)d2 & 0x3ffffff;
        d3 += c; c = (unsigned int)(d3 >> 26); h3 = (unsigned int)d3 & 0x3ffffff;
        d4 += c; c = (unsigned int)(d4 >> 26); h4 = (unsigned int)d4 & 0x3ffffff;
        h0 += c * 5; c = h0 >> 26; h0 &= 0x3ffffff; h1 += c;
        m += 16;
        bytes -= 16;
    }
    p->h[0] = h0; p->h[1] = h1; p->h[2] = h2; p->h[3] = h3; p->h[4] = h4;
}

static void nsoar_poly_finish(nsoar_poly* p, unsigned char* mac) {
    unsigned int h0 = p->h[0], h1 = p->h[1], h2 = p->h[2], h3 = p->h[3], h4 = p->h[4];
    unsigned int c, g0, g1, g2, g3, g4;
    unsigned int mask;
    unsigned long long f;
    c = h1 >> 26; h1 &= 0x3ffffff;
    h2 += c; c = h2 >> 26; h2 &= 0x3ffffff;
    h3 += c; c = h3 >> 26; h3 &= 0x3ffffff;
    h4 += c; c = h4 >> 26; h4 &= 0x3ffffff;
    h0 += c * 5; c = h0 >> 26; h0 &= 0x3ffffff; h1 += c;
    g0 = h0 + 5; c = g0 >> 26; g0 &= 0x3ffffff;
    g1 = h1 + c; c = g1 >> 26; g1 &= 0x3ffffff;
    g2 = h2 + c; c = g2 >> 26; g2 &= 0x3ffffff;
    g3 = h3 + c; c = g3 >> 26; g3 &= 0x3ffffff;
    g4 = h4 + c - (1U << 26);
    mask = (g4 >> 31) - 1;
    g0 &= mask; g1 &= mask; g2 &= mask; g3 &= mask; g4 &= mask;
    mask = ~mask;
    h0 = (h0 & mask) | g0; h1 = (h1 & mask) | g1; h2 = (h2 & mask) | g2;
    h3 = (h3 & mask) | g3; h4 = (h4 & mask) | g4;
    h0 = h0 | (h1 << 26); h1 = (h1 >> 6) | (h2 << 20);
    h2 = (h2 >> 12) | (h3 << 14); h3 = (h3 >> 18) | (h4 << 8);
    f = (unsigned long long)h0 + p->pad[0]; h0 = (unsigned int)f;
    f = (unsigned long long)h1 + p->pad[1] + (f >> 32); h1 = (unsigned int)f;
    f = (unsigned long long)h2 + p->pad[2] + (f >> 32); h2 = (unsigned int)f;
    f = (unsigned long long)h3 + p->pad[3] + (f >> 32); h3 = (unsigned int)f;
    nsoar_ch_st32(mac + 0, h0); nsoar_ch_st32(mac + 4, h1);
    nsoar_ch_st32(mac + 8, h2); nsoar_ch_st32(mac + 12, h3);
}

static void nsoar_poly_update_pad(nsoar_poly* p, const unsigned char* m, size_t n, unsigned int hibit) {
    unsigned char blk[16];
    while (n >= 16) {
        nsoar_poly_blocks(p, m, 16, hibit);
        m += 16; n -= 16;
    }
    if (n > 0) {
        memset(blk, 0, 16);
        memcpy(blk, m, n);
        nsoar_poly_blocks(p, blk, 16, hibit);
    }
}

static int nsoar_apple_chacha(int enc, const unsigned char* key, int keylen,
                              const unsigned char* iv, int ivlen,
                              const unsigned char* aad, int aadlen,
                              const unsigned char* in, int n,
                              unsigned char* out, unsigned char* tag) {
    unsigned char polykey[64], mac[16];
    unsigned char lenblk[16];
    unsigned char pad[16];
    nsoar_poly p;
    size_t i;
    if (keylen != 32 || ivlen != 12) return 0;
    {
        unsigned char zero[64];
        memset(zero, 0, sizeof(zero));
        nsoar_ch_xor(key, iv, 0, zero, 64, polykey);
    }
    if (enc) {
        nsoar_ch_xor(key, iv, 1, in, (size_t)n, out);
    }
    nsoar_poly_init(&p, polykey);
    if (aadlen > 0) nsoar_poly_update_pad(&p, aad, (size_t)aadlen, 1U << 24);
    if (n > 0) nsoar_poly_update_pad(&p, enc ? out : in, (size_t)n, 1U << 24);
    memset(lenblk, 0, 16);
    /* RFC 8439：长度块是 AAD/密文的**字节数**（小端 64 位），不是位数。 */
    for (i = 0; i < 8; i++) lenblk[i] = (unsigned char)(((unsigned long long)aadlen) >> (i * 8));
    for (i = 0; i < 8; i++) lenblk[8 + i] = (unsigned char)(((unsigned long long)n) >> (i * 8));
    /* 长度块按 16 字节完整块 + hibit 计入 */
    nsoar_poly_blocks(&p, lenblk, 16, 1U << 24);
    nsoar_poly_finish(&p, mac);
    if (enc) {
        memcpy(tag, mac, 16);
    } else {
        unsigned char diff = 0;
        for (i = 0; i < 16; i++) diff |= (unsigned char)(mac[i] ^ tag[i]);
        if (diff != 0) return 0;
        nsoar_ch_xor(key, iv, 1, in, (size_t)n, out);
    }
    (void)pad;
    return 1;
}
#endif /* __APPLE__ */
