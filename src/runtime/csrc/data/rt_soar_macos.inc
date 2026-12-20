/* ============================================================================
 * rt_soar_macos.inc —— soar 平台后端：macOS（Cocoa，纯 C 走 objc runtime）
 *
 * 为什么不是 .m：运行时是 C 编译单元（runtime.c）。这里不用 ObjC 源码/编译器
 * 支持，而是直接走 objc runtime 的 C 接口（objc_getClass / sel_registerName /
 * objc_msgSend），AppKit / QuartzCore / CoreGraphics 全部 dlopen：
 *   · 不依赖任何编译期框架头（非 macOS 主机也能做目标三元组语法检查）；
 *   · 不给所有 macOS 程序强加 -framework AppKit —— 只有真用到 soar 窗口时才
 *     dlopen，找不到就退化为「窗口无效」（soar 侧 Valid()=false）。
 *
 * 帧提交：画布 RGBA8888（直通 alpha）→ 预乘 → CGImage → layer.contents
 * （layer-backed NSView，contentsGravity=resize），支持透明窗口
 *（setOpaque:NO + clearColor）。
 *
 * ABI 注意（x86_64）：返回结构体的消息（frame / locationInWindow）必须走
 * objc_msgSend_stret（隐藏 sret 指针）；arm64 走普通 objc_msgSend（HFA 寄存器）。
 * 由 mac_send_stret_* 两个小包装统一处理。
 *
 * 未在真机验证：本轮只在 Windows 上做了目标三元组语法检查。事件码表与
 * 其它后端一致（rt_soar.inc 顶部）。
 * ========================================================================== */

#include <stdint.h>
#include <stdlib.h>
#include <string.h>
#include <time.h>
#include <dlfcn.h>

#define NSOAR_SOAR_MAX_WINDOWS 16
#define NSOAR_SOAR_QUEUE 256

typedef struct { double x, y; } NsoarMacPoint;
typedef struct { double w, h; } NsoarMacSize;
typedef struct { NsoarMacPoint origin; NsoarMacSize size; } NsoarMacRect;

typedef struct NsoarSoarMacEvent {
    int64_t code;
    int64_t x, y;
    int64_t button;
    int64_t key;
    int64_t w, h;
} NsoarSoarMacEvent;

typedef struct NsoarSoarMacWindow {
    void* win;          /* NSWindow* */
    void* view;         /* NSView* */
    void* layer;        /* CALayer* */
    void* cgimage;      /* 上一帧 CGImageRef（我们自己持引用） */
    unsigned char* pm;  /* 预乘缓冲 */
    int64_t pm_w, pm_h;
    int64_t width;
    int64_t height;
    int64_t state;
    int64_t active;
    int64_t visible;
    int closed;
    int transparent;
    long style;
    NsoarSoarMacEvent q[NSOAR_SOAR_QUEUE];
    int qhead;
    int qtail;
    NsoarSoarMacEvent last;
} NsoarSoarMacWindow;

static NsoarSoarMacWindow g_soar_mac_windows[NSOAR_SOAR_MAX_WINDOWS];
static int g_mac_ready = 0;
static void* g_mac_app = NULL;   /* NSApplication* */
static void* g_mac_mode = NULL;  /* NSString* run loop mode */

/* ---- 消息函数指针：按「参数/返回形态」各一个类型 -------------------------- */
typedef void* (*msg_0)(void*, void*);
typedef void* (*msg_id)(void*, void*, void*);
typedef void* (*msg_int)(void*, void*, long);
typedef void* (*msg_bool)(void*, void*, int);
typedef void* (*msg_dbl)(void*, void*, double);
typedef void* (*msg_point)(void*, void*, NsoarMacPoint);
typedef void* (*msg_size)(void*, void*, NsoarMacSize);
typedef void* (*msg_rect_init)(void*, void*, NsoarMacRect, long, long, int);
typedef void* (*msg_rect_flag)(void*, void*, NsoarMacRect, int);
typedef void* (*msg_sel_rect_flag)(void*, void*, NsoarMacRect, int);
typedef void* (*msg_sel_mask)(void*, void*, void*, void*, void*, int);
typedef long (*msg_ret_long)(void*, void*);
typedef int (*msg_ret_int)(void*, void*);
typedef double (*msg_ret_dbl)(void*, void*);
typedef NsoarMacRect (*msg_ret_rect)(void*, void*);
typedef NsoarMacPoint (*msg_ret_point)(void*, void*);
typedef void (*msg_stret_rect)(void*, void*, void*);

static void* g_objc_msgSend = NULL;
static void* g_objc_msgSend_stret = NULL;

static void* mac_class(const char* name);
static void* mac_sel(const char* name);
static void* mac_str(const char* s);

/* 无参数消息（self, sel） */
static void* mac_0(void* self, const char* sel)
{
    return ((msg_0)g_objc_msgSend)(self, mac_sel(sel));
}

/* 一个对象参数 */
static void* mac_id(void* self, const char* sel, void* arg)
{
    return ((msg_id)g_objc_msgSend)(self, mac_sel(sel), arg);
}

static void* mac_int(void* self, const char* sel, long v)
{
    return ((msg_int)g_objc_msgSend)(self, mac_sel(sel), v);
}

static void* mac_bool(void* self, const char* sel, int v)
{
    return ((msg_bool)g_objc_msgSend)(self, mac_sel(sel), v);
}

static void* mac_point(void* self, const char* sel, NsoarMacPoint p)
{
    return ((msg_point)g_objc_msgSend)(self, mac_sel(sel), p);
}

static void* mac_size(void* self, const char* sel, NsoarMacSize s)
{
    return ((msg_size)g_objc_msgSend)(self, mac_sel(sel), s);
}

static long mac_ret_long(void* self, const char* sel)
{
    return ((msg_ret_long)g_objc_msgSend)(self, mac_sel(sel));
}

static int mac_ret_int(void* self, const char* sel)
{
    return ((msg_ret_int)g_objc_msgSend)(self, mac_sel(sel));
}

static double mac_ret_dbl(void* self, const char* sel)
{
    return ((msg_ret_dbl)g_objc_msgSend)(self, mac_sel(sel));
}

/* 返回结构体的消息：NSRect 是 32 字节 → x86_64 必须走 objc_msgSend_stret
 * （隐藏 sret 指针）；arm64 走普通 objc_msgSend（HFA）。NSPoint 是 16 字节、
 * 两个 double → x86_64 按 xmm0/xmm1 返回，不需要 stret。 */
#if defined(__x86_64__)
static NsoarMacRect mac_ret_rect(void* self, const char* sel)
{
    NsoarMacRect r;
    memset(&r, 0, sizeof(r));
    if (g_objc_msgSend_stret == NULL) return r;
    ((msg_stret_rect)g_objc_msgSend_stret)(&r, self, mac_sel(sel));
    return r;
}
static NsoarMacPoint mac_ret_point(void* self, const char* sel)
{
    return ((msg_ret_point)g_objc_msgSend)(self, mac_sel(sel));
}
#else
static NsoarMacRect mac_ret_rect(void* self, const char* sel)
{
    return ((msg_ret_rect)g_objc_msgSend)(self, mac_sel(sel));
}
static NsoarMacPoint mac_ret_point(void* self, const char* sel)
{
    return ((msg_ret_point)g_objc_msgSend)(self, mac_sel(sel));
}
#endif

/* ---- objc runtime / 框架加载 ---------------------------------------------- */

static void* g_objc_handle = NULL;
static void* g_appkit_handle = NULL;
static void* g_coregraphics_handle = NULL;
static void* (*p_objc_getClass)(const char*) = NULL;
static void* (*p_sel_registerName)(const char*) = NULL;

static void* mac_class(const char* name)
{
    if (p_objc_getClass == NULL) return NULL;
    return p_objc_getClass(name);
}

static void* mac_sel(const char* name)
{
    if (p_sel_registerName == NULL) return NULL;
    return p_sel_registerName(name);
}

static void* mac_str(const char* s)
{
    void* cls = mac_class("NSString");
    if (cls == NULL || s == NULL) return NULL;
    return mac_id(cls, "stringWithUTF8String:", (void*)s);
}

static void* mac_nil(void) { return NULL; }

static int nsoar_soar_macos_load(void)
{
    if (g_mac_ready) return 1;
    /* 先试 libobjc 直接 dlopen（AppKit 的依赖，但 RTLD_LOCAL 时不保证可见）。 */
    g_objc_handle = dlopen("/usr/lib/libobjc.A.dylib", 2 /* RTLD_NOW */);
    if (g_objc_handle == NULL) {
        /* libobjc 已由 dyld 载入：全局符号表里也能 dlsym 到 */
        g_objc_handle = dlopen(NULL, 2);
    }
    if (g_objc_handle == NULL) return 0;
    p_objc_getClass = (void* (*)(const char*))dlsym(g_objc_handle, "objc_getClass");
    p_sel_registerName = (void* (*)(const char*))dlsym(g_objc_handle, "sel_registerName");
    g_objc_msgSend = dlsym(g_objc_handle, "objc_msgSend");
    g_objc_msgSend_stret = dlsym(g_objc_handle, "objc_msgSend_stret");
    if (p_objc_getClass == NULL || p_sel_registerName == NULL || g_objc_msgSend == NULL) {
        return 0;
    }
    g_appkit_handle = dlopen("/System/Library/Frameworks/AppKit.framework/AppKit", 2);
    if (g_appkit_handle == NULL) return 0;
    g_coregraphics_handle = dlopen("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics", 2);
    dlopen("/System/Library/Frameworks/QuartzCore.framework/QuartzCore", 2);
    g_mac_ready = 1;
    return 1;
}

/* CoreGraphics 函数（在 coregraphics 句柄上按需取） */
typedef void* (*fn_CGColorSpaceCreateDeviceRGB)(void);
typedef void* (*fn_CGDataProviderCreateWithData)(void*, const void*, unsigned long, void*);
typedef void* (*fn_CGImageCreate)(unsigned long, unsigned long, unsigned long, unsigned long,
                                  unsigned long, void*, unsigned int, void*, const double*,
                                  int, int);
typedef void (*fn_CGRelease)(void*);

static fn_CGImageCreate p_CGImageCreate;
static fn_CGRelease p_CGImageRelease;
static fn_CGRelease p_CGDataProviderRelease;
static fn_CGRelease p_CGColorSpaceRelease;
static fn_CGColorSpaceCreateDeviceRGB p_CGColorSpaceCreateDeviceRGB;
static fn_CGDataProviderCreateWithData p_CGDataProviderCreateWithData;

static int nsoar_soar_macos_load_cg(void)
{
    if (p_CGImageCreate != NULL) return 1;
    if (g_coregraphics_handle == NULL) return 0;
    p_CGColorSpaceCreateDeviceRGB =
        (fn_CGColorSpaceCreateDeviceRGB)dlsym(g_coregraphics_handle, "CGColorSpaceCreateDeviceRGB");
    p_CGDataProviderCreateWithData =
        (fn_CGDataProviderCreateWithData)dlsym(g_coregraphics_handle, "CGDataProviderCreateWithData");
    p_CGImageCreate = (fn_CGImageCreate)dlsym(g_coregraphics_handle, "CGImageCreate");
    p_CGImageRelease = (fn_CGRelease)dlsym(g_coregraphics_handle, "CGImageRelease");
    p_CGDataProviderRelease = (fn_CGRelease)dlsym(g_coregraphics_handle, "CGDataProviderRelease");
    p_CGColorSpaceRelease = (fn_CGRelease)dlsym(g_coregraphics_handle, "CGColorSpaceRelease");
    return p_CGImageCreate != NULL && p_CGColorSpaceCreateDeviceRGB != NULL &&
           p_CGDataProviderCreateWithData != NULL;
}

static void nsoar_soar_mac_push(NsoarSoarMacWindow* w, int64_t code,
                                int64_t x, int64_t y, int64_t button, int64_t key)
{
    int next = (w->qtail + 1) % NSOAR_SOAR_QUEUE;
    if (next == w->qhead) return;
    w->q[w->qtail].code = code;
    w->q[w->qtail].x = x;
    w->q[w->qtail].y = y;
    w->q[w->qtail].button = button;
    w->q[w->qtail].key = key;
    w->q[w->qtail].w = w->width;
    w->q[w->qtail].h = w->height;
    w->qtail = next;
}

static NsoarSoarMacWindow* nsoar_soar_mac_get(int64_t id)
{
    if (id < 1 || id > NSOAR_SOAR_MAX_WINDOWS) return NULL;
    return &g_soar_mac_windows[id - 1];
}

static int nsoar_soar_mac_init_app(void)
{
    if (g_mac_app != NULL) return 1;
    void* appcls = mac_class("NSApplication");
    if (appcls == NULL) return 0;
    g_mac_app = mac_0(appcls, "sharedApplication");
    if (g_mac_app == NULL) return 0;
    mac_int(g_mac_app, "setActivationPolicy:", 0 /* Regular */);
    mac_0(g_mac_app, "finishLaunching");
    g_mac_mode = mac_str("kCFRunLoopDefaultMode");
    return 1;
}

int64_t nsoar_soar_window_create_full(const char* title, int64_t w, int64_t h, int64_t flags,
                                      int64_t x, int64_t y, int64_t minw, int64_t minh,
                                      int64_t maxw, int64_t maxh)
{
    if (!nsoar_soar_macos_load()) return 0;
    if (!nsoar_soar_mac_init_app()) return 0;
    int slot = -1;
    for (int i = 0; i < NSOAR_SOAR_MAX_WINDOWS; i++) {
        if (g_soar_mac_windows[i].win == NULL) { slot = i; break; }
    }
    if (slot < 0) return 0;
    NsoarSoarMacWindow* win = &g_soar_mac_windows[slot];
    memset(win, 0, sizeof(*win));
    win->width = w > 0 ? w : 1;
    win->height = h > 0 ? h : 1;

    /* styleMask：有头(bit0) → Titled|Closable|Miniaturizable（+Resizable bit1）；
     * 无头（默认）→ 0（borderless，完全空白，装饰由 soar 自绘）。 */
    long style = 0;
    if (flags & 1) {
        style = 1 | 2 | 4;
        if (flags & 2) style |= 8;
    }
    win->style = style;

    void* wincls = mac_class("NSWindow");
    if (wincls == NULL) return 0;
    NsoarMacRect rect;
    rect.origin.x = (x >= 0) ? (double)x : 100.0;
    rect.origin.y = (y >= 0) ? (double)y : 100.0;
    rect.size.w = (double)win->width;
    rect.size.h = (double)win->height;
    void* nsWin = mac_0(wincls, "alloc");
    nsWin = ((msg_rect_init)g_objc_msgSend)(nsWin, mac_sel("initWithContentRect:styleMask:backing:defer:"),
                                            rect, style, 2 /* Buffered */, 1);
    if (nsWin == NULL) return 0;
    win->win = nsWin;
    mac_bool(nsWin, "setReleasedWhenClosed:", 0);
    mac_id(nsWin, "setTitle:", mac_str(title != NULL ? title : ""));
    if (flags & 128) {
        win->transparent = 1;
        mac_bool(nsWin, "setOpaque:", 0);
        mac_id(nsWin, "setBackgroundColor:", mac_0(mac_class("NSColor"), "clearColor"));
    }
    if (flags & 4) mac_int(nsWin, "setLevel:", 3 /* NSFloatingWindowLevel */);
    if (minw > 0 && minh > 0) mac_size(nsWin, "setMinSize:", (NsoarMacSize){(double)minw, (double)minh});
    if (maxw > 0 && maxh > 0) mac_size(nsWin, "setMaxSize:", (NsoarMacSize){(double)maxw, (double)maxh});

    void* viewcls = mac_class("NSView");
    if (viewcls == NULL) return 0;
    NsoarMacRect vrect;
    vrect.origin.x = 0; vrect.origin.y = 0;
    vrect.size.w = (double)win->width;
    vrect.size.h = (double)win->height;
    void* view = mac_0(viewcls, "alloc");
    view = ((msg_rect_flag)g_objc_msgSend)(view, mac_sel("initWithFrame:"), vrect, 0);
    if (view == NULL) return 0;
    win->view = view;
    mac_bool(view, "setWantsLayer:", 1);
    win->layer = mac_0(view, "layer");
    if (win->layer != NULL) {
        mac_id(win->layer, "setContentsGravity:", mac_str("resize"));
    }
    mac_id(nsWin, "setContentView:", view);

    if (flags & 64) mac_0(nsWin, "center");
    if (!(flags & 8)) {
        mac_id(nsWin, "makeKeyAndOrderFront:", mac_nil());
        mac_bool(g_mac_app, "activateIgnoringOtherApps:", 1);
        win->visible = 1;
    }
    if (flags & 16) {
        mac_0(nsWin, "zoom:");
        win->state = 2;
    } else if (flags & 32) {
        mac_0(nsWin, "miniaturize:");
        win->state = 1;
    }
    return (int64_t)(slot + 1);
}

void nsoar_soar_window_destroy(int64_t id)
{
    NsoarSoarMacWindow* w = nsoar_soar_mac_get(id);
    if (w == NULL) return;
    if (w->cgimage != NULL && p_CGImageRelease != NULL) {
        p_CGImageRelease(w->cgimage);
        w->cgimage = NULL;
    }
    if (w->pm != NULL) free(w->pm);
    if (w->win != NULL) mac_0(w->win, "orderOut:");
    memset(w, 0, sizeof(*w));
}

/* 有头窗口的拖动由系统标题栏负责；无头窗口的拖动在 soar 侧按指针位移用
 * SetPos 实现，所以这里不需要原生动作。 */
void nsoar_soar_window_drag(int64_t id) { (void)id; }

void nsoar_soar_window_set_title(int64_t id, const char* title)
{
    NsoarSoarMacWindow* w = nsoar_soar_mac_get(id);
    if (w == NULL || w->win == NULL) return;
    mac_id(w->win, "setTitle:", mac_str(title != NULL ? title : ""));
}

int64_t nsoar_soar_window_x(int64_t id)
{
    NsoarSoarMacWindow* w = nsoar_soar_mac_get(id);
    if (w == NULL || w->win == NULL) return 0;
    NsoarMacRect r = mac_ret_rect(w->win, "frame");
    return (int64_t)r.origin.x;
}

int64_t nsoar_soar_window_y(int64_t id)
{
    NsoarSoarMacWindow* w = nsoar_soar_mac_get(id);
    if (w == NULL || w->win == NULL) return 0;
    NsoarMacRect r = mac_ret_rect(w->win, "frame");
    /* AppKit 屏幕原点在左下；对外统一「左上角为原点」 */
    void* scr = mac_0(w->win, "screen");
    if (scr == NULL) return (int64_t)r.origin.y;
    NsoarMacRect sf = mac_ret_rect(scr, "frame");
    return (int64_t)(sf.size.h - (r.origin.y + r.size.h));
}

int64_t nsoar_soar_window_state(int64_t id)
{
    NsoarSoarMacWindow* w = nsoar_soar_mac_get(id);
    if (w == NULL || w->win == NULL) return 0;
    if (mac_ret_int(w->win, "isMiniaturized")) return 1;
    return w->state;
}

int64_t nsoar_soar_window_active(int64_t id)
{
    NsoarSoarMacWindow* w = nsoar_soar_mac_get(id);
    if (w == NULL || w->win == NULL) return 0;
    if (g_mac_app != NULL) {
        void* key = mac_0(g_mac_app, "keyWindow");
        return key == w->win ? 1 : 0;
    }
    return w->active;
}

int64_t nsoar_soar_window_visible(int64_t id)
{
    NsoarSoarMacWindow* w = nsoar_soar_mac_get(id);
    if (w == NULL || w->win == NULL) return 0;
    return mac_ret_int(w->win, "isVisible") ? 1 : 0;
}

void nsoar_soar_window_set_pos(int64_t id, int64_t x, int64_t y)
{
    NsoarSoarMacWindow* w = nsoar_soar_mac_get(id);
    if (w == NULL || w->win == NULL) return;
    NsoarMacRect r = mac_ret_rect(w->win, "frame");
    double ny = (double)y;
    void* scr = mac_0(w->win, "screen");
    if (scr != NULL) {
        NsoarMacRect sf = mac_ret_rect(scr, "frame");
        ny = sf.size.h - (double)y - r.size.h;
    }
    mac_point(w->win, "setFrameOrigin:", (NsoarMacPoint){(double)x, ny});
}

void nsoar_soar_window_set_size(int64_t id, int64_t cw, int64_t ch)
{
    NsoarSoarMacWindow* w = nsoar_soar_mac_get(id);
    if (w == NULL || w->win == NULL || cw <= 0 || ch <= 0) return;
    NsoarMacRect r = mac_ret_rect(w->win, "frame");
    double barH = r.size.h - (double)w->height; /* 有头窗口的标题栏高度 */
    if (barH < 0) barH = 0;
    r.size.h = (double)ch + barH;
    r.size.w = (double)cw;
    ((msg_sel_rect_flag)g_objc_msgSend)(w->win, mac_sel("setFrame:display:"), r, 1);
    w->width = cw;
    w->height = ch;
    if (w->view != NULL) {
        NsoarMacRect vr;
        vr.origin.x = 0; vr.origin.y = 0;
        vr.size.w = (double)cw;
        vr.size.h = (double)ch;
        ((msg_rect_flag)g_objc_msgSend)(w->view, mac_sel("setFrame:"), vr, 0);
    }
}

void nsoar_soar_window_set_minmax(int64_t id, int64_t minw, int64_t minh, int64_t maxw, int64_t maxh)
{
    NsoarSoarMacWindow* w = nsoar_soar_mac_get(id);
    if (w == NULL || w->win == NULL) return;
    if (minw > 0 && minh > 0) mac_size(w->win, "setMinSize:", (NsoarMacSize){(double)minw, (double)minh});
    if (maxw > 0 && maxh > 0) mac_size(w->win, "setMaxSize:", (NsoarMacSize){(double)maxw, (double)maxh});
}

void nsoar_soar_window_show(int64_t id)
{
    NsoarSoarMacWindow* w = nsoar_soar_mac_get(id);
    if (w == NULL || w->win == NULL) return;
    mac_id(w->win, "makeKeyAndOrderFront:", mac_nil());
    w->visible = 1;
}

void nsoar_soar_window_hide(int64_t id)
{
    NsoarSoarMacWindow* w = nsoar_soar_mac_get(id);
    if (w == NULL || w->win == NULL) return;
    mac_0(w->win, "orderOut:");
    w->visible = 0;
}

void nsoar_soar_window_minimize(int64_t id)
{
    NsoarSoarMacWindow* w = nsoar_soar_mac_get(id);
    if (w == NULL || w->win == NULL) return;
    mac_0(w->win, "miniaturize:");
    w->state = 1;
}

void nsoar_soar_window_maximize(int64_t id)
{
    NsoarSoarMacWindow* w = nsoar_soar_mac_get(id);
    if (w == NULL || w->win == NULL) return;
    if (!mac_ret_int(w->win, "isZoomed")) mac_0(w->win, "zoom:");
    w->state = 2;
}

void nsoar_soar_window_restore(int64_t id)
{
    NsoarSoarMacWindow* w = nsoar_soar_mac_get(id);
    if (w == NULL || w->win == NULL) return;
    if (mac_ret_int(w->win, "isMiniaturized")) mac_0(w->win, "deminiaturize:");
    w->state = 0;
    w->visible = 1;
}

void nsoar_soar_window_focus(int64_t id)
{
    NsoarSoarMacWindow* w = nsoar_soar_mac_get(id);
    if (w == NULL || w->win == NULL) return;
    mac_id(w->win, "makeKeyAndOrderFront:", mac_nil());
    mac_bool(g_mac_app, "activateIgnoringOtherApps:", 1);
}

void nsoar_soar_window_set_topmost(int64_t id, int64_t on)
{
    NsoarSoarMacWindow* w = nsoar_soar_mac_get(id);
    if (w == NULL || w->win == NULL) return;
    mac_int(w->win, "setLevel:", on ? 3 : 0);
}

void nsoar_soar_window_set_resizable(int64_t id, int64_t on)
{
    NsoarSoarMacWindow* w = nsoar_soar_mac_get(id);
    if (w == NULL || w->win == NULL) return;
    if ((w->style & 1) == 0) return; /* 无头窗口：没有装饰，没有可拖拽的边角 */
    if (on) w->style |= 8;
    else w->style &= ~8;
    mac_int(w->win, "setStyleMask:", w->style);
}

void nsoar_soar_window_set_transparent(int64_t id, int64_t on)
{
    NsoarSoarMacWindow* w = nsoar_soar_mac_get(id);
    if (w == NULL || w->win == NULL) return;
    w->transparent = on ? 1 : 0;
    mac_bool(w->win, "setOpaque:", on ? 0 : 1);
    void* bg = on ? mac_0(mac_class("NSColor"), "clearColor")
                  : mac_0(mac_class("NSColor"), "windowBackgroundColor");
    mac_id(w->win, "setBackgroundColor:", bg);
}

void nsoar_soar_window_fullscreen(int64_t id)
{
    NsoarSoarMacWindow* w = nsoar_soar_mac_get(id);
    if (w == NULL || w->win == NULL) return;
    mac_0(w->win, "toggleFullScreen:");
    w->state = 4;
}

void nsoar_soar_window_unfullscreen(int64_t id)
{
    NsoarSoarMacWindow* w = nsoar_soar_mac_get(id);
    if (w == NULL || w->win == NULL) return;
    w->state = 0;
}

void nsoar_soar_window_center(int64_t id)
{
    NsoarSoarMacWindow* w = nsoar_soar_mac_get(id);
    if (w == NULL || w->win == NULL) return;
    mac_0(w->win, "center");
}

int64_t nsoar_soar_window_width(int64_t id)
{
    NsoarSoarMacWindow* w = nsoar_soar_mac_get(id);
    if (w == NULL) return 0;
    return w->width;
}

int64_t nsoar_soar_window_height(int64_t id)
{
    NsoarSoarMacWindow* w = nsoar_soar_mac_get(id);
    if (w == NULL) return 0;
    return w->height;
}

/* 取一个事件并翻译成统一事件码（0 = 队列已空）。 */
int64_t nsoar_soar_window_poll_event(int64_t id)
{
    NsoarSoarMacWindow* w = nsoar_soar_mac_get(id);
    if (w == NULL || w->win == NULL || g_mac_app == NULL) return 0;
    if (w->qhead != w->qtail) {
        w->last = w->q[w->qhead];
        w->qhead = (w->qhead + 1) % NSOAR_SOAR_QUEUE;
        return w->last.code;
    }
    void* date = mac_0(mac_class("NSDate"), "distantPast");
    void* ev = ((msg_sel_mask)g_objc_msgSend)(g_mac_app,
        mac_sel("nextEventMatchingMask:untilDate:inMode:dequeue:"),
        (void*)(~0UL), date, g_mac_mode, 1);
    if (ev == NULL) {
        if (w->visible && !mac_ret_int(w->win, "isVisible")) {
            w->visible = 0;
            w->closed = 1;
            nsoar_soar_mac_push(w, 8, 0, 0, 0, 0);
        }
        if (w->qhead != w->qtail) {
            w->last = w->q[w->qhead];
            w->qhead = (w->qhead + 1) % NSOAR_SOAR_QUEUE;
            return w->last.code;
        }
        return 0;
    }
    long type = mac_ret_long(ev, "type");
    void* evwin = mac_0(ev, "window");
    if (evwin != NULL && evwin != w->win) {
        mac_id(g_mac_app, "sendEvent:", ev);
        return 0;
    }
    NsoarMacPoint p = mac_ret_point(ev, "locationInWindow");
    int64_t mx = (int64_t)p.x;
    int64_t my = w->height - (int64_t)p.y; /* 左下原点 → 左上原点 */
    switch (type) {
    case 5: case 6: case 7: /* mouseMoved / dragged */
        nsoar_soar_mac_push(w, 1, mx, my, 0, 0);
        mac_id(g_mac_app, "sendEvent:", ev);
        break;
    case 1: /* leftMouseDown */
    case 3: /* rightMouseDown */
        nsoar_soar_mac_push(w, 2, mx, my, (type == 1) ? 1 : 2, 0);
        mac_id(g_mac_app, "sendEvent:", ev);
        break;
    case 2: /* leftMouseUp */
    case 4: /* rightMouseUp */
        nsoar_soar_mac_push(w, 3, mx, my, (type == 2) ? 1 : 2, 0);
        mac_id(g_mac_app, "sendEvent:", ev);
        break;
    case 22: { /* scrollWheel */
        double dy = mac_ret_dbl(ev, "scrollingDeltaY");
        int64_t v = (int64_t)(dy > 0 ? dy + 0.5 : dy - 0.5);
        nsoar_soar_mac_push(w, 4, 0, 0, 0, v);
        break;
    }
    case 10: case 11: { /* keyDown / keyUp */
        long kc = mac_ret_long(ev, "keyCode");
        nsoar_soar_mac_push(w, type == 10 ? 5 : 6, 0, 0, 0, kc);
        if (type == 10) {
            if (kc == 51) nsoar_soar_mac_push(w, 10, 0, 0, 0, 0);      /* Backspace */
            else if (kc == 36) nsoar_soar_mac_push(w, 11, 0, 0, 0, 0); /* Return */
            else if (kc == 53) nsoar_soar_mac_push(w, 12, 0, 0, 0, 0); /* Escape */
            void* chars = mac_0(ev, "characters");
            if (chars != NULL) {
                const char* s = (const char*)mac_0(chars, "UTF8String");
                if (s != NULL) {
                    unsigned char ch = (unsigned char)s[0];
                    if (ch >= 32 && ch < 127) nsoar_soar_mac_push(w, 9, 0, 0, 0, (int64_t)ch);
                }
            }
        }
        break;
    }
    default:
        mac_id(g_mac_app, "sendEvent:", ev);
        break;
    }
    if (w->qhead != w->qtail) {
        w->last = w->q[w->qhead];
        w->qhead = (w->qhead + 1) % NSOAR_SOAR_QUEUE;
        return w->last.code;
    }
    return 0;
}

/* 等事件：队列非空立刻返回 1；否则按 16ms 一档睡到有事件或超时。
 *
 * macOS 的阻塞等要走 `nextEventMatchingMask:untilDate:`，那条路径的翻译逻辑
 * 已经写在 nsoar_soar_window_poll_event 里（它每次都先立即 pump 一次）。
 * 这里不复制那段翻译（避免两份 Event 解码错位），只做「睡一档再看」：
 * 调用方下一轮 PollEvent 会把事件取走。**必须循环到有事件或超时**——
 * 只睡一档就返回 0 的话，上层会当作「没事件」继续画下一帧（= 60FPS 空转）。
 * ms < 0 = 无限等（一档一档来，直到有事件）。
 * 返回 1 = 队列里有事件。 */
int64_t nsoar_soar_window_wait_events(int64_t id, int64_t ms)
{
    NsoarSoarMacWindow* w = nsoar_soar_mac_get(id);
    if (w == NULL || w->win == NULL) return 0;
    if (w->qhead != w->qtail) return 1;
    if (ms == 0) return 0;
    long long left = ms < 0 ? -1 : ms;
    while (left != 0) {
        long long step = (left < 0 || left > 16) ? 16 : left;
        struct timespec ts;
        ts.tv_sec = (time_t)(step / 1000);
        ts.tv_nsec = (long)((step % 1000) * 1000000L);
        nanosleep(&ts, NULL);
        if (w->qhead != w->qtail) return 1;
        if (left > 0) left -= step;
    }
    return w->qhead != w->qtail ? 1 : 0;
}

int64_t nsoar_soar_window_event_x(int64_t id)
{
    NsoarSoarMacWindow* w = nsoar_soar_mac_get(id);
    if (w == NULL) return 0;
    return w->last.x;
}

int64_t nsoar_soar_window_event_y(int64_t id)
{
    NsoarSoarMacWindow* w = nsoar_soar_mac_get(id);
    if (w == NULL) return 0;
    return w->last.y;
}

int64_t nsoar_soar_window_event_button(int64_t id)
{
    NsoarSoarMacWindow* w = nsoar_soar_mac_get(id);
    if (w == NULL) return 0;
    return w->last.button;
}

int64_t nsoar_soar_window_event_key(int64_t id)
{
    NsoarSoarMacWindow* w = nsoar_soar_mac_get(id);
    if (w == NULL) return 0;
    return w->last.key;
}

int64_t nsoar_soar_window_is_closed(int64_t id)
{
    NsoarSoarMacWindow* w = nsoar_soar_mac_get(id);
    if (w == NULL) return 1;
    return w->closed;
}

/* 提交一帧：RGBA8888 → 预乘 → CGImage → layer.contents。 */
void nsoar_soar_window_present(int64_t id, const void* pixels, int64_t w, int64_t h)
{
    NsoarSoarMacWindow* win = nsoar_soar_mac_get(id);
    if (win == NULL || win->win == NULL || pixels == NULL) return;
    if (w <= 0 || h <= 0) return;
    if (!nsoar_soar_macos_load_cg()) return;
    if (win->pm_w != w || win->pm_h != h || win->pm == NULL) {
        if (win->layer != NULL) mac_id(win->layer, "setContents:", mac_nil());
        if (win->cgimage != NULL) { p_CGImageRelease(win->cgimage); win->cgimage = NULL; }
        if (win->pm != NULL) free(win->pm);
        win->pm = (unsigned char*)malloc((size_t)w * (size_t)h * 4);
        if (win->pm == NULL) return;
        win->pm_w = w;
        win->pm_h = h;
    }
    {
        const unsigned char* src = (const unsigned char*)pixels;
        unsigned char* dst = win->pm;
        size_t n = (size_t)w * (size_t)h;
        for (size_t i = 0; i < n; i++) {
            unsigned int a = src[i * 4 + 3];
            dst[i * 4 + 0] = (unsigned char)((src[i * 4 + 0] * a + 127) / 255);
            dst[i * 4 + 1] = (unsigned char)((src[i * 4 + 1] * a + 127) / 255);
            dst[i * 4 + 2] = (unsigned char)((src[i * 4 + 2] * a + 127) / 255);
            dst[i * 4 + 3] = (unsigned char)a;
        }
    }
    void* provider = p_CGDataProviderCreateWithData(NULL, win->pm,
                                                    (unsigned long)((size_t)w * (size_t)h * 4), NULL);
    if (provider == NULL) return;
    void* cs = p_CGColorSpaceCreateDeviceRGB();
    if (cs == NULL) return;
    void* img = p_CGImageCreate((unsigned long)w, (unsigned long)h, 8, 32,
                                (unsigned long)((size_t)w * 4), cs,
                                1 /* kCGImageAlphaPremultipliedLast */, provider, NULL, 1, 0);
    p_CGColorSpaceRelease(cs);
    p_CGDataProviderRelease(provider);
    if (img == NULL) return;
    if (win->cgimage != NULL) p_CGImageRelease(win->cgimage);
    win->cgimage = img;
    if (win->layer != NULL) mac_id(win->layer, "setContents:", img);
}

void nsoar_soar_sleep_ms(int64_t ms)
{
    if (ms <= 0) return;
    struct timespec ts;
    ts.tv_sec = (time_t)(ms / 1000);
    ts.tv_nsec = (long)((ms % 1000) * 1000000L);
    nanosleep(&ts, NULL);
}
