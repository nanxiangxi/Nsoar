/* ============================================================================
 * rt_soar_surface.inc —— soar 平台后端：宿主注入表面（移动端 / 其它平台）
 *
 * 适用于：iOS、Android、HarmonyOS，以及任何没有「自由窗口」概念或没写专门
 * 后端的平台（freebsd…）。移动端的窗口属于系统（UIWindow / Activity /
 * XComponent），应用拿到的是一块可绘制的表面（surface）——所以本后端**不创建
 * 原生窗口**，而是等粘合层把表面交进来：
 *
 *   // 粘合层（宿主 App 的 C / ObjC / Java / ArkTS 侧，由应用开发者提供）
 *   int64_t id = nsoar_soar_surface_attach(width, height);       // 建一个窗口槽位
 *   nsoar_soar_surface_set_buffer(id, pixels, stride);           // 交像素缓冲
 *   nsoar_soar_surface_push(id, code, x, y, button, key, w, h);  // 推一个事件
 *   nsoar_soar_surface_detach(id);                               // 表面销毁
 *
 * 之后 soar 的窗口 API 全部照常工作：
 *   · present 把画布像素写进宿主缓冲（带格式转换：BGRA 还是 RGBA 由粘合层自定，
 *     默认 RGBA8888 直拷；`surface_set_format(id, bgra?)` 可切）；
 *   · set_size / width / height 反映粘合层报告的尺寸；
 *   · show / hide / minimize / … 记录状态,由粘合层读取（surface_state）。
 *
 * 为什么这样设计：移动端没有「无边框窗口」「置顶」「居中」这类桌面语义，硬做
 * 只会得到一堆假实现；把「窗口」收敛成「宿主给的表面 + 宿主推的事件」，能保住
 * 语义诚实（写进文档的能力矩阵该标「宿主决定」就标），也不影响 Nsoar 侧
 * view!/CSS/Canvas 的全套代码原样复用。
 * ========================================================================== */

#include <stdint.h>
#include <stdlib.h>
#include <string.h>
#include <time.h>

#define NSOAR_SOAR_MAX_WINDOWS 16
#define NSOAR_SOAR_QUEUE 256

typedef struct NsoarSoarSurfaceEvent {
    int64_t code;
    int64_t x, y;
    int64_t button;
    int64_t key;
    int64_t w, h;
} NsoarSoarSurfaceEvent;

typedef struct NsoarSoarSurfaceWindow {
    int used;
    void* buffer;          /* 宿主像素缓冲（RGBA8888） */
    int64_t width;
    int64_t height;
    int64_t stride;        /* 字节/行；0 表示 width*4 */
    int bgra;
    int64_t state;
    int64_t active;
    int64_t visible;
    int closed;
    int64_t flags;
    NsoarSoarSurfaceEvent q[NSOAR_SOAR_QUEUE];
    int qhead;
    int qtail;
    NsoarSoarSurfaceEvent last;
} NsoarSoarSurfaceWindow;

static NsoarSoarSurfaceWindow g_soar_surface_windows[NSOAR_SOAR_MAX_WINDOWS];

static NsoarSoarSurfaceWindow* nsoar_soar_surface_get(int64_t id)
{
    if (id < 1 || id > NSOAR_SOAR_MAX_WINDOWS) return NULL;
    return &g_soar_surface_windows[id - 1];
}

static void nsoar_soar_surface_push_raw(NsoarSoarSurfaceWindow* w, int64_t code,
                                        int64_t x, int64_t y, int64_t button,
                                        int64_t key, int64_t ww, int64_t hh)
{
    int next = (w->qtail + 1) % NSOAR_SOAR_QUEUE;
    if (next == w->qhead) return;
    w->q[w->qtail].code = code;
    w->q[w->qtail].x = x;
    w->q[w->qtail].y = y;
    w->q[w->qtail].button = button;
    w->q[w->qtail].key = key;
    w->q[w->qtail].w = ww;
    w->q[w->qtail].h = hh;
    w->qtail = next;
}

/* ---- 粘合层 API（宿主侧调用） ---------------------------------------------- */

/* nsoar_soar_surface_attach(w, h)：分配一个窗口槽位（不动任何原生窗口）。
 * 返回 soar 侧的窗口 id（>0），失败返回 0。 */
int64_t nsoar_soar_surface_attach(int64_t w, int64_t h)
{
    for (int i = 0; i < NSOAR_SOAR_MAX_WINDOWS; i++) {
        if (!g_soar_surface_windows[i].used) {
            NsoarSoarSurfaceWindow* win = &g_soar_surface_windows[i];
            memset(win, 0, sizeof(*win));
            win->used = 1;
            win->width = w > 0 ? w : 1;
            win->height = h > 0 ? h : 1;
            win->visible = 1;
            return (int64_t)(i + 1);
        }
    }
    return 0;
}

/* nsoar_soar_surface_set_buffer(id, pixels, stride)：交一块 RGBA8888 像素缓冲。
 * stride 为 0 时按 width*4。缓冲生命周期由宿主负责（应覆盖整个窗口期）。 */
void nsoar_soar_surface_set_buffer(int64_t id, void* pixels, int64_t stride)
{
    NsoarSoarSurfaceWindow* w = nsoar_soar_surface_get(id);
    if (w == NULL) return;
    w->buffer = pixels;
    w->stride = stride;
}

/* nsoar_soar_surface_set_format(id, bgra)：1 = 宿主缓冲是 BGRA（如 Windows/Android
 * 的常见排列），0 = RGBA（默认）。 */
void nsoar_soar_surface_set_format(int64_t id, int64_t bgra)
{
    NsoarSoarSurfaceWindow* w = nsoar_soar_surface_get(id);
    if (w == NULL) return;
    w->bgra = bgra ? 1 : 0;
}

/* nsoar_soar_surface_resize(id, w, h)：宿主报告表面尺寸变化（旋转/分屏）。
 * 会入队一个 resize 事件（code 7），并更新 width/height。 */
void nsoar_soar_surface_resize(int64_t id, int64_t w, int64_t h)
{
    NsoarSoarSurfaceWindow* win = nsoar_soar_surface_get(id);
    if (win == NULL || !win->used) return;
    if (w <= 0 || h <= 0) return;
    win->width = w;
    win->height = h;
    nsoar_soar_surface_push_raw(win, 7, 0, 0, 0, 0, w, h);
}

/* nsoar_soar_surface_push(id, code, x, y, button, key, w, h)：推一个事件。
 * code 用统一编码（1 move / 2 down / 3 up / 4 wheel / 5 key_down / 6 key_up /
 * 7 resize / 8 close / 9 text_input / 10 backspace / 11 enter / 12 escape /
 * 13 activate / 14 deactivate）。 */
void nsoar_soar_surface_push(int64_t id, int64_t code, int64_t x, int64_t y,
                             int64_t button, int64_t key, int64_t w, int64_t h)
{
    NsoarSoarSurfaceWindow* win = nsoar_soar_surface_get(id);
    if (win == NULL || !win->used) return;
    if (code == 8) win->closed = 1;
    else if (code == 13) win->active = 1;
    else if (code == 14) win->active = 0;
    else if (code == 7 && w > 0 && h > 0) { win->width = w; win->height = h; }
    nsoar_soar_surface_push_raw(win, code, x, y, button, key, w, h);
}

/* nsoar_soar_surface_detach(id)：表面销毁（窗口关闭）。 */
void nsoar_soar_surface_detach(int64_t id)
{
    NsoarSoarSurfaceWindow* w = nsoar_soar_surface_get(id);
    if (w == NULL) return;
    memset(w, 0, sizeof(*w));
}

/* nsoar_soar_surface_state(id)：粘合层读回窗口状态位（bit0 visible |
 * bit1 active | bit2 closed | bit3 fullscreen | bit4 maximized）。 */
int64_t nsoar_soar_surface_state(int64_t id)
{
    NsoarSoarSurfaceWindow* w = nsoar_soar_surface_get(id);
    if (w == NULL) return 0;
    int64_t s = 0;
    if (w->visible) s |= 1;
    if (w->active) s |= 2;
    if (w->closed) s |= 4;
    if (w->state == 4) s |= 8;
    if (w->state == 2) s |= 16;
    return s;
}

/* ---- soar 窗口 API（与其它后端同名同义） --------------------------------- */

int64_t nsoar_soar_window_create_full(const char* title, int64_t w, int64_t h, int64_t flags,
                                      int64_t x, int64_t y, int64_t minw, int64_t minh,
                                      int64_t maxw, int64_t maxh)
{
    (void)title; (void)x; (void)y; (void)minw; (void)minh; (void)maxw; (void)maxh;
    int64_t id = nsoar_soar_surface_attach(w, h);
    if (id == 0) return 0;
    NsoarSoarSurfaceWindow* win = nsoar_soar_surface_get(id);
    win->flags = flags;
    if (flags & 8) win->visible = 0;       /* 初始隐藏由粘合层决定 */
    if (flags & 16) win->state = 2;        /* 初始最大化 */
    return id;
}

void nsoar_soar_window_destroy(int64_t id)
{
    nsoar_soar_surface_detach(id);
}

/* 无头窗口的拖动：移动端由宿主窗口系统负责（拖标题栏是桌面概念）。 */
void nsoar_soar_window_drag(int64_t id) { (void)id; }

void nsoar_soar_window_set_title(int64_t id, const char* title)
{
    (void)id; (void)title;   /* 移动端标题栏/应用名由宿主清单决定 */
}

int64_t nsoar_soar_window_x(int64_t id) { (void)id; return 0; }
int64_t nsoar_soar_window_y(int64_t id) { (void)id; return 0; }

int64_t nsoar_soar_window_state(int64_t id)
{
    NsoarSoarSurfaceWindow* w = nsoar_soar_surface_get(id);
    if (w == NULL) return 0;
    return w->state;
}

int64_t nsoar_soar_window_active(int64_t id)
{
    NsoarSoarSurfaceWindow* w = nsoar_soar_surface_get(id);
    if (w == NULL) return 0;
    return w->active;
}

int64_t nsoar_soar_window_visible(int64_t id)
{
    NsoarSoarSurfaceWindow* w = nsoar_soar_surface_get(id);
    if (w == NULL) return 0;
    return w->visible;
}

void nsoar_soar_window_set_pos(int64_t id, int64_t x, int64_t y) { (void)id; (void)x; (void)y; }

/* set_size：更新逻辑尺寸（画布会随之 Resize；真正的表面尺寸由宿主给）。 */
void nsoar_soar_window_set_size(int64_t id, int64_t cw, int64_t ch)
{
    NsoarSoarSurfaceWindow* w = nsoar_soar_surface_get(id);
    if (w == NULL || cw <= 0 || ch <= 0) return;
    w->width = cw;
    w->height = ch;
}

void nsoar_soar_window_set_minmax(int64_t id, int64_t minw, int64_t minh, int64_t maxw, int64_t maxh)
{
    (void)id; (void)minw; (void)minh; (void)maxw; (void)maxh;
}

void nsoar_soar_window_show(int64_t id)
{
    NsoarSoarSurfaceWindow* w = nsoar_soar_surface_get(id);
    if (w != NULL) w->visible = 1;
}

void nsoar_soar_window_hide(int64_t id)
{
    NsoarSoarSurfaceWindow* w = nsoar_soar_surface_get(id);
    if (w != NULL) w->visible = 0;
}

void nsoar_soar_window_minimize(int64_t id)
{
    NsoarSoarSurfaceWindow* w = nsoar_soar_surface_get(id);
    if (w != NULL) w->state = 1;
}

void nsoar_soar_window_maximize(int64_t id)
{
    NsoarSoarSurfaceWindow* w = nsoar_soar_surface_get(id);
    if (w != NULL) w->state = 2;
}

void nsoar_soar_window_restore(int64_t id)
{
    NsoarSoarSurfaceWindow* w = nsoar_soar_surface_get(id);
    if (w != NULL) { w->state = 0; w->visible = 1; }
}

void nsoar_soar_window_focus(int64_t id)
{
    NsoarSoarSurfaceWindow* w = nsoar_soar_surface_get(id);
    if (w != NULL) w->active = 1;
}

void nsoar_soar_window_set_topmost(int64_t id, int64_t on) { (void)id; (void)on; }
void nsoar_soar_window_set_resizable(int64_t id, int64_t on) { (void)id; (void)on; }
void nsoar_soar_window_set_transparent(int64_t id, int64_t on) { (void)id; (void)on; }

void nsoar_soar_window_fullscreen(int64_t id)
{
    NsoarSoarSurfaceWindow* w = nsoar_soar_surface_get(id);
    if (w != NULL) w->state = 4;
}

void nsoar_soar_window_unfullscreen(int64_t id)
{
    NsoarSoarSurfaceWindow* w = nsoar_soar_surface_get(id);
    if (w != NULL) w->state = 0;
}

void nsoar_soar_window_center(int64_t id) { (void)id; }

int64_t nsoar_soar_window_width(int64_t id)
{
    NsoarSoarSurfaceWindow* w = nsoar_soar_surface_get(id);
    if (w == NULL) return 0;
    return w->width;
}

int64_t nsoar_soar_window_height(int64_t id)
{
    NsoarSoarSurfaceWindow* w = nsoar_soar_surface_get(id);
    if (w == NULL) return 0;
    return w->height;
}

int64_t nsoar_soar_window_poll_event(int64_t id)
{
    NsoarSoarSurfaceWindow* w = nsoar_soar_surface_get(id);
    if (w == NULL || !w->used) return 0;
    if (w->qhead != w->qtail) {
        w->last = w->q[w->qhead];
        w->qhead = (w->qhead + 1) % NSOAR_SOAR_QUEUE;
        return w->last.code;
    }
    return 0;
}

/* 等事件：移动端没有「阻塞等宿主推事件」的入口（事件由粘合层 push 进来，
 * 无任何可等的句柄）→ 按 16ms 一档睡到有事件或超时；ms < 0 = 无限等。
 * **必须循环**：只睡一档就返回 0 的话，上层会当作「没事件」继续画下一帧
 * （= 60FPS 空转，与 WaitEvents 的目的相反）。
 * 返回 1 = 队列里有事件。 */
int64_t nsoar_soar_window_wait_events(int64_t id, int64_t ms)
{
    NsoarSoarSurfaceWindow* w = nsoar_soar_surface_get(id);
    if (w == NULL || !w->used) return 0;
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
    NsoarSoarSurfaceWindow* w = nsoar_soar_surface_get(id);
    if (w == NULL) return 0;
    return w->last.x;
}

int64_t nsoar_soar_window_event_y(int64_t id)
{
    NsoarSoarSurfaceWindow* w = nsoar_soar_surface_get(id);
    if (w == NULL) return 0;
    return w->last.y;
}

int64_t nsoar_soar_window_event_button(int64_t id)
{
    NsoarSoarSurfaceWindow* w = nsoar_soar_surface_get(id);
    if (w == NULL) return 0;
    return w->last.button;
}

int64_t nsoar_soar_window_event_key(int64_t id)
{
    NsoarSoarSurfaceWindow* w = nsoar_soar_surface_get(id);
    if (w == NULL) return 0;
    return w->last.key;
}

int64_t nsoar_soar_window_is_closed(int64_t id)
{
    NsoarSoarSurfaceWindow* w = nsoar_soar_surface_get(id);
    if (w == NULL || !w->used) return 1;
    return w->closed;
}

/* present：把 RGBA8888 画布像素写进宿主缓冲（默认 RGBA，可切 BGRA）。 */
void nsoar_soar_window_present(int64_t id, const void* pixels, int64_t w, int64_t h)
{
    NsoarSoarSurfaceWindow* win = nsoar_soar_surface_get(id);
    if (win == NULL || pixels == NULL || win->buffer == NULL) return;
    if (w <= 0 || h <= 0) return;
    size_t stride = (size_t)(win->stride > 0 ? win->stride : w * 4);
    const unsigned char* src = (const unsigned char*)pixels;
    unsigned char* dst = (unsigned char*)win->buffer;
    for (int64_t y = 0; y < h; y++) {
        unsigned char* row = dst + (size_t)y * stride;
        const unsigned char* s = src + (size_t)y * (size_t)w * 4;
        if (win->bgra) {
            for (int64_t x = 0; x < w; x++) {
                row[x * 4 + 0] = s[x * 4 + 2];
                row[x * 4 + 1] = s[x * 4 + 1];
                row[x * 4 + 2] = s[x * 4 + 0];
                row[x * 4 + 3] = s[x * 4 + 3];
            }
        } else {
            memcpy(row, s, (size_t)w * 4);
        }
    }
}

/* 移动端没有「阻塞式窗口消息循环」：直接睡（调度器/粘合层可另起线程推事件）。 */
void nsoar_soar_sleep_ms(int64_t ms)
{
    if (ms <= 0) return;
    struct timespec ts;
    ts.tv_sec = (time_t)(ms / 1000);
    ts.tv_nsec = (long)((ms % 1000) * 1000000L);
    nanosleep(&ts, NULL);
}
