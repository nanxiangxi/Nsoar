/* ============================================================================
 * rt_soar.inc —— soar GUI 平台层（M3 最小实现：Win32 窗口 / 事件 / 帧缓冲提交）
 *
 * 由标准库 soar 的 intrinsic（platform.nsr：__soar_window_*）调用，
 * 符号名：nsoar_soar_*。
 *
 * 平台：Windows（Win32）、Linux（X11，dlopen libX11）；其它平台为空实现
 *（window_create 返回 0 → soar.Window.Valid()=false）。
 * 事件编码（nsoar_soar_window_poll_event 返回值）：
 *   0 none, 1 mouse_move, 2 mouse_down, 3 mouse_up, 4 wheel,
 *   5 key_down, 6 key_up, 7 resize, 8 close, 9 text_input（key = 字符码，
 *   UTF-8 单码点暂仅 ASCII）, 10 backspace, 11 enter, 12 escape
 * ========================================================================== */

#ifdef _WIN32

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
        if (wp == 2) w->state = 2;        /* SIZE_MAXIMIZED */
        else if (wp == 1) w->state = 1;   /* SIZE_MINIMIZED */
        else w->state = 0;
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

#else /* 非 Windows */

#if defined(__linux__) && !defined(__ANDROID__)

/* ---- Linux / X11 后端：dlopen("libX11.so.6") 动态解析，不需要编译期 X11 头 ---- */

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

int64_t nsoar_soar_window_create_full(const char* title, int64_t w, int64_t h, int64_t flags, int64_t x, int64_t y, int64_t minw, int64_t minh, int64_t maxw, int64_t maxh)
{
    (void)flags; (void)x; (void)y; (void)minw; (void)minh; (void)maxw; (void)maxh; /* X11：有头/无头暂时都按系统默认装饰；无头装饰待接入 */
    if (!nsoar_soar_x11_load()) return 0;
    if (g_x11_dpy == NULL) {
        g_x11_dpy = p_XOpenDisplay(NULL);
        if (g_x11_dpy == NULL) return 0;
    }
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

    int scr = p_XDefaultScreen(g_x11_dpy);
    unsigned long root = p_XRootWindow(g_x11_dpy, scr);
    unsigned long xw = p_XCreateSimpleWindow(g_x11_dpy, root, 0, 0,
                                             (unsigned int)w, (unsigned int)h,
                                             0, 0, 0);
    if (xw == 0) return 0;
    win->win = xw;
    p_XStoreName(g_x11_dpy, xw, title != NULL ? title : "");
    /* 掩码：KeyPress|KeyRelease|ButtonPress|ButtonRelease|PointerMotion|Exposure|StructureNotify */
    p_XSelectInput(g_x11_dpy, xw, 1 | 2 | 4 | 8 | 64 | 32768 | 131072);
    unsigned long wm_delete = p_XInternAtom(g_x11_dpy, "WM_DELETE_WINDOW", 0);
    if (wm_delete != 0 && p_XSetWMProtocols != NULL) {
        p_XSetWMProtocols(g_x11_dpy, xw, &wm_delete, 1);
    }
    win->x = (x >= 0) ? x : 0;
    win->y = (y >= 0) ? y : 0;
    win->visible = 1;
    win->gc = p_XCreateGC(g_x11_dpy, xw, 0, NULL);
    p_XMapWindow(g_x11_dpy, xw);
    p_XFlush(g_x11_dpy);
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

void nsoar_soar_window_drag(int64_t id)
{
    (void)id; /* X11 自绘标题栏拖动：待接入（XMoveWindow + 指针位置） */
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
    if (w == NULL) return 0;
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
    (void)id; (void)minw; (void)minh; (void)maxw; (void)maxh;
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
}

void nsoar_soar_window_restore(int64_t id)
{
    NsoarSoarX11Window* w = nsoar_soar_x11_get(id);
    if (w == NULL || w->win == 0) return;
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
    (void)id; (void)on;
}

void nsoar_soar_window_set_transparent(int64_t id, int64_t on)
{
    (void)id; (void)on; /* X11 透明需 32 位 visual + compositor，待接入 */
}

void nsoar_soar_window_fullscreen(int64_t id)
{
    NsoarSoarX11Window* w = nsoar_soar_x11_get(id);
    if (w == NULL || w->win == 0) return;
    w->state = 4;
}

void nsoar_soar_window_unfullscreen(int64_t id)
{
    NsoarSoarX11Window* w = nsoar_soar_x11_get(id);
    if (w == NULL || w->win == 0) return;
    w->state = 0;
}

void nsoar_soar_window_center(int64_t id)
{
    (void)id;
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
        if (type == 6) { /* MotionNotify: x@64 y@68 */
            int x = *(int*)(evbuf + 64);
            int y = *(int*)(evbuf + 68);
            nsoar_soar_x11_push(w, 1, x, y, 0, 0);
        } else if (type == 4 || type == 5) { /* ButtonPress / ButtonRelease */
            int x = *(int*)(evbuf + 64);
            int y = *(int*)(evbuf + 68);
            unsigned int b = *(unsigned int*)(evbuf + 84);
            int64_t mb = 1;
            if (b == 2) mb = 3;
            else if (b == 3) mb = 2;
            else if (b == 4) mb = 4;
            else if (b == 5) mb = 5;
            nsoar_soar_x11_push(w, type == 4 ? 2 : 3, x, y, mb, 0);
        } else if (type == 2 || type == 3) { /* KeyPress / KeyRelease */
            unsigned int kc = *(unsigned int*)(evbuf + 84);
            nsoar_soar_x11_push(w, type == 2 ? 5 : 6, 0, 0, 0, (int64_t)kc);
            if (type == 2) {
                /* X11 keycode: 22 BackSpace, 36 Return, 9 Escape */
                if (kc == 22) nsoar_soar_x11_push(w, 10, 0, 0, 0, 0);
                else if (kc == 36) nsoar_soar_x11_push(w, 11, 0, 0, 0, 0);
                else if (kc == 9) nsoar_soar_x11_push(w, 12, 0, 0, 0, 0);
            }
            if (type == 2 && p_XLookupString != NULL) {
                char kbuf[16];
                memset(kbuf, 0, sizeof(kbuf));
                int kn = p_XLookupString((void*)evbuf, kbuf, 15, NULL, NULL);
                if (kn > 0) {
                    unsigned char ch = (unsigned char)kbuf[0];
                    if (ch >= 32) nsoar_soar_x11_push(w, 9, 0, 0, 0, (int64_t)ch);
                }
            }
        } else if (type == 22) { /* ConfigureNotify: width@56 height@60 */
            int ww = *(int*)(evbuf + 56);
            int hh = *(int*)(evbuf + 60);
            if (ww > 0 && hh > 0) {
                w->width = ww;
                w->height = hh;
            }
            nsoar_soar_x11_push(w, 7, 0, 0, 0, 0);
        } else if (type == 33) { /* ClientMessage（WM_DELETE_WINDOW） */
            w->closed = 1;
            nsoar_soar_x11_push(w, 8, 0, 0, 0, 0);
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

/* 提交一帧 RGBA8888 位图：转 BGRX 后用 XPutImage 画到窗口。 */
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
        for (size_t i = 0; i < n; i++) {
            dst[i * 4 + 0] = src[i * 4 + 2];
            dst[i * 4 + 1] = src[i * 4 + 1];
            dst[i * 4 + 2] = src[i * 4 + 0];
            dst[i * 4 + 3] = src[i * 4 + 3];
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

#else /* 非 Windows 非 Linux：空实现（macOS Cocoa 待 M6） */

int64_t nsoar_soar_window_create_full(const char* title, int64_t w, int64_t h, int64_t flags, int64_t x, int64_t y, int64_t minw, int64_t minh, int64_t maxw, int64_t maxh)
{
    (void)title; (void)w; (void)h; (void)flags; (void)x; (void)y; (void)minw; (void)minh; (void)maxw; (void)maxh;
    return 0;
}
void nsoar_soar_window_destroy(int64_t id) { (void)id; }
void nsoar_soar_window_drag(int64_t id) { (void)id; }
void nsoar_soar_window_set_title(int64_t id, const char* title) { (void)id; (void)title; }
int64_t nsoar_soar_window_x(int64_t id) { (void)id; return 0; }
int64_t nsoar_soar_window_y(int64_t id) { (void)id; return 0; }
int64_t nsoar_soar_window_state(int64_t id) { (void)id; return 0; }
int64_t nsoar_soar_window_active(int64_t id) { (void)id; return 0; }
int64_t nsoar_soar_window_visible(int64_t id) { (void)id; return 0; }
void nsoar_soar_window_set_pos(int64_t id, int64_t x, int64_t y) { (void)id; (void)x; (void)y; }
void nsoar_soar_window_set_size(int64_t id, int64_t cw, int64_t ch) { (void)id; (void)cw; (void)ch; }
void nsoar_soar_window_set_minmax(int64_t id, int64_t minw, int64_t minh, int64_t maxw, int64_t maxh) { (void)id; (void)minw; (void)minh; (void)maxw; (void)maxh; }
void nsoar_soar_window_show(int64_t id) { (void)id; }
void nsoar_soar_window_hide(int64_t id) { (void)id; }
void nsoar_soar_window_minimize(int64_t id) { (void)id; }
void nsoar_soar_window_maximize(int64_t id) { (void)id; }
void nsoar_soar_window_restore(int64_t id) { (void)id; }
void nsoar_soar_window_focus(int64_t id) { (void)id; }
void nsoar_soar_window_set_topmost(int64_t id, int64_t on) { (void)id; (void)on; }
void nsoar_soar_window_set_resizable(int64_t id, int64_t on) { (void)id; (void)on; }
void nsoar_soar_window_set_transparent(int64_t id, int64_t on) { (void)id; (void)on; }
void nsoar_soar_window_fullscreen(int64_t id) { (void)id; }
void nsoar_soar_window_unfullscreen(int64_t id) { (void)id; }
void nsoar_soar_window_center(int64_t id) { (void)id; }
int64_t nsoar_soar_window_width(int64_t id) { (void)id; return 0; }
int64_t nsoar_soar_window_height(int64_t id) { (void)id; return 0; }
int64_t nsoar_soar_window_poll_event(int64_t id) { (void)id; return 0; }
int64_t nsoar_soar_window_event_x(int64_t id) { (void)id; return 0; }
int64_t nsoar_soar_window_event_y(int64_t id) { (void)id; return 0; }
int64_t nsoar_soar_window_event_button(int64_t id) { (void)id; return 0; }
int64_t nsoar_soar_window_event_key(int64_t id) { (void)id; return 0; }
int64_t nsoar_soar_window_is_closed(int64_t id) { (void)id; return 1; }
void nsoar_soar_window_present(int64_t id, const void* pixels, int64_t w, int64_t h)
{
    (void)id; (void)pixels; (void)w; (void)h;
}
void nsoar_soar_sleep_ms(int64_t ms) { (void)ms; }

#endif

#endif

int64_t nsoar_soar_window_create_ex(const char* title, int64_t w, int64_t h, int64_t flags)
{
    return nsoar_soar_window_create_full(title, w, h, flags, -1, -1, 0, 0, 0, 0);
}

/* 兼容旧入口：默认无头（flags = 0）。 */
int64_t nsoar_soar_window_create(const char* title, int64_t w, int64_t h)
{
    return nsoar_soar_window_create_ex(title, w, h, 0);
}
