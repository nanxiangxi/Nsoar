/* ============================================================================
 * TLS 客户端运行时（平台原生）
 *
 * Windows：SChannel（secur32 + crypt32，系统自带）
 * POSIX  ：dlopen 动态加载 libssl/libcrypto（不依赖编译期开发包头文件）
 *
 * 句柄生命周期与 net 一致：magic 校验、closed、Close 幂等。
 * connect/read/write 是挂起点：任务上下文卸载到 I/O 线程池；无栈后端
 * 用堆上 job/args 挂起并在恢复时重入（与 net / os.Process 同型）。
 * printf 错误只写入句柄的 last_error，不打印。
 * ========================================================================== */

#ifdef _WIN32
#define SECURITY_WIN32
#include <security.h>
#include <schannel.h>
#include <wincrypt.h>
#include <wchar.h>
#else
#include <dlfcn.h>
#if defined(__APPLE__)
#include <Security/SecureTransport.h>
#include <Security/Security.h>
#endif
#endif

#define NSOAR_TLS_MAGIC 0x4E53544C53ULL /* "NSTLS" */

typedef struct NsoarTls {
    unsigned long long magic;
    volatile long long closed;
    volatile long long refcount;
    char err[256];
    long long read_timeout_ms;
    volatile int last_timed_out;
    int server_conn; /* 1 = 由 listener accept 出来的服务端连接 */
#ifdef _WIN32
    SOCKET sock;
    CredHandle cred;
    CtxtHandle ctx;
    int cred_ok;
    int ctx_ok;
    SecPkgContext_StreamSizes sizes;
    char* enc; /* 加密记录缓冲 */
    long long enc_len;
    long long enc_cap;
    char* dec; /* 解密后待读数据 */
    long long dec_len;
    long long dec_pos;
#else
    int sock;
    void* ssl;
    void* ctx;
    int owns_ctx; /* connect 自建 ctx；accept 借用 listener 的 */
#endif
} NsoarTls;

static char g_tls_last_error[256];

static void nsoar_tls_set_global_error(const char* msg) {
    if (!msg) msg = "";
    snprintf(g_tls_last_error, sizeof(g_tls_last_error), "%s", msg);
}

static NsoarTls* nsoar_tls_of(long long h) {
    NsoarTls* t = (NsoarTls*)(intptr_t)h;
    if (!t || t->magic != NSOAR_TLS_MAGIC) return NULL;
    return t;
}

static void nsoar_tls_set_error(NsoarTls* t, const char* msg) {
    if (!t) {
        nsoar_tls_set_global_error(msg);
        return;
    }
    snprintf(t->err, sizeof(t->err), "%s", msg ? msg : "");
}

/* 阻塞写满 */
#ifdef _WIN32
static int tls_send_all(SOCKET fd, const char* data, long long len) {
    long long off = 0;
    while (off < len) {
        int n = send(fd, data + off, (int)(len - off), 0);
        if (n <= 0) return -1;
        off += n;
    }
    return 0;
}
#else
static int tls_send_all(int fd, const char* data, long long len) {
    long long off = 0;
    while (off < len) {
        ssize_t n = send(fd, data + off, (size_t)(len - off), 0);
        if (n <= 0) return -1;
        off += n;
    }
    return 0;
}
#endif

/* ---- TCP 连接（平台无关部分） ---- */
typedef struct {
    const char* host;
    long long port;
    long long verify;
    long long out; /* NsoarTls* */
} NsoarTlsConnectArgs;

#ifdef _WIN32

static int tls_tcp_connect(const char* host, long long port, SOCKET* out_fd) {
    nsoar_net_ensure();
    char portstr[16];
    snprintf(portstr, sizeof(portstr), "%lld", port);
    struct addrinfo hints;
    memset(&hints, 0, sizeof(hints));
    hints.ai_family = AF_UNSPEC;
    hints.ai_socktype = SOCK_STREAM;
    struct addrinfo* res = NULL;
    if (getaddrinfo(host, portstr, &hints, &res) != 0 || !res) return -1;
    int ok = -1;
    for (struct addrinfo* it = res; it; it = it->ai_next) {
        SOCKET fd = socket(it->ai_family, it->ai_socktype, it->ai_protocol);
        if (fd == INVALID_SOCKET) continue;
        if (connect(fd, it->ai_addr, (int)it->ai_addrlen) == 0) {
            *out_fd = fd;
            ok = 0;
            break;
        }
        closesocket(fd);
    }
    freeaddrinfo(res);
    return ok;
}

/* 主机名与证书 SAN/CN 匹配（verify=1 时调用）。 */
static int tls_win_verify_cert(PCCERT_CONTEXT cert, const char* host, char* err, size_t errcap) {
    CERT_CHAIN_PARA cp;
    memset(&cp, 0, sizeof(cp));
    cp.cbSize = sizeof(cp);
    /* 允许 AIA 拉取中间证书；吊销检查交给系统默认（不主动在线查询）。 */
    DWORD flags = 0;
    PCCERT_CHAIN_CONTEXT chain = NULL;
    if (!CertGetCertificateChain(NULL, cert, NULL, NULL, &cp, flags, NULL, &chain) || !chain) {
        snprintf(err, errcap, "证书链构建失败");
        return -1;
    }
    wchar_t whost[256];
    MultiByteToWideChar(CP_UTF8, 0, host, -1, whost, 256);
    SSL_EXTRA_CERT_CHAIN_POLICY_PARA extra;
    memset(&extra, 0, sizeof(extra));
    extra.cbSize = sizeof(extra);
    extra.dwAuthType = AUTHTYPE_SERVER;
    extra.pwszServerName = whost;
    CERT_CHAIN_POLICY_PARA pp;
    memset(&pp, 0, sizeof(pp));
    pp.cbSize = sizeof(pp);
    pp.pvExtraPolicyPara = &extra;
    CERT_CHAIN_POLICY_STATUS ps;
    memset(&ps, 0, sizeof(ps));
    ps.cbSize = sizeof(ps);
    BOOL ok = CertVerifyCertificateChainPolicy(CERT_CHAIN_POLICY_SSL, chain, &pp, &ps);
    CertFreeCertificateChain(chain);
    if (!ok || ps.dwError != 0) {
        snprintf(err, errcap, "证书验证失败: 0x%lx", (unsigned long)ps.dwError);
        return -1;
    }
    return 0;
}

static int tls_win_handshake(NsoarTls* t, const char* host, long long verify) {
    SCHANNEL_CRED sc;
    memset(&sc, 0, sizeof(sc));
    sc.dwVersion = SCHANNEL_CRED_VERSION;
    /* 始终由应用做证书验证：SChannel 自动验证会触发链缓存/吊销查询，
     * 离线环境可能长时间阻塞 I/O worker。这里统一手动验证。 */
    sc.dwFlags = SCH_CRED_MANUAL_CRED_VALIDATION | SCH_CRED_NO_SERVERNAME_CHECK;
    TimeStamp ts;
    SECURITY_STATUS ss = AcquireCredentialsHandleA(NULL, (SEC_CHAR*)UNISP_NAME_A,
        SECPKG_CRED_OUTBOUND, NULL, &sc, NULL, NULL, &t->cred, &ts);
    if (ss != SEC_E_OK) {
        snprintf(t->err, sizeof(t->err), "AcquireCredentialsHandle 失败: 0x%lx", (unsigned long)ss);
        return -1;
    }
    t->cred_ok = 1;

    DWORD req = ISC_REQ_SEQUENCE_DETECT | ISC_REQ_REPLAY_DETECT |
                ISC_REQ_CONFIDENTIALITY | ISC_REQ_EXTENDED_ERROR |
                ISC_REQ_ALLOCATE_MEMORY | ISC_REQ_STREAM;
    req |= ISC_REQ_MANUAL_CRED_VALIDATION;

    char* enc = (char*)malloc(32768);
    if (!enc) return -1;
    long long enc_len = 0;
    SecBuffer inb[2];
    SecBufferDesc indesc;
    SecBuffer outb;
    SecBufferDesc outdesc;
    int first = 1;
    for (;;) {
        memset(inb, 0, sizeof(inb));
        inb[0].BufferType = SECBUFFER_TOKEN;
        inb[0].pvBuffer = enc_len > 0 ? enc : NULL;
        inb[0].cbBuffer = (unsigned long)enc_len;
        inb[1].BufferType = SECBUFFER_EMPTY;
        indesc.ulVersion = SECBUFFER_VERSION;
        indesc.cBuffers = 2;
        indesc.pBuffers = inb;
        memset(&outb, 0, sizeof(outb));
        outdesc.ulVersion = SECBUFFER_VERSION;
        outdesc.cBuffers = 1;
        outdesc.pBuffers = &outb;
        DWORD outflags = 0;
        ss = InitializeSecurityContextA(&t->cred, first ? NULL : &t->ctx, (SEC_CHAR*)host,
            req, 0, SECURITY_NATIVE_DREP, first ? NULL : &indesc, 0, &t->ctx,
            &outdesc, &outflags, &ts);
        if (outb.cbBuffer && outb.pvBuffer) {
            if (tls_send_all(t->sock, (const char*)outb.pvBuffer, (long long)outb.cbBuffer) != 0) {
                FreeContextBuffer(outb.pvBuffer);
                free(enc);
                snprintf(t->err, sizeof(t->err), "TLS 握手发送失败");
                return -1;
            }
            FreeContextBuffer(outb.pvBuffer);
        }
        long long extra = 0;
        if (!first && inb[1].BufferType == SECBUFFER_EXTRA && inb[1].cbBuffer > 0)
            extra = (long long)inb[1].cbBuffer;
        first = 0;
        if (ss == SEC_E_OK) {
            t->ctx_ok = 1;
            if (extra > 0 && extra <= enc_len) {
                memmove(enc, enc + enc_len - extra, (size_t)extra);
                enc_len = extra;
            } else {
                enc_len = 0;
            }
            break;
        }
        if (ss == SEC_E_INCOMPLETE_MESSAGE) {
            if (enc_len >= 32768) {
                free(enc);
                snprintf(t->err, sizeof(t->err), "TLS 握手记录过大");
                return -1;
            }
            int n = recv(t->sock, enc + enc_len, (int)(32768 - enc_len), 0);
            if (n <= 0) {
                free(enc);
                snprintf(t->err, sizeof(t->err), "TLS 握手连接中断");
                return -1;
            }
            enc_len += n;
            continue;
        }
        if (ss == SEC_I_CONTINUE_NEEDED || ss == SEC_I_INCOMPLETE_CREDENTIALS) {
            if (extra > 0 && extra <= enc_len) {
                memmove(enc, enc + enc_len - extra, (size_t)extra);
                enc_len = extra;
            } else {
                enc_len = 0;
            }
            if (enc_len == 0) {
                int n = recv(t->sock, enc, 32768, 0);
                if (n <= 0) {
                    free(enc);
                    snprintf(t->err, sizeof(t->err), "TLS 握手连接中断");
                    return -1;
                }
                enc_len = n;
            }
            continue;
        }
        free(enc);
        snprintf(t->err, sizeof(t->err), "TLS 握手失败: 0x%lx", (unsigned long)ss);
        return -1;
    }

    /* 握手完成：若缓冲里还有应用数据（SECBUFFER_EXTRA），后续 Decrypt 处理 */
    QueryContextAttributes(&t->ctx, SECPKG_ATTR_STREAM_SIZES, &t->sizes);

    if (verify) {
        PCCERT_CONTEXT cert = NULL;
        if (QueryContextAttributes(&t->ctx, SECPKG_ATTR_REMOTE_CERT_CONTEXT, &cert) != SEC_E_OK || !cert) {
            free(enc);
            snprintf(t->err, sizeof(t->err), "无法获取服务器证书");
            return -1;
        }
        int vrc = tls_win_verify_cert(cert, host, t->err, sizeof(t->err));
        CertFreeCertificateContext(cert);
        if (vrc != 0) {
            free(enc);
            return -1;
        }
    }

    t->enc = enc;
    t->enc_len = enc_len;
    t->enc_cap = 32768;
    t->dec = (char*)malloc(32768);
    t->dec_len = 0;
    t->dec_pos = 0;
    return 0;
}

/* 从 SChannel 流读取解密数据到 t->dec；返回 >0 字节数，0 = EOF，-1 错误 */
static long long tls_win_fill(NsoarTls* t) {
    while (t->dec_pos >= t->dec_len) {
        if (t->enc_len == 0) {
            int n = recv(t->sock, t->enc, (int)t->enc_cap, 0);
            if (n == 0) return 0;
            if (n < 0) {
                snprintf(t->err, sizeof(t->err), "TLS 读取失败");
                return -1;
            }
            t->enc_len = n;
        }
        SecBuffer bufs[4];
        memset(bufs, 0, sizeof(bufs));
        bufs[0].BufferType = SECBUFFER_DATA;
        bufs[0].pvBuffer = t->enc;
        bufs[0].cbBuffer = (unsigned long)t->enc_len;
        bufs[1].BufferType = SECBUFFER_EMPTY;
        bufs[2].BufferType = SECBUFFER_EMPTY;
        bufs[3].BufferType = SECBUFFER_EMPTY;
        SecBufferDesc desc;
        desc.ulVersion = SECBUFFER_VERSION;
        desc.cBuffers = 4;
        desc.pBuffers = bufs;
        SECURITY_STATUS ss = DecryptMessage(&t->ctx, &desc, 0, NULL);
        if (ss == SEC_E_INCOMPLETE_MESSAGE) {
            if (t->enc_len >= t->enc_cap) {
                snprintf(t->err, sizeof(t->err), "TLS 记录过大");
                return -1;
            }
            int n = recv(t->sock, t->enc + t->enc_len, (int)(t->enc_cap - t->enc_len), 0);
            if (n == 0) return 0;
            if (n < 0) {
                snprintf(t->err, sizeof(t->err), "TLS 读取失败");
                return -1;
            }
            t->enc_len += n;
            continue;
        }
        if (ss == SEC_I_CONTEXT_EXPIRED) return 0;
        if (ss != SEC_E_OK) {
            snprintf(t->err, sizeof(t->err), "TLS 解密失败: 0x%lx", (unsigned long)ss);
            return -1;
        }
        /* 数据缓冲 */
        long long dlen = 0;
        const char* dptr = NULL;
        char* extra = NULL;
        long long extra_len = 0;
        for (int i = 0; i < 4; i++) {
            if (bufs[i].BufferType == SECBUFFER_DATA && bufs[i].cbBuffer > 0) {
                dptr = (const char*)bufs[i].pvBuffer;
                dlen = (long long)bufs[i].cbBuffer;
            } else if (bufs[i].BufferType == SECBUFFER_EXTRA && bufs[i].cbBuffer > 0) {
                extra = (char*)bufs[i].pvBuffer;
                extra_len = (long long)bufs[i].cbBuffer;
            }
        }
        if (dlen > 0) {
            if (dlen > 32768) dlen = 32768;
            memcpy(t->dec, dptr, (size_t)dlen);
            t->dec_len = dlen;
            t->dec_pos = 0;
        }
        if (extra && extra_len > 0) {
            memmove(t->enc, extra, (size_t)extra_len);
            t->enc_len = extra_len;
        } else {
            t->enc_len = 0;
        }
        if (t->dec_len > 0) break;
    }
    return t->dec_len - t->dec_pos;
}

static long long tls_win_write(NsoarTls* t, const char* data, long long len) {
    long long total = 0;
    long long chunk = (long long)t->sizes.cbMaximumMessage;
    if (chunk <= 0) chunk = 4096;
    while (total < len) {
        long long n = len - total;
        if (n > chunk) n = chunk;
        long long need = (long long)t->sizes.cbHeader + n + (long long)t->sizes.cbTrailer;
        char* buf = (char*)malloc((size_t)need);
        if (!buf) return total > 0 ? total : -1;
        SecBuffer bufs[3];
        memset(bufs, 0, sizeof(bufs));
        bufs[0].BufferType = SECBUFFER_STREAM_HEADER;
        bufs[0].pvBuffer = buf;
        bufs[0].cbBuffer = t->sizes.cbHeader;
        bufs[1].BufferType = SECBUFFER_DATA;
        bufs[1].pvBuffer = buf + t->sizes.cbHeader;
        bufs[1].cbBuffer = (unsigned long)n;
        memcpy(bufs[1].pvBuffer, data + total, (size_t)n);
        bufs[2].BufferType = SECBUFFER_STREAM_TRAILER;
        bufs[2].pvBuffer = buf + t->sizes.cbHeader + n;
        bufs[2].cbBuffer = t->sizes.cbTrailer;
        SecBufferDesc desc;
        desc.ulVersion = SECBUFFER_VERSION;
        desc.cBuffers = 3;
        desc.pBuffers = bufs;
        SECURITY_STATUS ss = EncryptMessage(&t->ctx, 0, &desc, 0);
        if (ss != SEC_E_OK) {
            free(buf);
            snprintf(t->err, sizeof(t->err), "TLS 加密失败: 0x%lx", (unsigned long)ss);
            return total > 0 ? total : -1;
        }
        long long sendlen = (long long)bufs[0].cbBuffer + bufs[1].cbBuffer + bufs[2].cbBuffer;
        int rc = tls_send_all(t->sock, buf, sendlen);
        free(buf);
        if (rc != 0) {
            snprintf(t->err, sizeof(t->err), "TLS 写入失败");
            return total > 0 ? total : -1;
        }
        total += n;
    }
    return total;
}

#elif !defined(__APPLE__) /* POSIX：dlopen OpenSSL */

typedef void* (*fn_tls_method)(void);
typedef void* (*fn_ctx_new)(const void*);
typedef void (*fn_ctx_free)(void*);
typedef void (*fn_ctx_verify)(void*, int, void*);
typedef int (*fn_ctx_default_paths)(void*);
typedef void* (*fn_ssl_new)(void*);
typedef void (*fn_ssl_free)(void*);
typedef int (*fn_ssl_set_fd)(void*, int);
typedef long (*fn_ssl_ctrl)(void*, int, long, void*);
typedef int (*fn_ssl_set1_host)(void*, const char*);
typedef int (*fn_ssl_connect)(void*);
typedef int (*fn_ssl_accept)(void*);
typedef int (*fn_ctx_use_cert)(void*, const char*);
typedef int (*fn_ctx_use_key)(void*, const char*, int);
typedef int (*fn_ssl_read)(void*, void*, int);
typedef int (*fn_ssl_write)(void*, const void*, int);
typedef int (*fn_ssl_shutdown)(void*);
typedef int (*fn_ssl_get_error)(const void*, int);
typedef unsigned long (*fn_err_get_error)(void);
typedef void (*fn_err_string)(unsigned long, char*, size_t);

typedef struct {
    void* libssl;
    void* libcrypto;
    fn_tls_method TLS_client_method;
    fn_tls_method TLS_server_method;
    fn_ctx_new SSL_CTX_new;
    fn_ctx_free SSL_CTX_free;
    fn_ctx_verify SSL_CTX_set_verify;
    fn_ctx_default_paths SSL_CTX_set_default_verify_paths;
    fn_ssl_new SSL_new;
    fn_ssl_free SSL_free;
    fn_ssl_set_fd SSL_set_fd;
    fn_ssl_ctrl SSL_ctrl;
    fn_ssl_set1_host SSL_set1_host;
    fn_ssl_connect SSL_connect;
    fn_ssl_accept SSL_accept;
    fn_ctx_use_cert SSL_CTX_use_certificate_chain_file;
    fn_ctx_use_key SSL_CTX_use_PrivateKey_file;
    fn_ssl_read SSL_read;
    fn_ssl_write SSL_write;
    fn_ssl_shutdown SSL_shutdown;
    fn_ssl_get_error SSL_get_error;
    fn_err_get_error ERR_get_error;
    fn_err_string ERR_error_string_n;
    int ready;
    int tried;
} NsoarTlsOpenSSL;

static NsoarTlsOpenSSL g_ossl;
static void* g_ossl_handle_ssl;
static void* g_ossl_handle_crypto;

#define SSL_CTRL_SET_TLSEXT_HOSTNAME 55
#define TLSEXT_NAMETYPE_host_name 0

static void tls_posix_do_load(void) {
    const char* ssl_names[] = {"libssl.so.3", "libssl.so.1.1", "libssl.so", "libssl.dylib", NULL};
    const char* crypto_names[] = {"libcrypto.so.3", "libcrypto.so.1.1", "libcrypto.so", "libcrypto.dylib", NULL};
    for (int i = 0; ssl_names[i] && !g_ossl_handle_ssl; i++)
        g_ossl_handle_ssl = dlopen(ssl_names[i], RTLD_NOW | RTLD_LOCAL);
    for (int i = 0; crypto_names[i] && !g_ossl_handle_crypto; i++)
        g_ossl_handle_crypto = dlopen(crypto_names[i], RTLD_NOW | RTLD_LOCAL);
    if (!g_ossl_handle_ssl || !g_ossl_handle_crypto) return;
#define TLS_SYM(field, name) g_ossl.field = (void*)dlsym(g_ossl_handle_ssl, name)
    TLS_SYM(TLS_client_method, "TLS_client_method");
    TLS_SYM(TLS_server_method, "TLS_server_method");
    TLS_SYM(SSL_accept, "SSL_accept");
    TLS_SYM(SSL_CTX_use_certificate_chain_file, "SSL_CTX_use_certificate_chain_file");
    TLS_SYM(SSL_CTX_use_PrivateKey_file, "SSL_CTX_use_PrivateKey_file");
    TLS_SYM(SSL_CTX_new, "SSL_CTX_new");
    TLS_SYM(SSL_CTX_free, "SSL_CTX_free");
    TLS_SYM(SSL_CTX_set_verify, "SSL_CTX_set_verify");
    TLS_SYM(SSL_CTX_set_default_verify_paths, "SSL_CTX_set_default_verify_paths");
    TLS_SYM(SSL_new, "SSL_new");
    TLS_SYM(SSL_free, "SSL_free");
    TLS_SYM(SSL_set_fd, "SSL_set_fd");
    TLS_SYM(SSL_ctrl, "SSL_ctrl");
    TLS_SYM(SSL_connect, "SSL_connect");
    TLS_SYM(SSL_read, "SSL_read");
    TLS_SYM(SSL_write, "SSL_write");
    TLS_SYM(SSL_shutdown, "SSL_shutdown");
    TLS_SYM(SSL_get_error, "SSL_get_error");
#undef TLS_SYM
    g_ossl.SSL_set1_host = (void*)dlsym(g_ossl_handle_ssl, "SSL_set1_host");
    g_ossl.ERR_get_error = (void*)dlsym(g_ossl_handle_crypto, "ERR_get_error");
    g_ossl.ERR_error_string_n = (void*)dlsym(g_ossl_handle_crypto, "ERR_error_string_n");
    if (!g_ossl.TLS_client_method || !g_ossl.SSL_CTX_new || !g_ossl.SSL_new ||
        !g_ossl.SSL_set_fd || !g_ossl.SSL_connect || !g_ossl.SSL_read ||
        !g_ossl.SSL_write || !g_ossl.SSL_free || !g_ossl.SSL_CTX_free) {
        return;
    }
    g_ossl.ready = 1;
}

/* pthread_once：并发首次 TLS 连接（I/O 池多线程各自 Connect）时，
 * 旧实现用裸 `tried` 标志，后到线程看到 tried 但 ready 尚未置位 →
 * 误报"无法加载 libssl"，连接直接失败（WSL 并发压测 75% 失败）。 */
static int tls_posix_load(void) {
    static pthread_once_t once = PTHREAD_ONCE_INIT;
    pthread_once(&once, tls_posix_do_load);
    return g_ossl.ready;
}

static void tls_posix_err(NsoarTls* t, const char* prefix) {
    char detail[200] = "";
    if (g_ossl.ERR_error_string_n && g_ossl.ERR_get_error) {
        unsigned long e = g_ossl.ERR_get_error();
        if (e) g_ossl.ERR_error_string_n(e, detail, sizeof(detail));
    }
    if (detail[0]) snprintf(t->err, sizeof(t->err), "%s: %s", prefix, detail);
    else snprintf(t->err, sizeof(t->err), "%s", prefix);
}

static int tls_tcp_connect(const char* host, long long port, int* out_fd) {
    char portstr[16];
    snprintf(portstr, sizeof(portstr), "%lld", port);
    struct addrinfo hints;
    memset(&hints, 0, sizeof(hints));
    hints.ai_family = AF_UNSPEC;
    hints.ai_socktype = SOCK_STREAM;
    struct addrinfo* res = NULL;
    if (getaddrinfo(host, portstr, &hints, &res) != 0 || !res) return -1;
    int ok = -1;
    for (struct addrinfo* it = res; it; it = it->ai_next) {
        int fd = socket(it->ai_family, it->ai_socktype, it->ai_protocol);
        if (fd < 0) continue;
        if (connect(fd, it->ai_addr, (int)it->ai_addrlen) == 0) {
            *out_fd = fd;
            ok = 0;
            break;
        }
        close(fd);
    }
    freeaddrinfo(res);
    return ok;
}

static int tls_posix_handshake(NsoarTls* t, const char* host, long long verify) {
    if (!tls_posix_load()) {
        snprintf(t->err, sizeof(t->err), "无法加载 libssl（缺少 OpenSSL 运行库）");
        return -1;
    }
    t->ctx = g_ossl.SSL_CTX_new(g_ossl.TLS_client_method());
    if (!t->ctx) {
        tls_posix_err(t, "SSL_CTX_new 失败");
        return -1;
    }
    if (g_ossl.SSL_CTX_set_default_verify_paths) g_ossl.SSL_CTX_set_default_verify_paths(t->ctx);
    if (g_ossl.SSL_CTX_set_verify) g_ossl.SSL_CTX_set_verify(t->ctx, verify ? 1 : 0, NULL);
    t->ssl = g_ossl.SSL_new(t->ctx);
    if (!t->ssl) {
        tls_posix_err(t, "SSL_new 失败");
        return -1;
    }
    g_ossl.SSL_set_fd(t->ssl, t->sock);
    if (g_ossl.SSL_ctrl) {
        void* h = (void*)host;
        g_ossl.SSL_ctrl(t->ssl, SSL_CTRL_SET_TLSEXT_HOSTNAME, TLSEXT_NAMETYPE_host_name, h);
    }
    if (verify && g_ossl.SSL_set1_host) g_ossl.SSL_set1_host(t->ssl, host);
    if (g_ossl.SSL_connect(t->ssl) <= 0) {
        tls_posix_err(t, "TLS 握手失败");
        return -1;
    }
    return 0;
}

#endif

#if defined(__APPLE__)
/* ============================================================================
 * macOS：SecureTransport（Security.framework）后端。
 * 无 libssl/libcrypto dlopen —— Apple 的 LibreSSL 会直接 abort。
 * 密钥/证书用 SecItemImport 导入内存，私钥 + 证书经 SecIdentityCreate
 * （Security.framework 的私有符号，dlsym 解析）组装成 SecIdentity。
 * ========================================================================== */
static OSStatus tls_apple_read_cb(SSLConnectionRef conn, void* data, size_t* len) {
    int fd = (int)(intptr_t)conn;
    ssize_t n = recv(fd, data, *len, 0);
    if (n > 0) { *len = (size_t)n; return noErr; }
    *len = 0;
    if (n == 0) return errSSLClosedGraceful;
    if (errno == EAGAIN || errno == EWOULDBLOCK) return errSSLWouldBlock;
    return errSSLClosedAbort;
}

static OSStatus tls_apple_write_cb(SSLConnectionRef conn, const void* data, size_t* len) {
    int fd = (int)(intptr_t)conn;
    ssize_t n = send(fd, data, *len, 0);
    if (n >= 0) {
        *len = (size_t)n;
        return n == 0 ? errSSLWouldBlock : noErr;
    }
    *len = 0;
    if (errno == EAGAIN || errno == EWOULDBLOCK) return errSSLWouldBlock;
    return errSSLClosedAbort;
}

static void tls_posix_err(NsoarTls* t, const char* prefix) {
    snprintf(t->err, sizeof(t->err), "%s", prefix ? prefix : "");
}

static int tls_posix_load(void) { return 1; }

static int tls_tcp_connect(const char* host, long long port, int* out_fd) {
    char portstr[16];
    struct addrinfo hints;
    struct addrinfo* res = NULL;
    int ok = -1;
    snprintf(portstr, sizeof(portstr), "%lld", port);
    memset(&hints, 0, sizeof(hints));
    hints.ai_family = AF_UNSPEC;
    hints.ai_socktype = SOCK_STREAM;
    if (getaddrinfo(host, portstr, &hints, &res) != 0 || !res) return -1;
    for (struct addrinfo* it = res; it; it = it->ai_next) {
        int fd = socket(it->ai_family, it->ai_socktype, it->ai_protocol);
        if (fd < 0) continue;
        if (connect(fd, it->ai_addr, (int)it->ai_addrlen) == 0) {
            *out_fd = fd;
            ok = 0;
            break;
        }
        close(fd);
    }
    freeaddrinfo(res);
    return ok;
}

static int tls_apple_handshake_loop(SSLContextRef ctx) {
    OSStatus st;
    int guard = 0;
    for (;;) {
        st = SSLHandshake(ctx);
        if (st == errSSLWouldBlock && guard++ < 100000) continue;
        break;
    }
    return (int)st;
}

static int tls_posix_handshake(NsoarTls* t, const char* host, long long verify) {
    SSLContextRef ctx = SSLCreateContext(NULL, kSSLClientSide, kSSLStreamType);
    OSStatus st;
    if (!ctx) {
        snprintf(t->err, sizeof(t->err), "SSLCreateContext 失败");
        return -1;
    }
    SSLSetIOFuncs(ctx, tls_apple_read_cb, tls_apple_write_cb);
    SSLSetConnection(ctx, (SSLConnectionRef)(intptr_t)t->sock);
    if (host && *host) SSLSetPeerDomainName(ctx, host, strlen(host));
    if (!verify) SSLSetSessionOption(ctx, kSSLSessionOptionBreakOnServerAuth, true);
    st = SSLHandshake(ctx);
    if (!verify && st == errSSLServerAuthCompleted) {
        /* 用户显式要求不校验证书：跳过信任评估后继续握手。 */
        st = (OSStatus)tls_apple_handshake_loop(ctx);
    } else if (st == errSSLWouldBlock) {
        st = (OSStatus)tls_apple_handshake_loop(ctx);
    }
    if (st != noErr) {
        snprintf(t->err, sizeof(t->err), "TLS 握手失败 (%d)", (int)st);
        CFRelease(ctx);
        return -1;
    }
    t->ssl = ctx;
    return 0;
}

/* 读取 PEM 文件中的第一个安全对象并 retain。
 * 仅 macOS：SecItemImport 属于 iOS SDK 不提供的 API。 */
#if !defined(TARGET_OS_IPHONE) || !TARGET_OS_IPHONE
static CFTypeRef tls_apple_pem_item(const char* path) {
    FILE* f;
    long n;
    char* buf;
    CFDataRef data;
    CFArrayRef items = NULL;
    SecExternalFormat fmt = kSecFormatUnknown;
    SecExternalItemType it = kSecItemTypeUnknown;
    SecItemImportExportKeyParameters kp;
    CFTypeRef out = NULL;
    if (!path || !*path) return NULL;
    f = fopen(path, "rb");
    if (!f) return NULL;
    fseek(f, 0, SEEK_END);
    n = ftell(f);
    fseek(f, 0, SEEK_SET);
    if (n <= 0) { fclose(f); return NULL; }
    buf = (char*)malloc((size_t)n);
    if (!buf) { fclose(f); return NULL; }
    if (fread(buf, 1, (size_t)n, f) != (size_t)n) { free(buf); fclose(f); return NULL; }
    fclose(f);
    data = CFDataCreate(NULL, (const UInt8*)buf, (CFIndex)n);
    free(buf);
    if (!data) return NULL;
    memset(&kp, 0, sizeof(kp));
    kp.version = SEC_KEY_IMPORT_EXPORT_PARAMS_VERSION;
    if (SecItemImport(data, NULL, &fmt, &it, 0, &kp, NULL, &items) == noErr && items) {
        if (CFArrayGetCount(items) > 0) {
            out = CFArrayGetValueAtIndex(items, 0);
            CFRetain(out);
        }
        CFRelease(items);
    }
    CFRelease(data);
    return out;
}

static SecIdentityRef tls_apple_identity(SecCertificateRef cert, SecKeyRef key) {
    typedef SecIdentityRef (*fn_create)(CFAllocatorRef, SecCertificateRef, SecKeyRef);
    static fn_create create;
    if (!create) create = (fn_create)dlsym(RTLD_DEFAULT, "SecIdentityCreate");
    if (!create) return NULL;
    return create(NULL, cert, key);
}

#endif /* !iOS：SecItemImport / SecIdentityCreate 仅 macOS */

/* 返回 1 = 读到数据（*out 已设置），0 = EOF/超时/错误。 */
static int tls_apple_read(NsoarTls* t, long long max, char** out) {
    long long cap = max;
    char* buf;
    size_t got = 0;
    OSStatus st;
    if (cap <= 0) cap = 65536;
    if (cap > (1 << 20)) cap = 1 << 20;
    buf = (char*)malloc((size_t)cap);
    if (!buf) return 0;
    st = SSLRead(t->ssl, buf, (size_t)cap, &got);
    if (got > 0) {
        *out = nsoar_string_new(buf, (long long)got);
        free(buf);
        return 1;
    }
    free(buf);
    if (st == errSSLWouldBlock) {
        t->last_timed_out = 1;
        return 0;
    }
    if (st == errSSLClosedGraceful || st == errSSLClosedNoNotify) return 0;
    if (st != noErr) snprintf(t->err, sizeof(t->err), "TLS 读取失败 (%d)", (int)st);
    return 0;
}

static long long tls_apple_write(NsoarTls* t, const char* data, long long len) {
    long long total = 0;
    while (total < len) {
        size_t n = (size_t)(len - total);
        if (n > (1 << 20)) n = 1 << 20;
        size_t wrote = 0;
        OSStatus st = SSLWrite(t->ssl, data + total, n, &wrote);
        total += (long long)wrote;
        if (st == errSSLWouldBlock) continue;
        if (st != noErr) {
            snprintf(t->err, sizeof(t->err), "TLS 写入失败 (%d)", (int)st);
            return total > 0 ? total : -1;
        }
    }
    return total;
}

static void tls_apple_close(NsoarTls* t) {
    if (t->ssl) {
        SSLClose((SSLContextRef)t->ssl);
        CFRelease((SSLContextRef)t->ssl);
        t->ssl = NULL;
    }
    if (t->sock >= 0) {
        shutdown(t->sock, SHUT_RDWR);
        close(t->sock);
        t->sock = -1;
    }
}
#endif /* __APPLE__ */
/* ---- 连接作业（两平台共用外壳） ---- */
static void tls_free_handle(NsoarTls* t);
static NsoarTls* tls_connect_blocking(const char* host, long long port, long long verify) {
    NsoarTls* t = (NsoarTls*)calloc(1, sizeof(NsoarTls));
    if (!t) return NULL;
    t->magic = NSOAR_TLS_MAGIC;
    t->refcount = 1;
    t->server_conn = 0;
#ifdef _WIN32
    t->sock = INVALID_SOCKET;
#else
    t->sock = -1;
    t->owns_ctx = 1;
#endif
    if (!host || port <= 0 || port > 65535) {
        nsoar_tls_set_global_error("无效的 TLS 目标");
        tls_free_handle(t);
        return NULL;
    }
#ifdef _WIN32
    SOCKET fd = INVALID_SOCKET;
    if (tls_tcp_connect(host, port, &fd) != 0) {
        nsoar_tls_set_global_error("TCP 连接失败");
        tls_free_handle(t);
        return NULL;
    }
    t->sock = fd;
    if (tls_win_handshake(t, host, verify) != 0) {
        nsoar_tls_set_global_error(t->err);
        tls_free_handle(t);
        return NULL;
    }
#else
    int fd = -1;
    if (tls_tcp_connect(host, port, &fd) != 0) {
        nsoar_tls_set_error(t, "TCP 连接失败");
        return t;
    }
    t->sock = fd;
    if (tls_posix_handshake(t, host, verify) != 0) {
        nsoar_tls_set_global_error(t->err);
        tls_free_handle(t);
        return NULL;
    }
#endif
    return t;
}

static void tls_free_handle(NsoarTls* t) {
    if (!t) return;
#ifdef _WIN32
    if (t->ctx_ok) DeleteSecurityContext(&t->ctx);
    if (t->cred_ok) FreeCredentialsHandle(&t->cred);
    if (t->sock != INVALID_SOCKET) closesocket(t->sock);
    free(t->enc);
    free(t->dec);
#elif defined(__APPLE__)
    if (t->ssl) {
        SSLClose((SSLContextRef)t->ssl);
        CFRelease((SSLContextRef)t->ssl);
    }
    if (t->sock >= 0) close(t->sock);
#else
    if (t->ssl && g_ossl.SSL_free) g_ossl.SSL_free(t->ssl);
    if (t->ctx && g_ossl.SSL_CTX_free) g_ossl.SSL_CTX_free(t->ctx);
    if (t->sock >= 0) close(t->sock);
#endif
    t->magic = 0;
    free(t);
}

static void nsoar_tls_connect_job(void* p) {
    NsoarTlsConnectArgs* a = (NsoarTlsConnectArgs*)p;
    NsoarTls* t = tls_connect_blocking(a->host, a->port, a->verify);
    if (t && t->err[0]) nsoar_tls_set_global_error(t->err);
    a->out = (long long)(intptr_t)t;
}

long long nsoar_tls_connect(const char* host, long long port, long long verify) {
    NsoarTask* self = t_cur_task;
    if (self && self->stateless) {
        if (self->io_job) {
            NsoarTlsConnectArgs* a = (NsoarTlsConnectArgs*)self->io_arg;
            long long out = a->out;
            free(a);
            free(self->io_job);
            self->io_job = NULL;
            self->io_arg = NULL;
            return out;
        }
        NsoarTlsConnectArgs* a = (NsoarTlsConnectArgs*)calloc(1, sizeof(*a));
        NsoarIoJob* job = (NsoarIoJob*)calloc(1, sizeof(*job));
        if (!a || !job) nsoar_panic("tls.Connect: 参数分配失败");
        a->host = host;
        a->port = port;
        a->verify = verify;
        a->out = 0;
        job->fn = nsoar_tls_connect_job;
        job->arg = a;
        job->task = self;
        nsoar_io_offload_st(self, job, a);
        return 0; /* 挂起；恢复后重入取结果 */
    }
    NsoarTlsConnectArgs a;
    a.host = host;
    a.port = port;
    a.verify = verify;
    a.out = 0;
    nsoar_io_offload(nsoar_tls_connect_job, &a);
    return a.out;
}

/* ---- 读 ---- */
typedef struct {
    long long handle;
    long long max;
    char* out; /* nsoar_string_new 结果；NULL = EOF/错误 */
} NsoarTlsReadArgs;

static void nsoar_tls_read_job(void* p) {
    NsoarTlsReadArgs* a = (NsoarTlsReadArgs*)p;
    NsoarTls* t = nsoar_tls_of(a->handle);
    if (!t || t->closed) return;
    t->last_timed_out = 0;
#ifdef _WIN32
    int buffered = t->dec_pos < t->dec_len;
#else
    int buffered = 0;
#endif
    long long deadline_ms = 0;
    if (t->read_timeout_ms > 0) deadline_ms = nsoar_time_ms() + t->read_timeout_ms;
    if (!buffered && t->read_timeout_ms > 0) {
        int wr = nsoar_net_wait_readable(t->sock, t->read_timeout_ms);
        if (wr == 0) {
            t->last_timed_out = 1;
            return;
        }
        if (wr < 0) return;
    }
    long long cap = a->max;
    if (cap <= 0) cap = 65536;
    if (cap > (1 << 20)) cap = 1 << 20;
#ifdef _WIN32
    long long have = tls_win_fill(t);
    if (have <= 0) return;
    long long n = have < cap ? have : cap;
    a->out = nsoar_string_new(t->dec + t->dec_pos, n);
    t->dec_pos += n;
#elif defined(__APPLE__)
    {
        int saved_flags = -1;
        char* out = NULL;
        if (t->read_timeout_ms > 0) {
            saved_flags = fcntl(t->sock, F_GETFL, 0);
            if (saved_flags >= 0) fcntl(t->sock, F_SETFL, saved_flags | O_NONBLOCK);
        }
        if (tls_apple_read(t, cap, &out)) a->out = out;
        else if (out) a->out = out;
        if (saved_flags >= 0) fcntl(t->sock, F_SETFL, saved_flags);
    }
#else
    int saved_flags = -1;
    if (t->read_timeout_ms > 0) {
        saved_flags = fcntl(t->sock, F_GETFL, 0);
        if (saved_flags >= 0) fcntl(t->sock, F_SETFL, saved_flags | O_NONBLOCK);
    }
    char* buf = (char*)malloc((size_t)cap);
    if (!buf) {
        if (saved_flags >= 0) fcntl(t->sock, F_SETFL, saved_flags);
        return;
    }
    /* SSL_read 可能返回 WANT_READ（对端还没把完整 TLS 记录送达、或
     * 握手后的 session ticket 帧）。旧实现把它直接当超时返回空串，
     * 并发 keep-alive 下偶发"读超时"。这里在 deadline 内循环等待，
     * 只有真正到点才置 timed_out。 */
    for (;;) {
        int n = g_ossl.SSL_read(t->ssl, buf, (int)cap);
        if (saved_flags >= 0) fcntl(t->sock, F_SETFL, saved_flags);
        if (n > 0) {
            a->out = nsoar_string_new(buf, n);
            break;
        }
        int e = 0;
        if (g_ossl.SSL_get_error) e = g_ossl.SSL_get_error(t->ssl, n);
        if (e == 2 /* SSL_ERROR_WANT_READ */) {
            if (t->read_timeout_ms <= 0) break;
            long long rem = deadline_ms - nsoar_time_ms();
            if (rem <= 0) {
                t->last_timed_out = 1;
                break;
            }
            int wr = nsoar_net_wait_readable(t->sock, (int)rem);
            if (wr == 0) {
                t->last_timed_out = 1;
                break;
            }
            if (wr < 0) break;
            if (saved_flags >= 0) fcntl(t->sock, F_SETFL, saved_flags | O_NONBLOCK);
            continue;
        }
        if (e != 6 /* SSL_ERROR_ZERO_RETURN */ && e != 0) tls_posix_err(t, "TLS 读取失败");
        break;
    }
    if (saved_flags >= 0) fcntl(t->sock, F_SETFL, saved_flags);
    free(buf);
#endif
}

char* nsoar_tls_read(long long handle, long long max) {
    NsoarTls* t = nsoar_tls_of(handle);
    if (!t || t->closed) return nsoar_string_new("", 0);
    NsoarTask* self = t_cur_task;
    if (self && self->stateless) {
        if (self->io_job) {
            NsoarTlsReadArgs* a = (NsoarTlsReadArgs*)self->io_arg;
            char* out = a->out;
            free(a);
            free(self->io_job);
            self->io_job = NULL;
            self->io_arg = NULL;
            if (!out) return nsoar_string_new("", 0);
            return out;
        }
        NsoarTlsReadArgs* a = (NsoarTlsReadArgs*)calloc(1, sizeof(*a));
        NsoarIoJob* job = (NsoarIoJob*)calloc(1, sizeof(*job));
        if (!a || !job) nsoar_panic("tls.Read: 参数分配失败");
        a->handle = handle;
        a->max = max;
        job->fn = nsoar_tls_read_job;
        job->arg = a;
        job->task = self;
        nsoar_io_offload_st(self, job, a);
        return nsoar_string_new("", 0);
    }
    NsoarTlsReadArgs a;
    a.handle = handle;
    a.max = max;
    a.out = NULL;
    nsoar_io_offload(nsoar_tls_read_job, &a);
    if (!a.out) return nsoar_string_new("", 0);
    return a.out;
}

/* ---- 写 ---- */
typedef struct {
    long long handle;
    char* data;
    long long len;
    long long out;
} NsoarTlsWriteArgs;

static void nsoar_tls_write_job(void* p) {
    NsoarTlsWriteArgs* a = (NsoarTlsWriteArgs*)p;
    NsoarTls* t = nsoar_tls_of(a->handle);
    a->out = -1;
    if (!t || t->closed) return;
#ifdef _WIN32
    a->out = tls_win_write(t, a->data, a->len);
#elif defined(__APPLE__)
    a->out = tls_apple_write(t, a->data, a->len);
#else
    long long total = 0;
    while (total < a->len) {
        long long n = a->len - total;
        if (n > 1 << 20) n = 1 << 20;
        int w = g_ossl.SSL_write(t->ssl, a->data + total, (int)n);
        if (w <= 0) {
            tls_posix_err(t, "TLS 写入失败");
            break;
        }
        total += w;
    }
    if (total > 0 || a->len == 0) a->out = total;
#endif
}

long long nsoar_tls_write(long long handle, const char* data, long long len) {
    NsoarTls* t = nsoar_tls_of(handle);
    if (!t || t->closed || !data || len < 0) return -1;
    if (len == 0) return 0;
    NsoarTask* self = t_cur_task;
    if (self && self->stateless) {
        if (self->io_job) {
            NsoarTlsWriteArgs* a = (NsoarTlsWriteArgs*)self->io_arg;
            long long out = a->out;
            free(a->data);
            free(a);
            free(self->io_job);
            self->io_job = NULL;
            self->io_arg = NULL;
            return out;
        }
        NsoarTlsWriteArgs* a = (NsoarTlsWriteArgs*)calloc(1, sizeof(*a));
        NsoarIoJob* job = (NsoarIoJob*)calloc(1, sizeof(*job));
        char* copy = (char*)malloc((size_t)len);
        if (!a || !job || !copy) nsoar_panic("tls.Write: 参数分配失败");
        memcpy(copy, data, (size_t)len);
        a->handle = handle;
        a->data = copy;
        a->len = len;
        a->out = -1;
        job->fn = nsoar_tls_write_job;
        job->arg = a;
        job->task = self;
        nsoar_io_offload_st(self, job, a);
        return 0;
    }
    NsoarTlsWriteArgs a;
    a.handle = handle;
    a.data = (char*)data;
    a.len = len;
    a.out = -1;
    nsoar_io_offload(nsoar_tls_write_job, &a);
    return a.out;
}

/* 关闭：幂等；释放上下文与 socket（不改变引用计数） */
static void tls_teardown(NsoarTls* t) {
    if (!t || t->closed) return;
    t->closed = 1;
#ifdef _WIN32
    if (t->ctx_ok && !t->server_conn) {
        DWORD dw;
        SecBuffer outb;
        memset(&outb, 0, sizeof(outb));
        outb.BufferType = SECBUFFER_TOKEN;
        SecBufferDesc desc;
        desc.ulVersion = SECBUFFER_VERSION;
        desc.cBuffers = 1;
        desc.pBuffers = &outb;
        ApplyControlToken(&t->ctx, &desc);
        DWORD req = ISC_REQ_ALLOCATE_MEMORY | ISC_REQ_STREAM;
        DWORD flags = 0;
        TimeStamp ts;
        InitializeSecurityContextA(&t->cred, &t->ctx, NULL, req, 0, SECURITY_NATIVE_DREP,
            NULL, 0, &t->ctx, &desc, &flags, &ts);
        if (outb.pvBuffer) {
            int n = send(t->sock, (const char*)outb.pvBuffer, (int)outb.cbBuffer, 0);
            (void)n;
            FreeContextBuffer(outb.pvBuffer);
        }
    }
    if (t->ctx_ok) DeleteSecurityContext(&t->ctx);
    if (t->cred_ok) FreeCredentialsHandle(&t->cred);
    if (t->sock != INVALID_SOCKET) {
        shutdown(t->sock, SD_BOTH);
        closesocket(t->sock);
    }
#elif defined(__APPLE__)
    tls_apple_close(t);
#else
    if (t->ssl) {
        if (g_ossl.SSL_shutdown) g_ossl.SSL_shutdown(t->ssl);
        g_ossl.SSL_free(t->ssl);
        t->ssl = NULL;
    }
    if (t->ctx && t->owns_ctx) {
        g_ossl.SSL_CTX_free(t->ctx);
    }
    t->ctx = NULL;
    if (t->sock >= 0) {
        shutdown(t->sock, SHUT_RDWR);
        close(t->sock);
        t->sock = -1;
    }
#endif
}

void nsoar_tls_close(long long handle) {
    NsoarTls* t = nsoar_tls_of(handle);
    if (!t) return;
    tls_teardown(t);
}

/* 释放一份引用；最后一个引用负责 teardown + free（drop 用）。
 * 必须先减引用再决定是否 teardown：clone() 出的副本与原句柄共享同一个
 * NsoarTls；提前 teardown 会把仍存活的会话（TLS 握手状态/socket）销毁，
 * 典型表现是跨任务 clone 后 Read 直接返回空串。 */
void nsoar_tls_free(long long handle) {
    NsoarTls* t = nsoar_tls_of(handle);
    if (!t) return;
    long long rc = __atomic_sub_fetch(&t->refcount, 1, __ATOMIC_SEQ_CST);
    if (rc > 0) return; /* 仍有其他引用 */
    tls_teardown(t);
    t->magic = 0;
    free(t);
}

/* 引用计数 +1，返回同一句柄（0 = 无效） */
long long nsoar_tls_clone(long long handle) {
    NsoarTls* t = nsoar_tls_of(handle);
    if (!t || t->closed) return 0;
    __atomic_add_fetch(&t->refcount, 1, __ATOMIC_SEQ_CST);
    return handle;
}

/* 最近错误（句柄不存在时返回进程级最近错误） */
char* nsoar_tls_last_error(long long handle) {
    NsoarTls* t = nsoar_tls_of(handle);
    if (t && t->err[0]) return nsoar_string_new(t->err, (long long)strlen(t->err));
    return nsoar_string_new(g_tls_last_error, (long long)strlen(g_tls_last_error));
}

long long nsoar_tls_available(void) {
#ifdef _WIN32
    return 1;
#elif defined(__APPLE__)
    /* SecureTransport 是系统框架，无需加载运行时库。 */
    return 1;
#else
    return tls_posix_load();
#endif
}

/* 设置读超时（毫秒；0 = 不超时）。下次 Read 生效。 */
void nsoar_tls_set_read_timeout(long long handle, long long ms) {
    NsoarTls* t = nsoar_tls_of(handle);
    if (!t) return;
    t->read_timeout_ms = ms > 0 ? ms : 0;
}

/* 最近一次 Read 是否因超时返回。 */
long long nsoar_tls_timed_out(long long handle) {
    NsoarTls* t = nsoar_tls_of(handle);
    if (!t) return 0;
    return t->last_timed_out ? 1 : 0;
}
/* ============================================================================
 * TLS 服务端：TLSListener + Accept
 *
 * Windows：PKCS#12（.pfx）证书导入（PFXImportCertStore）+ SChannel 服务端握手
 * POSIX  ：OpenSSL（dlopen）PEM 证书 + 私钥（SSL_CTX_use_*_file）
 *
 * Listen/Accept 是挂起点：accept + 握手在 I/O 池执行；无栈后端用堆上
 * job/args 挂起并重入（与 connect 同型）。
 * ========================================================================== */

#define NSOAR_TLSL_MAGIC 0x4E53544C4CULL /* "NSTLL" */

typedef struct NsoarTlsListener {
    unsigned long long magic;
    volatile long long closed;
    char err[256];
    long long port;
#ifdef _WIN32
    SOCKET sock;
    CredHandle cred;
    int cred_ok;
    PCCERT_CONTEXT cert;
    HCERTSTORE store;
#else
    int sock;
    void* ctx;
#endif
} NsoarTlsListener;

static NsoarTlsListener* nsoar_tlsl_of(long long h) {
    NsoarTlsListener* l = (NsoarTlsListener*)(intptr_t)h;
    if (!l || l->magic != NSOAR_TLSL_MAGIC) return NULL;
    return l;
}

static int tls_listen_socket(long long port, long long* out_port
#ifdef _WIN32
    , SOCKET* out_fd
#else
    , int* out_fd
#endif
) {
    nsoar_net_ensure();
#ifdef _WIN32
    SOCKET fd = socket(AF_INET, SOCK_STREAM, 0);
    if (fd == INVALID_SOCKET) return -1;
#else
    int fd = socket(AF_INET, SOCK_STREAM, 0);
    if (fd < 0) return -1;
#endif
    int one = 1;
    setsockopt(fd, SOL_SOCKET, SO_REUSEADDR, (const char*)&one, sizeof(one));
    struct sockaddr_in addr;
    memset(&addr, 0, sizeof(addr));
    addr.sin_family = AF_INET;
    addr.sin_addr.s_addr = htonl(INADDR_ANY);
    addr.sin_port = htons((unsigned short)port);
    if (bind(fd, (struct sockaddr*)&addr, sizeof(addr)) != 0 || listen(fd, SOMAXCONN) != 0) {
#ifdef _WIN32
        closesocket(fd);
#else
        close(fd);
#endif
        return -1;
    }
    socklen_t len = sizeof(addr);
    if (getsockname(fd, (struct sockaddr*)&addr, &len) == 0) {
        *out_port = (long long)ntohs(addr.sin_port);
    } else {
        *out_port = port;
    }
    *out_fd = fd;
    return 0;
}

#ifdef _WIN32
static char* tls_read_file(const char* path, long long* out_len) {
    FILE* f = fopen(path, "rb");
    if (!f) return NULL;
    fseek(f, 0, SEEK_END);
    long long n = (long long)ftell(f);
    fseek(f, 0, SEEK_SET);
    if (n <= 0) { fclose(f); return NULL; }
    char* buf = (char*)malloc((size_t)n);
    if (!buf) { fclose(f); return NULL; }
    if (fread(buf, 1, (size_t)n, f) != (size_t)n) { free(buf); fclose(f); return NULL; }
    fclose(f);
    *out_len = n;
    return buf;
}

static int tls_win_listen(NsoarTlsListener* l, const char* pfxPath, const char* password) {
    long long n = 0;
    char* data = tls_read_file(pfxPath, &n);
    if (!data) {
        snprintf(l->err, sizeof(l->err), "无法读取 PFX 证书: %s", pfxPath ? pfxPath : "");
        return -1;
    }
    CRYPT_DATA_BLOB blob;
    blob.cbData = (DWORD)n;
    blob.pbData = (BYTE*)data;
    wchar_t wpass[256];
    if (password && *password) MultiByteToWideChar(CP_UTF8, 0, password, -1, wpass, 256);
    else wpass[0] = 0;
    l->store = PFXImportCertStore(&blob, wpass, CRYPT_USER_KEYSET);
    free(data);
    if (!l->store) {
        snprintf(l->err, sizeof(l->err), "PKCS#12 导入失败（密码错误或文件损坏）");
        return -1;
    }
    /* 取带私钥的第一张证书 */
    PCCERT_CONTEXT cert = NULL;
    for (;;) {
        cert = CertEnumCertificatesInStore(l->store, cert);
        if (!cert) break;
        DWORD sz = 0;
        if (CertGetCertificateContextProperty(cert, CERT_KEY_PROV_INFO_PROP_ID, NULL, &sz) ||
            CertGetCertificateContextProperty(cert, CERT_KEY_CONTEXT_PROP_ID, NULL, &sz)) {
            break;
        }
    }
    if (!cert) {
        snprintf(l->err, sizeof(l->err), "PKCS#12 中没有可用的证书/私钥");
        return -1;
    }
    l->cert = cert;
    SCHANNEL_CRED sc;
    memset(&sc, 0, sizeof(sc));
    sc.dwVersion = SCHANNEL_CRED_VERSION;
    sc.cCreds = 1;
    sc.paCred = &l->cert;
    /* 固定 TLS 1.2：SCHANNEL_CRED 下 TLS1.3 服务端需要新 API。 */
    sc.grbitEnabledProtocols = SP_PROT_TLS1_2_SERVER;
    TimeStamp ts;
    SECURITY_STATUS ss = AcquireCredentialsHandleA(NULL, (SEC_CHAR*)UNISP_NAME_A,
        SECPKG_CRED_INBOUND, NULL, &sc, NULL, NULL, &l->cred, &ts);
    if (ss != SEC_E_OK) {
        snprintf(l->err, sizeof(l->err), "AcquireCredentialsHandle(server) 失败: 0x%lx", (unsigned long)ss);
        return -1;
    }
    l->cred_ok = 1;
    return 0;
}

/* SChannel 服务端握手 */
static int tls_win_server_handshake(NsoarTls* t, NsoarTlsListener* l) {
    DWORD req = ASC_REQ_SEQUENCE_DETECT | ASC_REQ_REPLAY_DETECT |
                ASC_REQ_CONFIDENTIALITY | ASC_REQ_EXTENDED_ERROR |
                ASC_REQ_ALLOCATE_MEMORY | ASC_REQ_STREAM;
    char* enc = (char*)malloc(32768);
    if (!enc) return -1;
    long long enc_len = 0;
    SecBuffer inb[2];
    SecBufferDesc indesc;
    SecBuffer outb;
    SecBufferDesc outdesc;
    TimeStamp ts;
    int started = 0;

    /* 服务端必须先收到 ClientHello 再调用 AcceptSecurityContext：
     * 空 token 的首次调用只返回 SEC_E_INCOMPLETE_MESSAGE 且不建立上下文。 */
    int n0 = recv(t->sock, enc, 32768, 0);
    if (n0 <= 0) {
        free(enc);
        snprintf(t->err, sizeof(t->err), "TLS 握手连接中断");
        return -1;
    }
    enc_len = n0;

    for (;;) {
        memset(inb, 0, sizeof(inb));
        inb[0].BufferType = SECBUFFER_TOKEN;
        inb[0].pvBuffer = enc;
        inb[0].cbBuffer = (unsigned long)enc_len;
        inb[1].BufferType = SECBUFFER_EMPTY;
        indesc.ulVersion = SECBUFFER_VERSION;
        indesc.cBuffers = 2;
        indesc.pBuffers = inb;
        memset(&outb, 0, sizeof(outb));
        outdesc.ulVersion = SECBUFFER_VERSION;
        outdesc.cBuffers = 1;
        outdesc.pBuffers = &outb;
        DWORD outflags = 0;
        SECURITY_STATUS ss = AcceptSecurityContext(&l->cred,
            started ? &t->ctx : NULL, &indesc, req, SECURITY_NATIVE_DREP,
            started ? NULL : &t->ctx, &outdesc, &outflags, &ts);
        if (outb.cbBuffer && outb.pvBuffer) {
            if (tls_send_all(t->sock, (const char*)outb.pvBuffer, (long long)outb.cbBuffer) != 0) {
                FreeContextBuffer(outb.pvBuffer);
                free(enc);
                snprintf(t->err, sizeof(t->err), "TLS 服务端握手发送失败");
                return -1;
            }
            FreeContextBuffer(outb.pvBuffer);
        }
        long long extra = 0;
        if (inb[1].BufferType == SECBUFFER_EXTRA && inb[1].cbBuffer > 0)
            extra = (long long)inb[1].cbBuffer;
        if (ss == SEC_E_OK) {
            started = 1;
            t->ctx_ok = 1;
            if (extra > 0 && extra <= enc_len) {
                memmove(enc, enc + enc_len - extra, (size_t)extra);
                enc_len = extra;
            } else {
                enc_len = 0;
            }
            break;
        }
        if (ss == SEC_E_INCOMPLETE_MESSAGE) {
            if (enc_len >= 32768) { free(enc); snprintf(t->err, sizeof(t->err), "TLS 握手记录过大"); return -1; }
            int n = recv(t->sock, enc + enc_len, (int)(32768 - enc_len), 0);
            if (n <= 0) { free(enc); snprintf(t->err, sizeof(t->err), "TLS 握手连接中断"); return -1; }
            enc_len += n;
            continue;
        }
        if (ss == SEC_I_CONTINUE_NEEDED || ss == SEC_I_INCOMPLETE_CREDENTIALS) {
            started = 1;
            if (extra > 0 && extra <= enc_len) {
                memmove(enc, enc + enc_len - extra, (size_t)extra);
                enc_len = extra;
            } else {
                enc_len = 0;
            }
            if (enc_len == 0) {
                int n = recv(t->sock, enc, 32768, 0);
                if (n <= 0) { free(enc); snprintf(t->err, sizeof(t->err), "TLS 握手连接中断"); return -1; }
                enc_len = n;
            }
            continue;
        }
        free(enc);
        snprintf(t->err, sizeof(t->err), "TLS 服务端握手失败: 0x%lx", (unsigned long)ss);
        return -1;
    }
    QueryContextAttributes(&t->ctx, SECPKG_ATTR_STREAM_SIZES, &t->sizes);
    t->enc = enc;
    t->enc_len = enc_len;
    t->enc_cap = 32768;
    t->dec = (char*)malloc(32768);
    t->dec_len = 0;
    t->dec_pos = 0;
    return 0;
}
#elif defined(__APPLE__)
#if defined(TARGET_OS_IPHONE) && TARGET_OS_IPHONE
/* iOS 是客户端平台：SecureTransport 的服务端证书导入（SecItemImport 与
 * SecIdentityCreate）不在 iOS SDK 里。listen 直接报不支持，握手占位只为
 * 满足 accept 路径的符号引用。 */
static int tls_posix_listen(NsoarTlsListener* l, const char* certPath, const char* keyPath) {
    (void)certPath;
    (void)keyPath;
    snprintf(l->err, sizeof(l->err),
             "iOS 不支持 TLS 服务端（SecureTransport 的证书导入仅 macOS 提供）");
    return -1;
}

static int tls_apple_server_handshake(NsoarTls* t, NsoarTlsListener* l) {
    (void)l;
    snprintf(t->err, sizeof(t->err), "iOS 不支持 TLS 服务端");
    return -1;
}
#else
static int tls_posix_listen(NsoarTlsListener* l, const char* certPath, const char* keyPath) {
    SecCertificateRef cert = (SecCertificateRef)tls_apple_pem_item(certPath);
    SecKeyRef key = (SecKeyRef)tls_apple_pem_item(keyPath);
    SecIdentityRef id;
    CFMutableArrayRef arr;
    if (!cert || CFGetTypeID(cert) != SecCertificateGetTypeID()) {
        snprintf(l->err, sizeof(l->err), "加载证书失败");
        if (cert) CFRelease(cert);
        if (key) CFRelease(key);
        return -1;
    }
    if (!key || CFGetTypeID(key) != SecKeyGetTypeID()) {
        snprintf(l->err, sizeof(l->err), "加载私钥失败");
        CFRelease(cert);
        if (key) CFRelease(key);
        return -1;
    }
    id = tls_apple_identity(cert, key);
    if (!id) {
        snprintf(l->err, sizeof(l->err), "无法组装 TLS 身份（SecIdentityCreate 不可用）");
        CFRelease(cert);
        CFRelease(key);
        return -1;
    }
    arr = CFArrayCreateMutable(NULL, 2, &kCFTypeArrayCallBacks);
    CFArrayAppendValue(arr, id);
    CFArrayAppendValue(arr, cert);
    CFRelease(id);
    CFRelease(cert);
    CFRelease(key);
    l->ctx = (void*)arr;
    return 0;
}

static int tls_apple_server_handshake(NsoarTls* t, NsoarTlsListener* l) {
    SSLContextRef ctx = SSLCreateContext(NULL, kSSLServerSide, kSSLStreamType);
    OSStatus st;
    if (!ctx) {
        snprintf(t->err, sizeof(t->err), "SSLCreateContext(server) 失败");
        return -1;
    }
    SSLSetIOFuncs(ctx, tls_apple_read_cb, tls_apple_write_cb);
    SSLSetConnection(ctx, (SSLConnectionRef)(intptr_t)t->sock);
    if (l->ctx) SSLSetCertificate(ctx, (CFArrayRef)l->ctx);
    st = SSLHandshake(ctx);
    if (st == errSSLWouldBlock) st = (OSStatus)tls_apple_handshake_loop(ctx);
    if (st != noErr) {
        snprintf(t->err, sizeof(t->err), "TLS 服务端握手失败 (%d)", (int)st);
        CFRelease(ctx);
        return -1;
    }
    t->ssl = ctx;
    return 0;
}
#endif /* iOS 服务端占位 */

#else
static int tls_posix_listen(NsoarTlsListener* l, const char* certPath, const char* keyPath) {
    if (!tls_posix_load()) {
        snprintf(l->err, sizeof(l->err), "无法加载 libssl（缺少 OpenSSL 运行库）");
        return -1;
    }
    if (!g_ossl.TLS_server_method || !g_ossl.SSL_CTX_use_certificate_chain_file ||
        !g_ossl.SSL_CTX_use_PrivateKey_file || !g_ossl.SSL_accept) {
        snprintf(l->err, sizeof(l->err), "OpenSSL 版本不支持服务端 TLS");
        return -1;
    }
    l->ctx = g_ossl.SSL_CTX_new(g_ossl.TLS_server_method());
    if (!l->ctx) {
        tls_posix_err((NsoarTls*)l, "SSL_CTX_new(server) 失败");
        return -1;
    }
    if (g_ossl.SSL_CTX_use_certificate_chain_file(l->ctx, certPath) <= 0 ||
        g_ossl.SSL_CTX_use_PrivateKey_file(l->ctx, keyPath, 1 /*SSL_FILETYPE_PEM*/) <= 0) {
        tls_posix_err((NsoarTls*)l, "加载证书/私钥失败");
        return -1;
    }
    return 0;
}
#endif

long long nsoar_tls_listen(long long port, const char* certPath, const char* keyPath, const char* password) {
    NsoarTlsListener* l = (NsoarTlsListener*)calloc(1, sizeof(NsoarTlsListener));
    if (!l) return 0;
    l->magic = NSOAR_TLSL_MAGIC;
#ifdef _WIN32
    l->sock = INVALID_SOCKET;
    if (!certPath || !*certPath || tls_win_listen(l, certPath, password) != 0) {
        nsoar_tls_set_global_error(l->err);
        free(l);
        return 0;
    }
    SOCKET fd = INVALID_SOCKET;
#else
    l->sock = -1;
    if (!certPath || !*certPath || !keyPath || !*keyPath || tls_posix_listen(l, certPath, keyPath) != 0) {
        nsoar_tls_set_global_error(l->err);
        free(l);
        return 0;
    }
    int fd = -1;
#endif
    long long actual = port;
    if (tls_listen_socket(port, &actual, &fd) != 0) {
        nsoar_tls_set_global_error("TLS 监听绑定失败（端口占用或权限不足）");
#ifdef _WIN32
        if (l->cred_ok) FreeCredentialsHandle(&l->cred);
        if (l->cert) CertFreeCertificateContext(l->cert);
        if (l->store) CertCloseStore(l->store, 0);
#elif defined(__APPLE__)
        if (l->ctx) CFRelease((CFArrayRef)l->ctx);
#else
        if (l->ctx && g_ossl.SSL_CTX_free) g_ossl.SSL_CTX_free(l->ctx);
#endif
        free(l);
        return 0;
    }
    l->sock = fd;
    l->port = actual;
    return (long long)(intptr_t)l;
}

long long nsoar_tls_listen_port(long long handle) {
    NsoarTlsListener* l = nsoar_tlsl_of(handle);
    if (!l) return 0;
    return l->port;
}

typedef struct {
    long long listener;
    long long out; /* NsoarTls* */
} NsoarTlsAcceptArgs;

static void nsoar_tls_accept_job(void* p) {
    NsoarTlsAcceptArgs* a = (NsoarTlsAcceptArgs*)p;
    NsoarTlsListener* l = nsoar_tlsl_of(a->listener);
    a->out = 0;
    if (!l || l->closed) return;
#ifdef _WIN32
    SOCKET fd = accept(l->sock, NULL, NULL);
    if (fd == INVALID_SOCKET) return;
#else
    int fd = accept(l->sock, NULL, NULL);
    if (fd < 0) return;
#endif
    NsoarTls* t = (NsoarTls*)calloc(1, sizeof(NsoarTls));
    if (!t) {
#ifdef _WIN32
        closesocket(fd);
#else
        close(fd);
#endif
        return;
    }
    t->magic = NSOAR_TLS_MAGIC;
    t->refcount = 1;
    t->sock = fd;
    t->server_conn = 1;
#ifdef _WIN32
    t->cred = l->cred;
    if (tls_win_server_handshake(t, l) != 0) {
        nsoar_tls_set_global_error(t->err);
        if (t->ctx_ok) DeleteSecurityContext(&t->ctx);
        closesocket(fd);
        free(t->enc);
        free(t->dec);
        t->magic = 0;
        free(t);
        return;
    }
#elif defined(__APPLE__)
    t->ctx = l->ctx;
    t->owns_ctx = 0;
    if (tls_apple_server_handshake(t, l) != 0) {
        nsoar_tls_set_global_error(t->err);
        close(fd);
        t->magic = 0;
        free(t);
        return;
    }
#else
    t->ctx = l->ctx;
    t->owns_ctx = 0;
    t->ssl = g_ossl.SSL_new(l->ctx);
    if (!t->ssl || g_ossl.SSL_set_fd(t->ssl, fd) <= 0 || g_ossl.SSL_accept(t->ssl) <= 0) {
        tls_posix_err(t, "TLS 服务端握手失败");
        nsoar_tls_set_global_error(t->err);
        if (t->ssl) g_ossl.SSL_free(t->ssl);
        close(fd);
        t->magic = 0;
        free(t);
        return;
    }
#endif
    a->out = (long long)(intptr_t)t;
}

long long nsoar_tls_accept(long long handle) {
    NsoarTlsListener* l = nsoar_tlsl_of(handle);
    if (!l || l->closed) return 0;
    NsoarTask* self = t_cur_task;
    if (self && self->stateless) {
        if (self->io_job) {
            NsoarTlsAcceptArgs* a = (NsoarTlsAcceptArgs*)self->io_arg;
            long long out = a->out;
            free(a);
            free(self->io_job);
            self->io_job = NULL;
            self->io_arg = NULL;
            return out;
        }
        NsoarTlsAcceptArgs* a = (NsoarTlsAcceptArgs*)calloc(1, sizeof(*a));
        NsoarIoJob* job = (NsoarIoJob*)calloc(1, sizeof(*job));
        if (!a || !job) nsoar_panic("tls.Accept: 参数分配失败");
        a->listener = handle;
        job->fn = nsoar_tls_accept_job;
        job->arg = a;
        job->task = self;
        nsoar_io_offload_st(self, job, a);
        return 0; /* 挂起；恢复后重入取结果 */
    }
    NsoarTlsAcceptArgs a;
    a.listener = handle;
    a.out = 0;
    nsoar_io_offload(nsoar_tls_accept_job, &a);
    return a.out;
}

void nsoar_tls_listen_close(long long handle) {
    NsoarTlsListener* l = nsoar_tlsl_of(handle);
    if (!l || l->closed) return;
    l->closed = 1;
#ifdef _WIN32
    if (l->sock != INVALID_SOCKET) {
        shutdown(l->sock, SD_BOTH);
        closesocket(l->sock);
    }
    if (l->cred_ok) FreeCredentialsHandle(&l->cred);
    if (l->cert) CertFreeCertificateContext(l->cert);
    if (l->store) CertCloseStore(l->store, 0);
#elif defined(__APPLE__)
    if (l->sock >= 0) {
        shutdown(l->sock, SHUT_RDWR);
        close(l->sock);
    }
    if (l->ctx) CFRelease((CFArrayRef)l->ctx);
#else
    if (l->sock >= 0) {
        shutdown(l->sock, SHUT_RDWR);
        close(l->sock);
    }
    if (l->ctx && g_ossl.SSL_CTX_free) g_ossl.SSL_CTX_free(l->ctx);
#endif
    l->magic = 0;
    free(l);
}

