/* ============================================================================
 * rt_soar_x11.inc —— soar 平台后端：Linux / X11（dlopen libX11）
 *
 * 不依赖编译期 X11 头：dlopen("libX11.so.6") + dlsym 解析全部 Xlib 函数，
 * 因此交叉编译 Linux 目标只要目标 libc（不需要装 libx11-dev）。
 *
 * 无头（frameless）用 _MOTIF_WM_HINTS（decorations=0）去掉窗管装饰；
 * 最大化/全屏/置顶/拖动用 EWMH（_NET_WM_STATE / _NET_WM_MOVERESIZE）向窗管
 * 发 ClientMessage —— 这些是窗管的职责，自己改几何会跟窗管打架。
 * 透明窗口：找 32 位 TrueColor visual（XMatchVisualInfo(depth=32)）+ 自建
 * colormap，present 时把 alpha 一起写进像素（需要合成器，如 KWin/Weston）。
 *
 * 同目录还有 rt_soar_win32.inc / rt_soar_macos.inc / rt_soar_surface.inc，
 * 约定的符号与事件码见 rt_soar.inc 顶部。
 * ========================================================================== */

#include <dlfcn.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>
#include <time.h>

#define NSOAR_SOAR_MAX_WINDOWS 16
#define NSOAR_SOAR_QUEUE 256

typedef struct NsoarSoarX11Event {
    int64_t code;
    int64_t x, y;
    int64_t button;
    int64_t key;
    int64_t w, h;
} NsoarSoarX11Event;

typedef struct NsoarSoarX11Window {
    unsigned long win;
    int64_t width;
    int64_t height;
    int64_t x, y;
    int64_t state;
    int64_t active;
    int64_t visible;
    int closed;
    int transparent;
    int framed;
    int resizable;
    int64_t minw, minh, maxw, maxh;
    unsigned long colormap;
    int has_visual;
    void* visual;      /* 32 位 ARGB visual（透明窗口）；NULL = 默认 visual */
    NsoarSoarX11Event q[NSOAR_SOAR_QUEUE];
    int qhead;
    int qtail;
    NsoarSoarX11Event last;
    void* ximage;
    unsigned char* xbuf;
    void* gc;
    int64_t img_w;
    int64_t img_h;
} NsoarSoarX11Window;

static NsoarSoarX11Window g_soar_x11_windows[NSOAR_SOAR_MAX_WINDOWS];
static void* g_x11_dpy = NULL;
static int g_x11_loaded = 0;

typedef void* (*fn_XOpenDisplay)(const char*);
typedef int (*fn_XCloseDisplay)(void*);
typedef int (*fn_XDefaultScreen)(void*);
typedef unsigned long (*fn_XRootWindow)(void*, int);
typedef unsigned long (*fn_XCreateSimpleWindow)(void*, unsigned long, int, int, unsigned int, unsigned int, unsigned int, unsigned long, unsigned long);
typedef int (*fn_XDestroyWindow)(void*, unsigned long);
typedef int (*fn_XMapWindow)(void*, unsigned long);
typedef int (*fn_XStoreName)(void*, unsigned long, const char*);
typedef int (*fn_XSelectInput)(void*, unsigned long, long);
typedef int (*fn_XFlush)(void*);
typedef int (*fn_XPending)(void*);
typedef int (*fn_XNextEvent)(void*, void*);
typedef void* (*fn_XCreateGC)(void*, unsigned long, unsigned long, void*);
typedef int (*fn_XFreeGC)(void*, void*);
typedef void* (*fn_XCreateImage)(void*, void*, unsigned int, int, int, char*, unsigned int, unsigned int, int, int);
typedef int (*fn_XPutImage)(void*, unsigned long, void*, void*, int, int, int, int, unsigned int, unsigned int);
typedef int (*fn_XDestroyImage)(void*);
typedef int (*fn_XSetWMProtocols)(void*, unsigned long, unsigned long*, int);
typedef unsigned long (*fn_XInternAtom)(void*, const char*, int);
typedef int (*fn_XDefaultDepth)(void*, int);
typedef void* (*fn_XDefaultVisual)(void*, int);
typedef int (*fn_XLookupString)(void*, char*, int, void*, void*);
typedef int (*fn_XMoveWindow)(void*, unsigned long, int, int);
typedef int (*fn_XResizeWindow)(void*, unsigned long, unsigned int, unsigned int);
typedef int (*fn_XMoveResizeWindow)(void*, unsigned long, int, int, unsigned int, unsigned int);
typedef int (*fn_XMapRaised)(void*, unsigned long);
typedef int (*fn_XUnmapWindow)(void*, unsigned long);
typedef int (*fn_XRaiseWindow)(void*, unsigned long);
typedef int (*fn_XIconifyWindow)(void*, unsigned long, int);
typedef int (*fn_XSetInputFocus)(void*, unsigned long, int, long);
typedef int (*fn_XGetGeometry)(void*, unsigned long, unsigned long*, int*, int*, unsigned int*, unsigned int*, unsigned int*, unsigned int*);
typedef int (*fn_XChangeProperty)(void*, unsigned long, unsigned long, unsigned long, int, int, const void*, int);
typedef int (*fn_XSendEvent)(void*, unsigned long, int, long, void*);
typedef unsigned long (*fn_XCreateColormap)(void*, unsigned long, void*, int);
typedef unsigned long (*fn_XCreateWindow)(void*, unsigned long, int, int, unsigned int, unsigned int, unsigned int, int, unsigned int, void*, unsigned long, void*);
typedef int (*fn_XMatchVisualInfo)(void*, int, int, int, void*);
typedef int (*fn_XFree)(void*);
typedef int (*fn_XQueryPointer)(void*, unsigned long, unsigned long*, unsigned long*, int*, int*, int*, int*, unsigned int*);
typedef int (*fn_XSetWMNormalHints)(void*, unsigned long, void*);
typedef int (*fn_XSync)(void*, int);

static fn_XOpenDisplay p_XOpenDisplay;
static fn_XDefaultScreen p_XDefaultScreen;
static fn_XRootWindow p_XRootWindow;
static fn_XCreateSimpleWindow p_XCreateSimpleWindow;
static fn_XDestroyWindow p_XDestroyWindow;
static fn_XMapWindow p_XMapWindow;
static fn_XStoreName p_XStoreName;
static fn_XSelectInput p_XSelectInput;
static fn_XFlush p_XFlush;
static fn_XPending p_XPending;
static fn_XNextEvent p_XNextEvent;
static fn_XCreateGC p_XCreateGC;
static fn_XFreeGC p_XFreeGC;
static fn_XCreateImage p_XCreateImage;
static fn_XPutImage p_XPutImage;
static fn_XDestroyImage p_XDestroyImage;
static fn_XSetWMProtocols p_XSetWMProtocols;
static fn_XInternAtom p_XInternAtom;
static fn_XDefaultDepth p_XDefaultDepth;
static fn_XDefaultVisual p_XDefaultVisual;
static fn_XLookupString p_XLookupString;
static fn_XMoveWindow p_XMoveWindow;
static fn_XResizeWindow p_XResizeWindow;
static fn_XMoveResizeWindow p_XMoveResizeWindow;
static fn_XMapRaised p_XMapRaised;
static fn_XUnmapWindow p_XUnmapWindow;
static fn_XRaiseWindow p_XRaiseWindow;
static fn_XIconifyWindow p_XIconifyWindow;
static fn_XSetInputFocus p_XSetInputFocus;
static fn_XGetGeometry p_XGetGeometry;
static fn_XChangeProperty p_XChangeProperty;
static fn_XSendEvent p_XSendEvent;
static fn_XCreateColormap p_XCreateColormap;
static fn_XCreateWindow p_XCreateWindow;
static fn_XMatchVisualInfo p_XMatchVisualInfo;
static fn_XFree p_XFree;
static fn_XQueryPointer p_XQueryPointer;
static fn_XSetWMNormalHints p_XSetWMNormalHints;
static fn_XSync p_XSync;

/* ---- X11 的结构体（按 Xlib.h 的 64 位布局手写；不用头文件） --------------- */

typedef struct {
    void* visual;
    unsigned long visualid;
    int screen;
    int depth;
    int class;
    int pad;
    unsigned long red_mask;
    unsigned long green_mask;
    unsigned long blue_mask;
    int colormap_size;
    int bits_per_rgb;
} NsoarXVisualInfo;   /* sizeof = 64 */

typedef struct {
    long flags;
    int x, y;
    int width, height;
    int min_width, min_height;
    int max_width, max_height;
    int width_inc, height_inc;
    struct { int x, y; } min_aspect;
    struct { int x, y; } max_aspect;
    int base_width, base_height;
    int win_gravity;
} NsoarXSizeHints;    /* sizeof = 72 */

/* XSetWindowAttributes：字段顺序必须与 Xlib.h 一致（64 位下含对齐填充） */
typedef struct {
    unsigned long background_pixmap;
    unsigned long background_pixel;
    unsigned long border_pixmap;
    unsigned long border_pixel;
    int bit_gravity;
    int win_gravity;
    int backing_store;
    int pad0;
    unsigned long backing_planes;
    unsigned long backing_pixel;
    int save_under;
    int pad1;
    long event_mask;
    long do_not_propagate_mask;
    int override_redirect;
    int pad2;
    unsigned long colormap;
    unsigned long cursor;
} NsoarXSetWindowAttributes;  /* sizeof = 104 */

/* XEvent 中的 ClientMessage（前 192 字节的 XEvent 联合） */
typedef struct {
    int type;
    int pad0;
    unsigned long serial;
    int send_event;
    int pad1;
    void* display;
    unsigned long window;
    unsigned long message_type;
    int format;
    int pad2;
    long data[5];
} NsoarXClientMessage;  /* 前 96 字节与 XClientMessageEvent 一致 */

#define NSOAR_X_CW_BACK_PIXEL 2
#define NSOAR_X_CW_BORDER_PIXEL 8
#define NSOAR_X_CW_EVENT_MASK 2048
#define NSOAR_X_CW_COLORMAP 8192
#define NSOAR_X_CW_OVERRIDE_REDIRECT 512
#define NSOAR_X_CW_BIT_GRAVITY 16

#define NSOAR_X_EXPOSURE 32768
#define NSOAR_X_STRUCTURE_NOTIFY 131072
#define NSOAR_X_FOCUS_CHANGE 2097152
#define NSOAR_X_PROPERTY_CHANGE 4194304
#define NSOAR_X_SUBSTRUCTURE_NOTIFY (1 << 19)
#define NSOAR_X_SUBSTRUCTURE_REDIRECT (1 << 20)

#define NSOAR_X_PMIN_SIZE (1 << 4)
#define NSOAR_X_PMAX_SIZE (1 << 5)
#define NSOAR_X_PBASE_SIZE (1 << 8)

typedef struct {
    unsigned long flags;
    long decorations;
} NsoarMotifHints;

static unsigned long g_atom_wm_protocols;
static unsigned long g_atom_wm_delete;
static unsigned long g_atom_motif_hints;
static unsigned long g_atom_net_wm_state;
static unsigned long g_atom_net_wm_state_max_vert;
static unsigned long g_atom_net_wm_state_max_horz;
static unsigned long g_atom_net_wm_state_fullscreen;
static unsigned long g_atom_net_wm_state_hidden;
static unsigned long g_atom_net_wm_moveresize;

static int nsoar_soar_x11_load(void)
{
    if (g_x11_loaded) return 1;
    void* h = dlopen("libX11.so.6", RTLD_NOW | RTLD_LOCAL);
    if (h == NULL) h = dlopen("libX11.so", RTLD_NOW | RTLD_LOCAL);
    if (h == NULL) return 0;
    p_XOpenDisplay = (fn_XOpenDisplay)dlsym(h, "XOpenDisplay");
    p_XDefaultScreen = (fn_XDefaultScreen)dlsym(h, "XDefaultScreen");
    p_XRootWindow = (fn_XRootWindow)dlsym(h, "XRootWindow");
    p_XCreateSimpleWindow = (fn_XCreateSimpleWindow)dlsym(h, "XCreateSimpleWindow");
    p_XDestroyWindow = (fn_XDestroyWindow)dlsym(h, "XDestroyWindow");
    p_XMapWindow = (fn_XMapWindow)dlsym(h, "XMapWindow");
    p_XStoreName = (fn_XStoreName)dlsym(h, "XStoreName");
    p_XSelectInput = (fn_XSelectInput)dlsym(h, "XSelectInput");
    p_XFlush = (fn_XFlush)dlsym(h, "XFlush");
    p_XPending = (fn_XPending)dlsym(h, "XPending");
    p_XNextEvent = (fn_XNextEvent)dlsym(h, "XNextEvent");
    p_XCreateGC = (fn_XCreateGC)dlsym(h, "XCreateGC");
    p_XFreeGC = (fn_XFreeGC)dlsym(h, "XFreeGC");
    p_XCreateImage = (fn_XCreateImage)dlsym(h, "XCreateImage");
    p_XPutImage = (fn_XPutImage)dlsym(h, "XPutImage");
    p_XDestroyImage = (fn_XDestroyImage)dlsym(h, "XDestroyImage");
    p_XSetWMProtocols = (fn_XSetWMProtocols)dlsym(h, "XSetWMProtocols");
    p_XInternAtom = (fn_XInternAtom)dlsym(h, "XInternAtom");
    p_XDefaultDepth = (fn_XDefaultDepth)dlsym(h, "XDefaultDepth");
    p_XDefaultVisual = (fn_XDefaultVisual)dlsym(h, "XDefaultVisual");
    p_XLookupString = (fn_XLookupString)dlsym(h, "XLookupString");
    p_XMoveWindow = (fn_XMoveWindow)dlsym(h, "XMoveWindow");
    p_XResizeWindow = (fn_XResizeWindow)dlsym(h, "XResizeWindow");
    p_XMoveResizeWindow = (fn_XMoveResizeWindow)dlsym(h, "XMoveResizeWindow");
    p_XMapRaised = (fn_XMapRaised)dlsym(h, "XMapRaised");
    p_XUnmapWindow = (fn_XUnmapWindow)dlsym(h, "XUnmapWindow");
    p_XRaiseWindow = (fn_XRaiseWindow)dlsym(h, "XRaiseWindow");
    p_XIconifyWindow = (fn_XIconifyWindow)dlsym(h, "XIconifyWindow");
    p_XSetInputFocus = (fn_XSetInputFocus)dlsym(h, "XSetInputFocus");
    p_XGetGeometry = (fn_XGetGeometry)dlsym(h, "XGetGeometry");
    p_XChangeProperty = (fn_XChangeProperty)dlsym(h, "XChangeProperty");
    p_XSendEvent = (fn_XSendEvent)dlsym(h, "XSendEvent");
    p_XCreateColormap = (fn_XCreateColormap)dlsym(h, "XCreateColormap");
    p_XCreateWindow = (fn_XCreateWindow)dlsym(h, "XCreateWindow");
    p_XMatchVisualInfo = (fn_XMatchVisualInfo)dlsym(h, "XMatchVisualInfo");
    p_XFree = (fn_XFree)dlsym(h, "XFree");
    p_XQueryPointer = (fn_XQueryPointer)dlsym(h, "XQueryPointer");
    p_XSetWMNormalHints = (fn_XSetWMNormalHints)dlsym(h, "XSetWMNormalHints");
    p_XSync = (fn_XSync)dlsym(h, "XSync");
    if (p_XOpenDisplay == NULL || p_XDefaultScreen == NULL || p_XRootWindow == NULL ||
        p_XCreateSimpleWindow == NULL || p_XMapWindow == NULL || p_XStoreName == NULL ||
        p_XSelectInput == NULL || p_XFlush == NULL || p_XPending == NULL ||
        p_XNextEvent == NULL || p_XCreateGC == NULL || p_XCreateImage == NULL ||
        p_XPutImage == NULL || p_XDestroyImage == NULL || p_XDefaultDepth == NULL ||
        p_XDefaultVisual == NULL) {
        return 0;
    }
    g_x11_loaded = 1;
    return 1;
}

static void nsoar_soar_x11_atoms(void)
{
    if (g_x11_dpy == NULL || g_atom_wm_protocols != 0) return;
    g_atom_wm_protocols = p_XInternAtom(g_x11_dpy, "WM_PROTOCOLS", 0);
    g_atom_wm_delete = p_XInternAtom(g_x11_dpy, "WM_DELETE_WINDOW", 0);
    g_atom_motif_hints = p_XInternAtom(g_x11_dpy, "_MOTIF_WM_HINTS", 0);
    g_atom_net_wm_state = p_XInternAtom(g_x11_dpy, "_NET_WM_STATE", 0);
    g_atom_net_wm_state_max_vert = p_XInternAtom(g_x11_dpy, "_NET_WM_STATE_MAXIMIZED_VERT", 0);
    g_atom_net_wm_state_max_horz = p_XInternAtom(g_x11_dpy, "_NET_WM_STATE_MAXIMIZED_HORZ", 0);
    g_atom_net_wm_state_fullscreen = p_XInternAtom(g_x11_dpy, "_NET_WM_STATE_FULLSCREEN", 0);
    g_atom_net_wm_state_hidden = p_XInternAtom(g_x11_dpy, "_NET_WM_STATE_HIDDEN", 0);
    g_atom_net_wm_moveresize = p_XInternAtom(g_x11_dpy, "_NET_WM_MOVERESIZE", 0);
}

/* 向窗管发一个 _NET_WM_STATE 请求（action: 0 remove / 1 add / 2 toggle）。 */
static void nsoar_soar_x11_wm_state(NsoarSoarX11Window* w, unsigned long a1, unsigned long a2, long action)
{
    if (g_x11_dpy == NULL || w->win == 0 || g_atom_net_wm_state == 0 || p_XSendEvent == NULL) return;
    int scr = p_XDefaultScreen(g_x11_dpy);
    unsigned long root = p_XRootWindow(g_x11_dpy, scr);
    unsigned char ev[192];
    memset(ev, 0, sizeof(ev));
    NsoarXClientMessage* cm = (NsoarXClientMessage*)ev;
    cm->type = 33; /* ClientMessage */
    cm->window = w->win;
    cm->message_type = g_atom_net_wm_state;
    cm->format = 32;
    cm->data[0] = action;
    cm->data[1] = (long)a1;
    cm->data[2] = (long)a2;
    cm->data[3] = 1; /* source indication: application */
    p_XSendEvent(g_x11_dpy, root, 0, NSOAR_X_SUBSTRUCTURE_REDIRECT | NSOAR_X_SUBSTRUCTURE_NOTIFY, ev);
    p_XFlush(g_x11_dpy);
}

static NsoarSoarX11Window* nsoar_soar_x11_get(int64_t id);
void nsoar_soar_window_set_pos(int64_t id, int64_t x, int64_t y);
static NsoarSoarX11Window* nsoar_soar_x11_get(int64_t id)
{
    if (id < 1 || id > NSOAR_SOAR_MAX_WINDOWS) return NULL;
    return &g_soar_x11_windows[id - 1];
}

static void nsoar_soar_x11_push(NsoarSoarX11Window* w, int64_t code,
                                int64_t x, int64_t y, int64_t button, int64_t key)
{
    int next = (w->qtail + 1) % NSOAR_SOAR_QUEUE;
    if (next == w->qhead) return;
    w->q[w->qtail].code = code;
    w->q[w->qtail].x = x;
    w->q[w->qtail].y = y;
    w->q[w->qtail].button = button;
    w->q[w->qtail].key = key;
    w->q[w->qtail].w = 0;
    w->q[w->qtail].h = 0;
    w->qtail = next;
}

/* 无头（frameless）：用 Motif hints 让窗管不画装饰。 */
static void nsoar_soar_x11_set_frameless(NsoarSoarX11Window* w, int frameless)
{
    if (g_x11_dpy == NULL || w->win == 0 || p_XChangeProperty == NULL || g_atom_motif_hints == 0) return;
    NsoarMotifHints hints;
    hints.flags = 2; /* MWM_HINTS_DECORATIONS */
    hints.decorations = frameless ? 0 : 1;
    p_XChangeProperty(g_x11_dpy, w->win, g_atom_motif_hints, g_atom_motif_hints, 32,
                      0 /* PropModeReplace */, (const unsigned char*)&hints, 2);
    if (p_XFlush != NULL) p_XFlush(g_x11_dpy);
}

int64_t nsoar_soar_window_create_full(const char* title, int64_t w, int64_t h, int64_t flags,
                                      int64_t x, int64_t y, int64_t minw, int64_t minh,
                                      int64_t maxw, int64_t maxh)
{
    if (!nsoar_soar_x11_load()) return 0;
    if (g_x11_dpy == NULL) {
        g_x11_dpy = p_XOpenDisplay(NULL);
        if (g_x11_dpy == NULL) return 0;
    }
    nsoar_soar_x11_atoms();
    int slot = -1;
    for (int i = 0; i < NSOAR_SOAR_MAX_WINDOWS; i++) {
        if (g_soar_x11_windows[i].win == 0) {
            slot = i;
            break;
        }
    }
    if (slot < 0) return 0;
    NsoarSoarX11Window* win = &g_soar_x11_windows[slot];
    memset(win, 0, sizeof(*win));
    win->width = w;
    win->height = h;
    win->x = (x >= 0) ? x : 0;
    win->y = (y >= 0) ? y : 0;
    win->framed = (flags & 1) ? 1 : 0;
    win->resizable = (flags & 2) ? 1 : 0;
    win->minw = minw; win->minh = minh; win->maxw = maxw; win->maxh = maxh;

    int scr = p_XDefaultScreen(g_x11_dpy);
    unsigned long root = p_XRootWindow(g_x11_dpy, scr);
    long mask = 1 | 2 | 4 | 8 | 64 /* Key press/release/button/motion */ |
                NSOAR_X_EXPOSURE | NSOAR_X_STRUCTURE_NOTIFY | NSOAR_X_FOCUS_CHANGE;

    unsigned long xw = 0;
    if (flags & 128) {
        /* 透明：32 位 TrueColor visual + 自建 colormap + XCreateWindow */
        NsoarXVisualInfo vi;
        memset(&vi, 0, sizeof(vi));
        int got = p_XMatchVisualInfo != NULL
                      ? p_XMatchVisualInfo(g_x11_dpy, scr, 32, 4 /* TrueColor */, &vi)
                      : 0;
        if (got && p_XCreateColormap != NULL && p_XCreateWindow != NULL) {
            unsigned long cmap = p_XCreateColormap(g_x11_dpy, root, vi.visual, 0 /* AllocNone */);
            NsoarXSetWindowAttributes attrs;
            memset(&attrs, 0, sizeof(attrs));
            attrs.colormap = cmap;
            attrs.border_pixel = 0;
            attrs.background_pixel = 0;
            attrs.event_mask = mask;
            xw = p_XCreateWindow(g_x11_dpy, root, (int)win->x, (int)win->y,
                                 (unsigned int)w, (unsigned int)h, 0, 32, 1 /* InputOutput */,
                                 vi.visual,
                                 NSOAR_X_CW_COLORMAP | NSOAR_X_CW_BORDER_PIXEL |
                                     NSOAR_X_CW_BACK_PIXEL | NSOAR_X_CW_EVENT_MASK,
                                 &attrs);
            if (xw != 0) {
                win->colormap = cmap;
                win->has_visual = 1;
                win->transparent = 1;
                win->visual = vi.visual;
            }
        }
    }
    if (xw == 0) {
        xw = p_XCreateSimpleWindow(g_x11_dpy, root, (int)win->x, (int)win->y,
                                   (unsigned int)w, (unsigned int)h, 0, 0, 0);
    }
    if (xw == 0) return 0;
    win->win = xw;
    p_XStoreName(g_x11_dpy, xw, title != NULL ? title : "");
    p_XSelectInput(g_x11_dpy, xw, mask);
    if (g_atom_wm_delete != 0 && p_XSetWMProtocols != NULL) {
        p_XSetWMProtocols(g_x11_dpy, xw, &g_atom_wm_delete, 1);
    }
    if (!(flags & 1)) {
        nsoar_soar_x11_set_frameless(win, 1);
    }
    if (flags & 4) {
        /* 置顶：_NET_WM_STATE_ABOVE 不在我们的 atom 表里 → 用 raise（弱）+ 记录 */
        if (p_XRaiseWindow != NULL) p_XRaiseWindow(g_x11_dpy, xw);
    }
    if (minw > 0 || maxw > 0) {
        NsoarXSizeHints sh;
        memset(&sh, 0, sizeof(sh));
        sh.flags = 0;
        if (minw > 0 && minh > 0) {
            sh.flags |= NSOAR_X_PMIN_SIZE;
            sh.min_width = (int)minw;
            sh.min_height = (int)minh;
        }
        if (maxw > 0 && maxh > 0) {
            sh.flags |= NSOAR_X_PMAX_SIZE;
            sh.max_width = (int)maxw;
            sh.max_height = (int)maxh;
        }
        if (sh.flags != 0 && p_XSetWMNormalHints != NULL) {
            p_XSetWMNormalHints(g_x11_dpy, xw, &sh);
        }
    }
    win->visible = 1;
    win->gc = p_XCreateGC(g_x11_dpy, xw, 0, NULL);
    if (flags & 8) win->visible = 0; /* 初始隐藏：不 map */
    if (win->visible) p_XMapWindow(g_x11_dpy, xw);
    p_XFlush(g_x11_dpy);
    if (flags & 64) {
        /* 居中：屏幕尺寸取 root 的几何 */
        unsigned long rroot = 0;
        int rx = 0, ry = 0;
        unsigned int rwid = 0, rhei = 0, rb = 0, rd = 0;
        if (p_XGetGeometry != NULL &&
            p_XGetGeometry(g_x11_dpy, root, &rroot, &rx, &ry, &rwid, &rhei, &rb, &rd)) {
            int nx = ((int)rwid - (int)w) / 2;
            int ny = ((int)rhei - (int)h) / 2;
            if (nx < 0) nx = 0;
            if (ny < 0) ny = 0;
            nsoar_soar_window_set_pos((int64_t)(slot + 1), nx, ny);
        }
    }
    if (flags & 16) {
        win->state = 2;
        nsoar_soar_x11_wm_state(win, g_atom_net_wm_state_max_vert,
                                g_atom_net_wm_state_max_horz, 1);
    } else if (flags & 32) {
        win->state = 1;
        if (p_XIconifyWindow != NULL) p_XIconifyWindow(g_x11_dpy, xw, scr);
        if (p_XFlush != NULL) p_XFlush(g_x11_dpy);
    }
    return (int64_t)(slot + 1);
}

void nsoar_soar_window_destroy(int64_t id)
{
    NsoarSoarX11Window* w = nsoar_soar_x11_get(id);
    if (w == NULL) return;
    if (w->ximage != NULL && p_XDestroyImage != NULL) {
        p_XDestroyImage(w->ximage);
        w->xbuf = NULL; /* XDestroyImage 已释放 data */
    }
    if (w->xbuf != NULL) free(w->xbuf);
    if (w->gc != NULL && p_XFreeGC != NULL) p_XFreeGC(g_x11_dpy, w->gc);
    if (w->win != 0 && p_XDestroyWindow != NULL) p_XDestroyWindow(g_x11_dpy, w->win);
    if (g_x11_dpy != NULL && p_XFlush != NULL) p_XFlush(g_x11_dpy);
    memset(w, 0, sizeof(*w));
}

/* 自绘标题栏拖动：EWMH 的 _NET_WM_MOVERESIZE 把「拖动窗口」交给窗管
 *（自己改坐标会跟窗管的平铺/吸附打架）。方向 8 = move。 */
void nsoar_soar_window_drag(int64_t id)
{
    NsoarSoarX11Window* w = nsoar_soar_x11_get(id);
    if (w == NULL || w->win == 0 || g_x11_dpy == NULL) return;
    if (g_atom_net_wm_moveresize == 0 || p_XSendEvent == NULL) return;
    int scr = p_XDefaultScreen(g_x11_dpy);
    unsigned long root = p_XRootWindow(g_x11_dpy, scr);
    int rx = 0, ry = 0;
    if (p_XQueryPointer != NULL) {
        unsigned long rret = 0, cret = 0;
        int wx = 0, wy = 0;
        unsigned int mask = 0;
        p_XQueryPointer(g_x11_dpy, w->win, &rret, &cret, &rx, &ry, &wx, &wy, &mask);
    }
    unsigned char ev[192];
    memset(ev, 0, sizeof(ev));
    NsoarXClientMessage* cm = (NsoarXClientMessage*)ev;
    cm->type = 33;
    cm->window = w->win;
    cm->message_type = g_atom_net_wm_moveresize;
    cm->format = 32;
    cm->data[0] = rx;
    cm->data[1] = ry;
    cm->data[2] = 8; /* _NET_WM_MOVERESIZE_MOVE */
    cm->data[3] = 1; /* 左键 */
    cm->data[4] = 1; /* application */
    p_XSendEvent(g_x11_dpy, root, 0, NSOAR_X_SUBSTRUCTURE_REDIRECT | NSOAR_X_SUBSTRUCTURE_NOTIFY, ev);
    if (p_XFlush != NULL) p_XFlush(g_x11_dpy);
}

void nsoar_soar_window_set_title(int64_t id, const char* title)
{
    NsoarSoarX11Window* w = nsoar_soar_x11_get(id);
    if (w == NULL || w->win == 0) return;
    p_XStoreName(g_x11_dpy, w->win, title != NULL ? title : "");
    p_XFlush(g_x11_dpy);
}

int64_t nsoar_soar_window_x(int64_t id)
{
    NsoarSoarX11Window* w = nsoar_soar_x11_get(id);
    if (w == NULL || w->win == 0) return 0;
    if (p_XGetGeometry != NULL) {
        unsigned long rr = 0;
        int tx = 0, ty = 0;
        unsigned int gw = 0, gh = 0, gb = 0, gd = 0;
        if (p_XGetGeometry(g_x11_dpy, w->win, &rr, &tx, &ty, &gw, &gh, &gb, &gd)) {
            w->width = (int64_t)gw;
            w->height = (int64_t)gh;
        }
    }
    return w->x;
}

int64_t nsoar_soar_window_y(int64_t id)
{
    NsoarSoarX11Window* w = nsoar_soar_x11_get(id);
    if (w == NULL) return 0;
    return w->y;
}

int64_t nsoar_soar_window_state(int64_t id)
{
    NsoarSoarX11Window* w = nsoar_soar_x11_get(id);
    if (w == NULL) return 0;
    return w->state;
}

int64_t nsoar_soar_window_active(int64_t id)
{
    NsoarSoarX11Window* w = nsoar_soar_x11_get(id);
    if (w == NULL) return 0;
    return w->active;
}

int64_t nsoar_soar_window_visible(int64_t id)
{
    NsoarSoarX11Window* w = nsoar_soar_x11_get(id);
    if (w == NULL) return 0;
    return w->visible;
}

void nsoar_soar_window_set_pos(int64_t id, int64_t x, int64_t y)
{
    NsoarSoarX11Window* w = nsoar_soar_x11_get(id);
    if (w == NULL || w->win == 0) return;
    w->x = x; w->y = y;
    if (p_XMoveWindow != NULL) p_XMoveWindow(g_x11_dpy, w->win, (int)x, (int)y);
    if (p_XFlush != NULL) p_XFlush(g_x11_dpy);
}

void nsoar_soar_window_set_size(int64_t id, int64_t cw, int64_t ch)
{
    NsoarSoarX11Window* w = nsoar_soar_x11_get(id);
    if (w == NULL || w->win == 0 || cw <= 0 || ch <= 0) return;
    w->width = cw; w->height = ch;
    if (p_XResizeWindow != NULL) p_XResizeWindow(g_x11_dpy, w->win, (unsigned int)cw, (unsigned int)ch);
    if (p_XFlush != NULL) p_XFlush(g_x11_dpy);
}

void nsoar_soar_window_set_minmax(int64_t id, int64_t minw, int64_t minh, int64_t maxw, int64_t maxh)
{
    NsoarSoarX11Window* w = nsoar_soar_x11_get(id);
    if (w == NULL || w->win == 0) return;
    w->minw = minw; w->minh = minh; w->maxw = maxw; w->maxh = maxh;
    NsoarXSizeHints sh;
    memset(&sh, 0, sizeof(sh));
    sh.flags = 0;
    if (minw > 0 && minh > 0) {
        sh.flags |= NSOAR_X_PMIN_SIZE;
        sh.min_width = (int)minw;
        sh.min_height = (int)minh;
    }
    if (maxw > 0 && maxh > 0) {
        sh.flags |= NSOAR_X_PMAX_SIZE;
        sh.max_width = (int)maxw;
        sh.max_height = (int)maxh;
    }
    if (sh.flags != 0 && p_XSetWMNormalHints != NULL) {
        p_XSetWMNormalHints(g_x11_dpy, w->win, &sh);
        if (p_XFlush != NULL) p_XFlush(g_x11_dpy);
    }
}

void nsoar_soar_window_show(int64_t id)
{
    NsoarSoarX11Window* w = nsoar_soar_x11_get(id);
    if (w == NULL || w->win == 0) return;
    if (p_XMapWindow != NULL) p_XMapWindow(g_x11_dpy, w->win);
    if (p_XFlush != NULL) p_XFlush(g_x11_dpy);
    w->visible = 1;
}

void nsoar_soar_window_hide(int64_t id)
{
    NsoarSoarX11Window* w = nsoar_soar_x11_get(id);
    if (w == NULL || w->win == 0) return;
    if (p_XUnmapWindow != NULL) p_XUnmapWindow(g_x11_dpy, w->win);
    if (p_XFlush != NULL) p_XFlush(g_x11_dpy);
    w->visible = 0;
}

void nsoar_soar_window_minimize(int64_t id)
{
    NsoarSoarX11Window* w = nsoar_soar_x11_get(id);
    if (w == NULL || w->win == 0) return;
    int scr = p_XDefaultScreen(g_x11_dpy);
    if (p_XIconifyWindow != NULL) p_XIconifyWindow(g_x11_dpy, w->win, scr);
    if (p_XFlush != NULL) p_XFlush(g_x11_dpy);
    w->state = 1;
}

void nsoar_soar_window_maximize(int64_t id)
{
    NsoarSoarX11Window* w = nsoar_soar_x11_get(id);
    if (w == NULL || w->win == 0) return;
    w->state = 2;
    nsoar_soar_x11_wm_state(w, g_atom_net_wm_state_max_vert, g_atom_net_wm_state_max_horz, 1);
}

void nsoar_soar_window_restore(int64_t id)
{
    NsoarSoarX11Window* w = nsoar_soar_x11_get(id);
    if (w == NULL || w->win == 0) return;
    nsoar_soar_x11_wm_state(w, g_atom_net_wm_state_max_vert, g_atom_net_wm_state_max_horz, 0);
    nsoar_soar_x11_wm_state(w, g_atom_net_wm_state_hidden, 0, 0);
    if (p_XMapRaised != NULL) p_XMapRaised(g_x11_dpy, w->win);
    if (p_XFlush != NULL) p_XFlush(g_x11_dpy);
    w->state = 0;
    w->visible = 1;
}

void nsoar_soar_window_focus(int64_t id)
{
    NsoarSoarX11Window* w = nsoar_soar_x11_get(id);
    if (w == NULL || w->win == 0) return;
    if (p_XMapRaised != NULL) p_XMapRaised(g_x11_dpy, w->win);
    if (p_XSetInputFocus != NULL) p_XSetInputFocus(g_x11_dpy, w->win, 1, 0);
    if (p_XFlush != NULL) p_XFlush(g_x11_dpy);
}

void nsoar_soar_window_set_topmost(int64_t id, int64_t on)
{
    NsoarSoarX11Window* w = nsoar_soar_x11_get(id);
    if (w == NULL || w->win == 0) return;
    if (on && p_XRaiseWindow != NULL) p_XRaiseWindow(g_x11_dpy, w->win);
    if (p_XFlush != NULL) p_XFlush(g_x11_dpy);
}

void nsoar_soar_window_set_resizable(int64_t id, int64_t on)
{
    NsoarSoarX11Window* w = nsoar_soar_x11_get(id);
    if (w == NULL || w->win == 0) return;
    w->resizable = on ? 1 : 0;
    if (!on && p_XSetWMNormalHints != NULL) {
        /* 不可缩放：把 min=max=当前尺寸（窗管据此禁掉拖边） */
        NsoarXSizeHints sh;
        memset(&sh, 0, sizeof(sh));
        sh.flags = NSOAR_X_PMIN_SIZE | NSOAR_X_PMAX_SIZE;
        sh.min_width = (int)w->width;
        sh.min_height = (int)w->height;
        sh.max_width = (int)w->width;
        sh.max_height = (int)w->height;
        p_XSetWMNormalHints(g_x11_dpy, w->win, &sh);
        if (p_XFlush != NULL) p_XFlush(g_x11_dpy);
    } else if (on && p_XSetWMNormalHints != NULL) {
        /* 恢复可缩放：把 min/max 写回构造时声明的约束。**即使它们全是 0
         * 也要写**（flags 只有 0 → 清掉上一轮 set_resizable(false) 留下的
         * min=max=当前尺寸）——原实现走 set_minmax 在「min/max 全 0 时一条
         * 属性都不写」→ 关掉再开就再也拖不动了。 */
        NsoarXSizeHints sh;
        memset(&sh, 0, sizeof(sh));
        sh.flags = 0;
        if (w->minw > 0 && w->minh > 0) {
            sh.flags |= NSOAR_X_PMIN_SIZE;
            sh.min_width = (int)w->minw;
            sh.min_height = (int)w->minh;
        }
        if (w->maxw > 0 && w->maxh > 0) {
            sh.flags |= NSOAR_X_PMAX_SIZE;
            sh.max_width = (int)w->maxw;
            sh.max_height = (int)w->maxh;
        }
        p_XSetWMNormalHints(g_x11_dpy, w->win, &sh);
        if (p_XFlush != NULL) p_XFlush(g_x11_dpy);
    }
}

void nsoar_soar_window_set_transparent(int64_t id, int64_t on)
{
    NsoarSoarX11Window* w = nsoar_soar_x11_get(id);
    if (w == NULL || w->win == 0) return;
    /* X11 的透明度绑定在 visual 上（32 位 ARGB）→ 创建后无法切换。
     * 已用 32 位 visual 建的窗口：true；否则只能记录状态（无合成器也无效）。 */
    if (on) w->transparent = w->has_visual ? 1 : 0;
    else w->transparent = 0;
}

void nsoar_soar_window_fullscreen(int64_t id)
{
    NsoarSoarX11Window* w = nsoar_soar_x11_get(id);
    if (w == NULL || w->win == 0) return;
    w->state = 4;
    nsoar_soar_x11_wm_state(w, g_atom_net_wm_state_fullscreen, 0, 1);
}

void nsoar_soar_window_unfullscreen(int64_t id)
{
    NsoarSoarX11Window* w = nsoar_soar_x11_get(id);
    if (w == NULL || w->win == 0) return;
    w->state = 0;
    nsoar_soar_x11_wm_state(w, g_atom_net_wm_state_fullscreen, 0, 0);
}

void nsoar_soar_window_center(int64_t id)
{
    NsoarSoarX11Window* w = nsoar_soar_x11_get(id);
    if (w == NULL || w->win == 0 || p_XGetGeometry == NULL) return;
    int scr = p_XDefaultScreen(g_x11_dpy);
    unsigned long root = p_XRootWindow(g_x11_dpy, scr);
    unsigned long rroot = 0;
    int rx = 0, ry = 0;
    unsigned int rw = 0, rh = 0, rb = 0, rd = 0;
    if (!p_XGetGeometry(g_x11_dpy, root, &rroot, &rx, &ry, &rw, &rh, &rb, &rd)) return;
    int nx = ((int)rw - (int)w->width) / 2;
    int ny = ((int)rh - (int)w->height) / 2;
    if (nx < 0) nx = 0;
    if (ny < 0) ny = 0;
    nsoar_soar_window_set_pos(id, nx, ny);
}

int64_t nsoar_soar_window_width(int64_t id)
{
    NsoarSoarX11Window* w = nsoar_soar_x11_get(id);
    if (w == NULL) return 0;
    return w->width;
}

int64_t nsoar_soar_window_height(int64_t id)
{
    NsoarSoarX11Window* w = nsoar_soar_x11_get(id);
    if (w == NULL) return 0;
    return w->height;
}

int64_t nsoar_soar_window_poll_event(int64_t id)
{
    NsoarSoarX11Window* w = nsoar_soar_x11_get(id);
    if (w == NULL || w->win == 0) return 0;
    while (p_XPending(g_x11_dpy) > 0) {
        unsigned char evbuf[256];
        memset(evbuf, 0, sizeof(evbuf));
        p_XNextEvent(g_x11_dpy, evbuf);
        int type = *(int*)evbuf;
        /* 事件按窗口分派：多个 soar 窗口共用一个 Display，XNextEvent 取到的是
         * 所有窗口的事件。不过滤会把别的窗口的鼠标/键盘记到本窗口名下
         * （多窗口时全乱）。各事件的 window 字段偏移不同（实测 Xlib 布局）：
         *   绝大多数事件 window@32，但 ConfigureNotify 的 window@40
         *   （它 32 处是 event 窗口）。
         * 目标窗口不是轮询窗口时，把事件**放进那个窗口的队列**（它有自己
         * 的 poll 循环），而不是丢掉（否则那个窗口永远收不到）。 */
        unsigned long evwin = 0;
        if (type == 22) {
            evwin = *(unsigned long*)(evbuf + 40);   /* ConfigureNotify: window@40 */
        } else {
            /* Key/Button/Motion/Expose/Focus/ClientMessage：window@32 */
            evwin = *(unsigned long*)(evbuf + 32);
        }
        NsoarSoarX11Window* tgt = w;
        if (evwin != 0 && evwin != w->win) {
            tgt = NULL;
            for (int ti = 0; ti < NSOAR_SOAR_MAX_WINDOWS; ti++) {
                if (g_soar_x11_windows[ti].win == evwin) {
                    tgt = &g_soar_x11_windows[ti];
                    break;
                }
            }
            if (tgt == NULL) continue;  /* 不认识的窗口（X 自建/已销毁）：丢 */
        }
        if (type == 6) { /* MotionNotify: x@64 y@68 */
            int x = *(int*)(evbuf + 64);
            int y = *(int*)(evbuf + 68);
            nsoar_soar_x11_push(tgt, 1, x, y, 0, 0);
        } else if (type == 4 || type == 5) { /* ButtonPress / ButtonRelease */
            int x = *(int*)(evbuf + 64);
            int y = *(int*)(evbuf + 68);
            unsigned int b = *(unsigned int*)(evbuf + 84);
            int64_t mb = 1;
            if (b == 2) mb = 3;
            else if (b == 3) mb = 2;
            else if (b == 4) mb = 4;
            else if (b == 5) mb = 5;
            if (b == 4 || b == 5) {
                /* 滚轮：X11 把滚动编成 button 4（上）/5（下）按下 */
                if (type == 4) nsoar_soar_x11_push(tgt, 4, 0, 0, 0, b == 4 ? 1 : -1);
                continue;
            }
            nsoar_soar_x11_push(tgt, type == 4 ? 2 : 3, x, y, mb, 0);
        } else if (type == 2 || type == 3) { /* KeyPress / KeyRelease */
            unsigned int kc = *(unsigned int*)(evbuf + 84);
            nsoar_soar_x11_push(tgt, type == 2 ? 5 : 6, 0, 0, 0, (int64_t)kc);
            if (type == 2) {
                /* X11 keycode: 22 BackSpace, 36 Return, 9 Escape */
                if (kc == 22) nsoar_soar_x11_push(tgt, 10, 0, 0, 0, 0);
                else if (kc == 36) nsoar_soar_x11_push(tgt, 11, 0, 0, 0, 0);
                else if (kc == 9) nsoar_soar_x11_push(tgt, 12, 0, 0, 0, 0);
            }
            if (type == 2 && p_XLookupString != NULL) {
                char kbuf[16];
                memset(kbuf, 0, sizeof(kbuf));
                int kn = p_XLookupString((void*)evbuf, kbuf, 15, NULL, NULL);
                if (kn > 0) {
                    /* 解码第一个 UTF-8 码点（此前只取 1 字节：非 ASCII 输入变乱码） */
                    int len = 1;
                    unsigned char c0 = (unsigned char)kbuf[0];
                    if ((c0 & 0xE0) == 0xC0) len = 2;
                    else if ((c0 & 0xF0) == 0xE0) len = 3;
                    else if ((c0 & 0xF8) == 0xF0) len = 4;
                    if (len > kn) len = kn;
                    int64_t cp = 0;
                    if (len >= 4) cp = ((int64_t)(c0 & 0x07) << 18) | ((int64_t)(kbuf[1] & 0x3F) << 12) |
                           ((int64_t)(kbuf[2] & 0x3F) << 6) | (int64_t)(kbuf[3] & 0x3F);
                    else if (len == 3) cp = ((int64_t)(c0 & 0x0F) << 12) | ((int64_t)(kbuf[1] & 0x3F) << 6) |
                           (int64_t)(kbuf[2] & 0x3F);
                    else if (len == 2) cp = ((int64_t)(c0 & 0x1F) << 6) | (int64_t)(kbuf[1] & 0x3F);
                    else cp = (int64_t)c0;
                    if (cp >= 32) nsoar_soar_x11_push(tgt, 9, 0, 0, 0, cp);
                }
            }
        } else if (type == 9) { /* FocusIn → activate */
            tgt->active = 1;
            nsoar_soar_x11_push(tgt, 13, 0, 0, 0, 0);
        } else if (type == 10) { /* FocusOut → deactivate */
            tgt->active = 0;
            nsoar_soar_x11_push(tgt, 14, 0, 0, 0, 0);
        } else if (type == 22) { /* ConfigureNotify: x@48 y@52 width@56 height@60 */
            int nx = *(int*)(evbuf + 48);
            int ny = *(int*)(evbuf + 52);
            int ww = *(int*)(evbuf + 56);
            int hh = *(int*)(evbuf + 60);
            tgt->x = nx;
            tgt->y = ny;
            if (ww > 0 && hh > 0) {
                tgt->width = ww;
                tgt->height = hh;
            }
            nsoar_soar_x11_push(tgt, 7, 0, 0, 0, 0);
        } else if (type == 33) { /* ClientMessage（WM_DELETE_WINDOW） */
            NsoarXClientMessage* cm = (NsoarXClientMessage*)evbuf;
            if (cm->message_type == g_atom_wm_protocols && cm->data[0] == (long)g_atom_wm_delete) {
                tgt->closed = 1;
                nsoar_soar_x11_push(tgt, 8, 0, 0, 0, 0);
            }
        }
    }
    if (w->qhead != w->qtail) {
        w->last = w->q[w->qhead];
        w->qhead = (w->qhead + 1) % NSOAR_SOAR_QUEUE;
        return w->last.code;
    }
    return 0;
}

int64_t nsoar_soar_window_event_x(int64_t id)
{
    NsoarSoarX11Window* w = nsoar_soar_x11_get(id);
    if (w == NULL) return 0;
    return w->last.x;
}

int64_t nsoar_soar_window_event_y(int64_t id)
{
    NsoarSoarX11Window* w = nsoar_soar_x11_get(id);
    if (w == NULL) return 0;
    return w->last.y;
}

int64_t nsoar_soar_window_event_button(int64_t id)
{
    NsoarSoarX11Window* w = nsoar_soar_x11_get(id);
    if (w == NULL) return 0;
    return w->last.button;
}

int64_t nsoar_soar_window_event_key(int64_t id)
{
    NsoarSoarX11Window* w = nsoar_soar_x11_get(id);
    if (w == NULL) return 0;
    return w->last.key;
}

int64_t nsoar_soar_window_is_closed(int64_t id)
{
    NsoarSoarX11Window* w = nsoar_soar_x11_get(id);
    if (w == NULL) return 1;
    return w->closed;
}

/* 提交一帧 RGBA8888 位图：转 BGRX（或 BGRA：32 位 visual）后用 XPutImage。 */
void nsoar_soar_window_present(int64_t id, const void* pixels, int64_t w, int64_t h)
{
    NsoarSoarX11Window* win = nsoar_soar_x11_get(id);
    if (win == NULL || win->win == 0 || pixels == NULL) return;
    if (w <= 0 || h <= 0) return;
    if (win->ximage == NULL || win->img_w != w || win->img_h != h) {
        if (win->ximage != NULL) {
            p_XDestroyImage(win->ximage);
            win->ximage = NULL;
            win->xbuf = NULL;
        }
        if (win->xbuf != NULL) free(win->xbuf);
        win->xbuf = (unsigned char*)malloc((size_t)w * (size_t)h * 4);
        if (win->xbuf == NULL) return;
        int scr = p_XDefaultScreen(g_x11_dpy);
        void* visual = p_XDefaultVisual(g_x11_dpy, scr);
        int depth = p_XDefaultDepth(g_x11_dpy, scr);
        if (win->has_visual && win->visual != NULL) {
            /* 透明窗口必须用**窗口自己的 32 位 visual** 建 XImage：
             * 用 24 位默认 visual 建图再 XPutImage 到 32 位窗口 → BadMatch
             *（X 错误）或颜色/alpha 全错。 */
            visual = win->visual;
            depth = 32;
        }
        win->ximage = p_XCreateImage(g_x11_dpy, visual, (unsigned int)depth,
                                     2 /* ZPixmap */, 0, (char*)win->xbuf,
                                     (unsigned int)w, (unsigned int)h, 32,
                                     (int)(w * 4));
        if (win->ximage == NULL) return;
        win->img_w = w;
        win->img_h = h;
    }
    {
        const unsigned char* src = (const unsigned char*)pixels;
        unsigned char* dst = win->xbuf;
        size_t n = (size_t)w * (size_t)h;
        if (win->transparent) {
            /* 32 位 ARGB：合成器读的是**预乘 alpha**（与 Win32 分层窗口一致）
             * → 写 BGRA(premultiplied)。 */
            for (size_t i = 0; i < n; i++) {
                unsigned int a = src[i * 4 + 3];
                dst[i * 4 + 0] = (unsigned char)((src[i * 4 + 2] * a + 127) / 255);
                dst[i * 4 + 1] = (unsigned char)((src[i * 4 + 1] * a + 127) / 255);
                dst[i * 4 + 2] = (unsigned char)((src[i * 4 + 0] * a + 127) / 255);
                dst[i * 4 + 3] = (unsigned char)a;
            }
        } else {
            for (size_t i = 0; i < n; i++) {
                dst[i * 4 + 0] = src[i * 4 + 2];
                dst[i * 4 + 1] = src[i * 4 + 1];
                dst[i * 4 + 2] = src[i * 4 + 0];
                dst[i * 4 + 3] = 255;
            }
        }
    }
    p_XPutImage(g_x11_dpy, win->win, win->gc, win->ximage, 0, 0, 0, 0,
                (unsigned int)w, (unsigned int)h);
    p_XFlush(g_x11_dpy);
}

void nsoar_soar_sleep_ms(int64_t ms)
{
    if (ms <= 0) return;
    struct timespec ts;
    ts.tv_sec = (time_t)(ms / 1000);
    ts.tv_nsec = (long)((ms % 1000) * 1000000L);
    nanosleep(&ts, NULL);
}
