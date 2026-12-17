/* ============================================================================
 * rt_soar.inc —— soar GUI 平台层（M3 最小实现：Win32 窗口 / 事件 / 帧缓冲提交）
 *
 * 由标准库 soar 的 intrinsic（platform.nsr：__soar_window_*）调用，
 * 符号名：nsoar_soar_*。
 *
 * 非 Windows 平台暂时是空实现（window_create 返回 0 → soar.Window.Valid()=false）。
 * 事件编码（nsoar_soar_window_poll_event 返回值）：
 *   0 none, 1 mouse_move, 2 mouse_down, 3 mouse_up, 4 wheel,
 *   5 key_down, 6 key_up, 7 resize, 8 close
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
        return 0;
    case WM_KEYUP:
        nsoar_soar_push(w, 6, 0, 0, 0, (int64_t)wp);
        return 0;
    case WM_SIZE:
        w->width = (int64_t)(short)LOWORD(lp);
        w->height = (int64_t)(short)HIWORD(lp);
        nsoar_soar_push(w, 7, 0, 0, 0, 0);
        w->q[w->qtail].w = 0;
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

int64_t nsoar_soar_window_create(const char* title, int64_t w, int64_t h)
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

    DWORD style = WS_OVERLAPPEDWINDOW | WS_VISIBLE;
    RECT r;
    r.left = 0;
    r.top = 0;
    r.right = (LONG)w;
    r.bottom = (LONG)h;
    AdjustWindowRectEx(&r, style, FALSE, 0);
    HWND hwnd = CreateWindowExW(0, L"NsoarSoarWindow", wt, style,
                                CW_USEDEFAULT, CW_USEDEFAULT,
                                r.right - r.left, r.bottom - r.top,
                                NULL, NULL, GetModuleHandleW(NULL), win);
    if (hwnd == NULL) return 0;
    win->hwnd = hwnd;
    SetWindowTextW(hwnd, wt);
    RECT cr;
    if (GetClientRect(hwnd, &cr)) {
        win->width = (int64_t)(cr.right - cr.left);
        win->height = (int64_t)(cr.bottom - cr.top);
    }
    ShowWindow(hwnd, SW_SHOW);
    UpdateWindow(hwnd);
    return (int64_t)(slot + 1);
}

void nsoar_soar_window_destroy(int64_t id)
{
    NsoarSoarWindow* w = nsoar_soar_get(id);
    if (w == NULL) return;
    if (w->hwnd != NULL) DestroyWindow(w->hwnd);
    memset(w, 0, sizeof(*w));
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

#else /* 非 Windows：空实现（后续里程碑：X11 / Cocoa） */

int64_t nsoar_soar_window_create(const char* title, int64_t w, int64_t h)
{
    (void)title;
    (void)w;
    (void)h;
    return 0;
}
void nsoar_soar_window_destroy(int64_t id) { (void)id; }
void nsoar_soar_window_set_title(int64_t id, const char* title) { (void)id; (void)title; }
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
