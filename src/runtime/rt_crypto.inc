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
    int len = 0, total = 0;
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
        if (aadlen > 0 && !e_enc_upd(ctx, NULL, &len, aad, aadlen)) goto fail;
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
    if (aadlen > 0 && !e_dec_upd(ctx, NULL, &len, aad, aadlen)) goto fail;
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
#else
    return nsoar_evp_load();
#endif
}

static int nsoar_aead_run(int kind, int enc, const unsigned char* key, int keylen,
                             const unsigned char* iv, int ivlen,
                             const unsigned char* aad, int aadlen,
                             const unsigned char* in, int n,
                             unsigned char* out, unsigned char* tag) {
#ifdef _WIN32
    return nsoar_aead_win(kind, enc, key, keylen, iv, ivlen, aad, aadlen, in, n, out, tag);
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

/* ChaCha20-Poly1305（同为平台后端；key 必须 32 字节）。 */
int nsoar_chacha20_poly1305_available(void);
int nsoar_chacha20_poly1305_available(void) {
    return nsoar_aes_gcm_available();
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
