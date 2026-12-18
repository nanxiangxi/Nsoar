/* ============================================================================
 * rt_soar_win32.inc —— soar 平台后端：Windows（Win32）
 *
 * 由 rt_soar.inc 按平台 #include。约定（所有后端一致）：
 *   符号 nsoar_soar_window_*，事件编码 0..14 见 rt_soar.inc 顶部注释。
 *   flags: bit0 有头 | bit1 可缩放 | bit2 置顶 | bit3 初始隐藏 |
 *          bit4 初始最大化 | bit5 初始最小化 | bit6 居中 | bit7 透明
 * ========================================================================== */

#include <windows.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>


#define NSOAR_SOAR_MAX_WINDOWS 16
#define NSOAR_SOAR_QUEUE 256

typedef struct NsoarSoarEvent {
    int64_t code;
    int64_t x, y;
    int64_t button;
    int64_t key;
    int64_t w, h;
} NsoarSoarEvent;

typedef struct NsoarSoarWindow {
    HWND hwnd;
    int64_t width;
    int64_t height;
    int closed;
    int64_t minw, minh, maxw, maxh;
    int64_t state;   /* 0 normal 1 minimized 2 maximized 4 fullscreen 位 */
    int active;      /* 1 = 前台激活 */
    int visible;
    int focused;
    int framed;
    int resizable;
    int transparent;  /* 1 = 透明窗口（WS_EX_LAYERED + UpdateLayeredWindow） */
    int64_t restore_x, restore_y, restore_w, restore_h;
    NsoarSoarEvent q[NSOAR_SOAR_QUEUE];
    int qhead;
    int qtail;
    NsoarSoarEvent last;
} NsoarSoarWindow;

static NsoarSoarWindow g_soar_windows[NSOAR_SOAR_MAX_WINDOWS];
static int g_soar_class_registered = 0;

static NsoarSoarWindow* nsoar_soar_get(int64_t id)
{
    if (id < 1 || id > NSOAR_SOAR_MAX_WINDOWS) return NULL;
    return &g_soar_windows[id - 1];
}

static void nsoar_soar_push(NsoarSoarWindow* w, int64_t code,
                            int64_t x, int64_t y, int64_t button, int64_t key)
{
    int next = (w->qtail + 1) % NSOAR_SOAR_QUEUE;
    if (next == w->qhead) return; /* 队列满：丢弃最旧事件之外的新事件 */
    w->q[w->qtail].code = code;
    w->q[w->qtail].x = x;
    w->q[w->qtail].y = y;
    w->q[w->qtail].button = button;
    w->q[w->qtail].key = key;
    w->q[w->qtail].w = 0;
    w->q[w->qtail].h = 0;
    w->qtail = next;
}

static LRESULT CALLBACK nsoar_soar_wndproc(HWND hwnd, UINT msg, WPARAM wp, LPARAM lp)
{
    if (msg == WM_NCCREATE) {
        CREATESTRUCTW* cs = (CREATESTRUCTW*)lp;
        SetWindowLongPtrW(hwnd, GWLP_USERDATA, (LONG_PTR)cs->lpCreateParams);
        return TRUE;
    }
    NsoarSoarWindow* w = (NsoarSoarWindow*)GetWindowLongPtrW(hwnd, GWLP_USERDATA);
    if (w == NULL) return DefWindowProcW(hwnd, msg, wp, lp);

    switch (msg) {
    case WM_GETMINMAXINFO: {
        MINMAXINFO* mmi = (MINMAXINFO*)lp;
        if (w->minw > 0) mmi->ptMinTrackSize.x = (LONG)w->minw;
        if (w->minh > 0) mmi->ptMinTrackSize.y = (LONG)w->minh;
        if (w->maxw > 0) mmi->ptMaxTrackSize.x = (LONG)w->maxw;
        if (w->maxh > 0) mmi->ptMaxTrackSize.y = (LONG)w->maxh;
        return 0;
    }
    case WM_CLOSE:
        w->closed = 1;
        nsoar_soar_push(w, 8, 0, 0, 0, 0);
        return 0;
    case WM_ERASEBKGND:
        return 1;
    case WM_PAINT: {
        PAINTSTRUCT ps;
        BeginPaint(hwnd, &ps);
        EndPaint(hwnd, &ps);
        return 0;
    }
    case WM_MOUSEMOVE:
        nsoar_soar_push(w, 1, (int64_t)(short)LOWORD(lp), (int64_t)(short)HIWORD(lp), 0, 0);
        return 0;
    case WM_LBUTTONDOWN:
        nsoar_soar_push(w, 2, (int64_t)(short)LOWORD(lp), (int64_t)(short)HIWORD(lp), 1, 0);
        return 0;
    case WM_RBUTTONDOWN:
        nsoar_soar_push(w, 2, (int64_t)(short)LOWORD(lp), (int64_t)(short)HIWORD(lp), 2, 0);
        return 0;
    case WM_MBUTTONDOWN:
        nsoar_soar_push(w, 2, (int64_t)(short)LOWORD(lp), (int64_t)(short)HIWORD(lp), 3, 0);
        return 0;
    case WM_LBUTTONUP:
        nsoar_soar_push(w, 3, (int64_t)(short)LOWORD(lp), (int64_t)(short)HIWORD(lp), 1, 0);
        return 0;
    case WM_RBUTTONUP:
        nsoar_soar_push(w, 3, (int64_t)(short)LOWORD(lp), (int64_t)(short)HIWORD(lp), 2, 0);
        return 0;
    case WM_MBUTTONUP:
        nsoar_soar_push(w, 3, (int64_t)(short)LOWORD(lp), (int64_t)(short)HIWORD(lp), 3, 0);
        return 0;
    case WM_MOUSEWHEEL: {
        int64_t dy = (int64_t)((short)HIWORD(wp)) / 120;
        nsoar_soar_push(w, 4, 0, 0, 0, dy);
        return 0;
    }
    case WM_KEYDOWN:
        nsoar_soar_push(w, 5, 0, 0, 0, (int64_t)wp);
        if (wp == 8) nsoar_soar_push(w, 10, 0, 0, 0, 0);       /* VK_BACK */
        else if (wp == 13) nsoar_soar_push(w, 11, 0, 0, 0, 0); /* VK_RETURN */
        else if (wp == 27) nsoar_soar_push(w, 12, 0, 0, 0, 0); /* VK_ESCAPE */
        return 0;
    case WM_KEYUP:
        nsoar_soar_push(w, 6, 0, 0, 0, (int64_t)wp);
        return 0;
    case WM_CHAR:
        if (wp >= 32) nsoar_soar_push(w, 9, 0, 0, 0, (int64_t)wp);
        return 0;
    case WM_SIZE:
        w->width = (int64_t)(short)LOWORD(lp);
        w->height = (int64_t)(short)HIWORD(lp);
        /* state 同一个字段兼表 0 normal / 1 minimized / 2 maximized 与
         * 全屏位 4（fullscreen 置位，unfullscreen 要求它）。**不能无条件
         * 覆盖**：全屏期间 SetWindowPos 必然带来一次 WM_SIZE，把 4 抹掉后
         * unfullscreen 的 `if ((state & 4) == 0) return;` 就再也进不去 →
         * 全屏无法退出（样式/还原矩形都不恢复）。 */
        if ((w->state & 4) == 0) {
            if (wp == 2) w->state = 2;        /* SIZE_MAXIMIZED */
            else if (wp == 1) w->state = 1;   /* SIZE_MINIMIZED */
            else w->state = 0;
        }
        nsoar_soar_push(w, 7, 0, 0, 0, 0);
        w->q[w->qtail].w = w->width;
        w->q[w->qtail].h = w->height;
        return 0;
    case WM_ACTIVATE:
        w->active = (LOWORD(wp) != 0) ? 1 : 0;
        nsoar_soar_push(w, w->active ? 13 : 14, 0, 0, 0, 0);  /* 13 activate, 14 deactivate */
        return 0;
    case WM_SHOWWINDOW:
        w->visible = wp ? 1 : 0;
        return 0;
    default:
        return DefWindowProcW(hwnd, msg, wp, lp);
    }
}

static void nsoar_soar_register_class(void)
{
    if (g_soar_class_registered) return;
    WNDCLASSW wc;
    memset(&wc, 0, sizeof(wc));
    wc.style = CS_HREDRAW | CS_VREDRAW;
    wc.lpfnWndProc = nsoar_soar_wndproc;
    wc.hInstance = GetModuleHandleW(NULL);
    wc.hCursor = LoadCursorW(NULL, (LPCWSTR)(ULONG_PTR)32512);
    wc.hbrBackground = NULL;
    wc.lpszClassName = L"NsoarSoarWindow";
    RegisterClassW(&wc);
    g_soar_class_registered = 1;
}

int64_t nsoar_soar_window_create_full(const char* title, int64_t w, int64_t h, int64_t flags, int64_t x, int64_t y, int64_t minw, int64_t minh, int64_t maxw, int64_t maxh)
{
    nsoar_soar_register_class();
    int slot = -1;
    for (int i = 0; i < NSOAR_SOAR_MAX_WINDOWS; i++) {
        if (g_soar_windows[i].hwnd == NULL) {
            slot = i;
            break;
        }
    }
    if (slot < 0) return 0;
    NsoarSoarWindow* win = &g_soar_windows[slot];
    memset(win, 0, sizeof(*win));
    win->width = w;
    win->height = h;

    wchar_t wt[256];
    int n = MultiByteToWideChar(CP_UTF8, 0, title != NULL ? title : "", -1, wt, 255);
    if (n <= 0) wt[0] = 0;

    /* 窗口声明 flags：bit0 有头（系统默认装饰窗）| bit1 可缩放 | bit2 置顶。
     * 无头（flags&1==0）用 WS_POPUP，无系统标题栏/边框，标题栏/按钮由 soar 自绘。 */
    /* flags: bit0 有头（系统装饰）| bit1 可缩放 | bit2 置顶 | bit3 初始隐藏 */
    DWORD style = WS_POPUP;
    if (flags & 1) {
        style = WS_OVERLAPPEDWINDOW;
        if (!(flags & 2)) style &= ~(WS_THICKFRAME | WS_MAXIMIZEBOX);
    }
    if (!(flags & 8)) style |= WS_VISIBLE;
    DWORD exstyle = (flags & 4) ? WS_EX_TOPMOST : 0;
    if (flags & 128) exstyle |= WS_EX_LAYERED | WS_EX_TOOLWINDOW;
    int cw = (int)w, ch = (int)h;
    int cx = (x >= 0) ? (int)x : CW_USEDEFAULT;
    int cy = (y >= 0) ? (int)y : CW_USEDEFAULT;
    if (flags & 1) {
        RECT r;
        r.left = 0; r.top = 0; r.right = (LONG)w; r.bottom = (LONG)h;
        AdjustWindowRectEx(&r, style, FALSE, exstyle);
        cw = (int)(r.right - r.left);
        ch = (int)(r.bottom - r.top);
    }
    HWND hwnd = CreateWindowExW(exstyle, L"NsoarSoarWindow", wt, style,
                                cx, cy, cw, ch,
                                NULL, NULL, GetModuleHandleW(NULL), win);
    if (hwnd == NULL) return 0;
    win->hwnd = hwnd;
    win->minw = minw; win->minh = minh; win->maxw = maxw; win->maxh = maxh;
    win->visible = (flags & 8) ? 0 : 1;
    win->state = 0;
    win->active = 0;
    win->framed = (flags & 1) ? 1 : 0;
    win->resizable = (flags & 2) ? 1 : 0;
    win->transparent = (flags & 128) ? 1 : 0;
    SetWindowTextW(hwnd, wt);
    RECT cr;
    if (GetClientRect(hwnd, &cr)) {
        win->width = (int64_t)(cr.right - cr.left);
        win->height = (int64_t)(cr.bottom - cr.top);
    }
    if (!(flags & 8)) { ShowWindow(hwnd, SW_SHOW); UpdateWindow(hwnd); }
    if (flags & 16) { ShowWindow(hwnd, SW_SHOWMAXIMIZED); win->state = 2; }
    else if (flags & 32) { ShowWindow(hwnd, SW_SHOWMINIMIZED); win->state = 1; }
    if (flags & 64) {
        /* 居中：屏幕工作区居中 */
        int sw = GetSystemMetrics(0), sh = GetSystemMetrics(1);
        RECT wr;
        if (GetWindowRect(hwnd, &wr)) {
            int ww = (int)(wr.right - wr.left), wh = (int)(wr.bottom - wr.top);
            int nx = (sw - ww) / 2, ny = (sh - wh) / 2;
            if (nx < 0) nx = 0;
            if (ny < 0) ny = 0;
            SetWindowPos(hwnd, NULL, nx, ny, 0, 0, SWP_NOSIZE | SWP_NOZORDER | SWP_NOACTIVATE);
        }
    }
    return (int64_t)(slot + 1);
}

void nsoar_soar_window_destroy(int64_t id)
{
    NsoarSoarWindow* w = nsoar_soar_get(id);
    if (w == NULL) return;
    if (w->hwnd != NULL) DestroyWindow(w->hwnd);
    memset(w, 0, sizeof(*w));
}

void nsoar_soar_window_drag(int64_t id)
{
    NsoarSoarWindow* w = nsoar_soar_get(id);
    if (w == NULL || w->hwnd == NULL) return;
    ReleaseCapture();
    SendMessageW(w->hwnd, WM_NCLBUTTONDOWN, (WPARAM)2 /* HTCAPTION */, 0);
}

void nsoar_soar_window_set_title(int64_t id, const char* title)
{
    NsoarSoarWindow* w = nsoar_soar_get(id);
    if (w == NULL || w->hwnd == NULL) return;
    wchar_t wt[256];
    int n = MultiByteToWideChar(CP_UTF8, 0, title != NULL ? title : "", -1, wt, 255);
    if (n <= 0) wt[0] = 0;
    SetWindowTextW(w->hwnd, wt);
}


int64_t nsoar_soar_window_x(int64_t id)
{
    NsoarSoarWindow* w = nsoar_soar_get(id);
    if (w == NULL || w->hwnd == NULL) return 0;
    RECT r;
    if (!GetWindowRect(w->hwnd, &r)) return 0;
    POINT p; p.x = r.left; p.y = r.top;
    return (int64_t)p.x;
}

int64_t nsoar_soar_window_y(int64_t id)
{
    NsoarSoarWindow* w = nsoar_soar_get(id);
    if (w == NULL || w->hwnd == NULL) return 0;
    RECT r;
    if (!GetWindowRect(w->hwnd, &r)) return 0;
    return (int64_t)r.top;
}

int64_t nsoar_soar_window_state(int64_t id)
{
    NsoarSoarWindow* w = nsoar_soar_get(id);
    if (w == NULL) return 0;
    if ((w->state & 4) != 0) return 4;
    return w->state;
}

int64_t nsoar_soar_window_active(int64_t id)
{
    NsoarSoarWindow* w = nsoar_soar_get(id);
    if (w == NULL) return 0;
    return w->active;
}

int64_t nsoar_soar_window_visible(int64_t id)
{
    NsoarSoarWindow* w = nsoar_soar_get(id);
    if (w == NULL || w->hwnd == NULL) return 0;
    return IsWindowVisible(w->hwnd) ? 1 : 0;
}

void nsoar_soar_window_set_pos(int64_t id, int64_t x, int64_t y)
{
    NsoarSoarWindow* w = nsoar_soar_get(id);
    if (w == NULL || w->hwnd == NULL) return;
    SetWindowPos(w->hwnd, NULL, (int)x, (int)y, 0, 0, SWP_NOSIZE | SWP_NOZORDER | SWP_NOACTIVATE);
}

void nsoar_soar_window_set_size(int64_t id, int64_t cw, int64_t ch)
{
    NsoarSoarWindow* w = nsoar_soar_get(id);
    if (w == NULL || w->hwnd == NULL || cw <= 0 || ch <= 0) return;
    RECT r;
    r.left = 0; r.top = 0; r.right = (LONG)cw; r.bottom = (LONG)ch;
    AdjustWindowRectEx(&r, (DWORD)GetWindowLongPtrW(w->hwnd, GWL_STYLE), FALSE, (DWORD)GetWindowLongPtrW(w->hwnd, GWL_EXSTYLE));
    SetWindowPos(w->hwnd, NULL, 0, 0, (int)(r.right - r.left), (int)(r.bottom - r.top), SWP_NOMOVE | SWP_NOZORDER | SWP_NOACTIVATE);
    w->width = cw;
    w->height = ch;
}

void nsoar_soar_window_set_minmax(int64_t id, int64_t minw, int64_t minh, int64_t maxw, int64_t maxh)
{
    NsoarSoarWindow* w = nsoar_soar_get(id);
    if (w == NULL) return;
    w->minw = minw; w->minh = minh; w->maxw = maxw; w->maxh = maxh;
}

void nsoar_soar_window_show(int64_t id)
{
    NsoarSoarWindow* w = nsoar_soar_get(id);
    if (w == NULL || w->hwnd == NULL) return;
    ShowWindow(w->hwnd, SW_SHOW);
    w->visible = 1;
}

void nsoar_soar_window_hide(int64_t id)
{
    NsoarSoarWindow* w = nsoar_soar_get(id);
    if (w == NULL || w->hwnd == NULL) return;
    ShowWindow(w->hwnd, SW_HIDE);
    w->visible = 0;
}

void nsoar_soar_window_minimize(int64_t id)
{
    NsoarSoarWindow* w = nsoar_soar_get(id);
    if (w == NULL || w->hwnd == NULL) return;
    ShowWindow(w->hwnd, SW_MINIMIZE);
}

void nsoar_soar_window_maximize(int64_t id)
{
    NsoarSoarWindow* w = nsoar_soar_get(id);
    if (w == NULL || w->hwnd == NULL) return;
    ShowWindow(w->hwnd, SW_MAXIMIZE);
}

void nsoar_soar_window_restore(int64_t id)
{
    NsoarSoarWindow* w = nsoar_soar_get(id);
    if (w == NULL || w->hwnd == NULL) return;
    ShowWindow(w->hwnd, SW_RESTORE);
}

void nsoar_soar_window_focus(int64_t id)
{
    NsoarSoarWindow* w = nsoar_soar_get(id);
    if (w == NULL || w->hwnd == NULL) return;
    ShowWindow(w->hwnd, SW_SHOW);
    SetForegroundWindow(w->hwnd);
    SetFocus(w->hwnd);
}

void nsoar_soar_window_set_topmost(int64_t id, int64_t on)
{
    NsoarSoarWindow* w = nsoar_soar_get(id);
    if (w == NULL || w->hwnd == NULL) return;
    SetWindowPos(w->hwnd, on ? HWND_TOPMOST : HWND_NOTOPMOST, 0, 0, 0, 0,
                 SWP_NOMOVE | SWP_NOSIZE | SWP_NOACTIVATE);
}

void nsoar_soar_window_set_transparent(int64_t id, int64_t on)
{
    NsoarSoarWindow* w = nsoar_soar_get(id);
    if (w == NULL || w->hwnd == NULL) return;
    w->transparent = on ? 1 : 0;
    LONG_PTR ex = GetWindowLongPtrW(w->hwnd, GWL_EXSTYLE);
    if (on) ex |= (WS_EX_LAYERED | WS_EX_TOOLWINDOW);
    else ex &= ~(LONG_PTR)(WS_EX_LAYERED | WS_EX_TOOLWINDOW);
    SetWindowLongPtrW(w->hwnd, GWL_EXSTYLE, ex);
    SetWindowPos(w->hwnd, NULL, 0, 0, 0, 0, SWP_NOMOVE | SWP_NOSIZE | SWP_NOZORDER | SWP_FRAMECHANGED);
}

void nsoar_soar_window_fullscreen(int64_t id)
{
    NsoarSoarWindow* w = nsoar_soar_get(id);
    if (w == NULL || w->hwnd == NULL) return;
    /* 记录还原尺寸（首次进入全屏） */
    if ((w->state & 4) == 0) {
        RECT wr;
        if (GetWindowRect(w->hwnd, &wr)) {
            w->restore_x = (int64_t)wr.left;
            w->restore_y = (int64_t)wr.top;
            w->restore_w = (int64_t)(wr.right - wr.left);
            w->restore_h = (int64_t)(wr.bottom - wr.top);
        }
    }
    MONITORINFO mi;
    mi.cbSize = sizeof(mi);
    if (GetMonitorInfoW(MonitorFromWindow(w->hwnd, 2 /* MONITOR_DEFAULTTONEAREST */), &mi)) {
        SetWindowLongPtrW(w->hwnd, GWL_STYLE, (LONG_PTR)(WS_POPUP | WS_VISIBLE));
        SetWindowPos(w->hwnd, HWND_TOP, mi.rcMonitor.left, mi.rcMonitor.top,
                     mi.rcMonitor.right - mi.rcMonitor.left,
                     mi.rcMonitor.bottom - mi.rcMonitor.top, SWP_FRAMECHANGED);
    }
    w->state = 4; /* fullscreen 位 */
}

void nsoar_soar_window_unfullscreen(int64_t id)
{
    NsoarSoarWindow* w = nsoar_soar_get(id);
    if (w == NULL || w->hwnd == NULL) return;
    if ((w->state & 4) == 0) return;
    /* 恢复有头样式 */
    DWORD st = WS_POPUP;
    if (w->framed) st = WS_OVERLAPPEDWINDOW;
    if (w->resizable) st |= WS_THICKFRAME | WS_MAXIMIZEBOX;
    SetWindowLongPtrW(w->hwnd, GWL_STYLE, (LONG_PTR)(st | WS_VISIBLE));
    SetWindowPos(w->hwnd, NULL, (int)w->restore_x, (int)w->restore_y,
                 (int)w->restore_w, (int)w->restore_h, SWP_FRAMECHANGED);
    w->state = 0;
}

void nsoar_soar_window_center(int64_t id)
{
    NsoarSoarWindow* w = nsoar_soar_get(id);
    if (w == NULL || w->hwnd == NULL) return;
    int sw = GetSystemMetrics(0), sh = GetSystemMetrics(1);
    RECT wr;
    if (GetWindowRect(w->hwnd, &wr)) {
        int ww = (int)(wr.right - wr.left), wh = (int)(wr.bottom - wr.top);
        int nx = (sw - ww) / 2, ny = (sh - wh) / 2;
        if (nx < 0) nx = 0;
        if (ny < 0) ny = 0;
        SetWindowPos(w->hwnd, NULL, nx, ny, 0, 0, SWP_NOSIZE | SWP_NOZORDER | SWP_NOACTIVATE);
    }
}

void nsoar_soar_window_set_resizable(int64_t id, int64_t on)
{
    NsoarSoarWindow* w = nsoar_soar_get(id);
    if (w == NULL || w->hwnd == NULL) return;
    w->resizable = on ? 1 : 0;
    DWORD st = (DWORD)GetWindowLongPtrW(w->hwnd, GWL_STYLE);
    if (on) st |= (WS_THICKFRAME | WS_MAXIMIZEBOX);
    else st &= ~(DWORD)(WS_THICKFRAME | WS_MAXIMIZEBOX);
    SetWindowLongPtrW(w->hwnd, GWL_STYLE, (LONG_PTR)st);
    SetWindowPos(w->hwnd, NULL, 0, 0, 0, 0, SWP_NOMOVE | SWP_NOSIZE | SWP_NOZORDER | SWP_FRAMECHANGED);
}

int64_t nsoar_soar_window_width(int64_t id)
{
    NsoarSoarWindow* w = nsoar_soar_get(id);
    if (w == NULL) return 0;
    return w->width;
}

int64_t nsoar_soar_window_height(int64_t id)
{
    NsoarSoarWindow* w = nsoar_soar_get(id);
    if (w == NULL) return 0;
    return w->height;
}

int64_t nsoar_soar_window_poll_event(int64_t id)
{
    NsoarSoarWindow* w = nsoar_soar_get(id);
    if (w == NULL || w->hwnd == NULL) return 0;
    MSG msg;
    while (PeekMessageW(&msg, w->hwnd, 0, 0, PM_REMOVE)) {
        TranslateMessage(&msg);
        DispatchMessageW(&msg);
    }
    if (w->qhead != w->qtail) {
        w->last = w->q[w->qhead];
        w->qhead = (w->qhead + 1) % NSOAR_SOAR_QUEUE;
        w->last.h = w->height;
        return w->last.code;
    }
    return 0;
}

int64_t nsoar_soar_window_event_x(int64_t id)
{
    NsoarSoarWindow* w = nsoar_soar_get(id);
    if (w == NULL) return 0;
    return w->last.x;
}

int64_t nsoar_soar_window_event_y(int64_t id)
{
    NsoarSoarWindow* w = nsoar_soar_get(id);
    if (w == NULL) return 0;
    return w->last.y;
}

int64_t nsoar_soar_window_event_button(int64_t id)
{
    NsoarSoarWindow* w = nsoar_soar_get(id);
    if (w == NULL) return 0;
    return w->last.button;
}

int64_t nsoar_soar_window_event_key(int64_t id)
{
    NsoarSoarWindow* w = nsoar_soar_get(id);
    if (w == NULL) return 0;
    return w->last.key;
}

int64_t nsoar_soar_window_is_closed(int64_t id)
{
    NsoarSoarWindow* w = nsoar_soar_get(id);
    if (w == NULL) return 1;
    return w->closed;
}

/* 提交一帧 RGBA8888 位图（行优先，通道 R,G,B,A）到窗口。 */
void nsoar_soar_window_present(int64_t id, const void* pixels, int64_t w, int64_t h)
{
    NsoarSoarWindow* win = nsoar_soar_get(id);
    if (win == NULL || win->hwnd == NULL || pixels == NULL) return;
    if (w <= 0 || h <= 0) return;
    HDC hdc = GetDC(win->hwnd);
    if (hdc == NULL) return;
    BITMAPINFO bmi;
    memset(&bmi, 0, sizeof(bmi));
    bmi.bmiHeader.biSize = sizeof(BITMAPINFOHEADER);
    bmi.bmiHeader.biWidth = (LONG)w;
    bmi.bmiHeader.biHeight = -(LONG)h; /* top-down */
    bmi.bmiHeader.biPlanes = 1;
    bmi.bmiHeader.biBitCount = 32;
    bmi.bmiHeader.biCompression = BI_RGB;
    void* bits = NULL;
    HBITMAP hbm = CreateDIBSection(hdc, &bmi, DIB_RGB_COLORS, &bits, NULL, 0);
    if (hbm == NULL || bits == NULL) {
        if (hbm != NULL) DeleteObject(hbm);
        ReleaseDC(win->hwnd, hdc);
        return;
    }
    /* Canvas 是 RGBA 顺序；Win32 32 位 DIB 的内存布局是 BGRA（小端 0xAARRGGBB）→ 交换 R/B。 */
    {
        const unsigned char* src = (const unsigned char*)pixels;
        unsigned char* dst = (unsigned char*)bits;
        size_t n = (size_t)w * (size_t)h;
        for (size_t i = 0; i < n; i++) {
            dst[i * 4 + 0] = src[i * 4 + 2];
            dst[i * 4 + 1] = src[i * 4 + 1];
            dst[i * 4 + 2] = src[i * 4 + 0];
            dst[i * 4 + 3] = src[i * 4 + 3];
        }
    }
    HDC memdc = CreateCompatibleDC(hdc);
    if (win->transparent) {
        /* 必须先把 DIB 选进内存 DC，否则 UpdateLayeredWindow 的 HDC 没有位图
         * → 全黑（实测：透明窗口整个显示为纯黑）。 */
        if (memdc != NULL) SelectObject(memdc, hbm);
        /* 分层窗口：整帧用 UpdateLayeredWindow 提交（需要预乘 alpha） */
        unsigned char* pm = (unsigned char*)malloc((size_t)w * (size_t)h * 4);
        if (pm != NULL) {
            const unsigned char* src = (const unsigned char*)pixels;
            size_t n = (size_t)w * (size_t)h;
            for (size_t i = 0; i < n; i++) {
                unsigned int a = src[i * 4 + 3];
                /* 预乘：c * a / 255；DIB 是 BGRA */
                pm[i * 4 + 0] = (unsigned char)((src[i * 4 + 2] * a + 127) / 255);
                pm[i * 4 + 1] = (unsigned char)((src[i * 4 + 1] * a + 127) / 255);
                pm[i * 4 + 2] = (unsigned char)((src[i * 4 + 0] * a + 127) / 255);
                pm[i * 4 + 3] = (unsigned char)a;
            }
            /* 覆盖 DIB 的 bits（CreateDIBSection 的 bits 已按 BGRA 拷好）→ 直接用 premultiplied */
            memcpy(bits, pm, n * 4);
            free(pm);
        }
        POINT ptDst = {0, 0};
        SIZE sz = {(LONG)w, (LONG)h};
        POINT ptSrc = {0, 0};
        BLENDFUNCTION bf;
        bf.BlendOp = AC_SRC_OVER;
        bf.BlendFlags = 0;
        bf.SourceConstantAlpha = 255;
        bf.AlphaFormat = AC_SRC_ALPHA;
        RECT wr;
        if (GetWindowRect(win->hwnd, &wr)) { ptDst.x = wr.left; ptDst.y = wr.top; }
        UpdateLayeredWindow(win->hwnd, NULL, &ptDst, &sz, memdc, &ptSrc, 0, &bf, ULW_ALPHA);
        if (memdc != NULL) { DeleteDC(memdc); }
        DeleteObject(hbm);
        ReleaseDC(win->hwnd, hdc);
        return;
    }
    if (memdc != NULL) {
        HGDIOBJ old = SelectObject(memdc, hbm);
        BitBlt(hdc, 0, 0, (int)w, (int)h, memdc, 0, 0, SRCCOPY);
        SelectObject(memdc, old);
        DeleteDC(memdc);
    }
    DeleteObject(hbm);
    ReleaseDC(win->hwnd, hdc);
}

void nsoar_soar_sleep_ms(int64_t ms)
{
    if (ms > 0) Sleep((DWORD)ms);
}
