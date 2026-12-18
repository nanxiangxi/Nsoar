/* ============================================================================
 * rt_soar.inc —— soar GUI 平台层入口（平台无关的契约 + 后端分发）
 *
 * 由标准库 soar 的 intrinsic（platform.nsr：__soar_window_*）调用，
 * 符号名：nsoar_soar_*。每个后端实现同一套符号，语义一致。
 *
 * 后端文件（同一目录，按目标平台由本文件的 #if 选择）：
 *   rt_soar_win32.inc   Windows（Win32）                       —— 完整
 *   rt_soar_x11.inc     Linux（X11，dlopen libX11）            —— 完整
 *   rt_soar_macos.inc   macOS（Cocoa，objc runtime，无 ObjC 源码）—— 完整
 *   rt_soar_surface.inc iOS / Android / HarmonyOS / 其它       —— 宿主注入表面
 *                        （移动端窗口属于宿主：系统把可绘制的 surface 交给
 *                          框架，框架往 surface 里提交帧；事件由粘合层推入）
 *
 * 统一事件编码（nsoar_soar_window_poll_event 返回值）：
 *   0 none, 1 mouse_move, 2 mouse_down, 3 mouse_up, 4 wheel,
 *   5 key_down, 6 key_up, 7 resize, 8 close, 9 text_input（key = 字符码）,
 *   10 backspace, 11 enter, 12 escape, 13 activate, 14 deactivate
 *
 * 统一 flags（nsoar_soar_window_create_full）：
 *   bit0 有头（系统装饰） | bit1 可缩放 | bit2 置顶 | bit3 初始隐藏
 *   bit4 初始最大化       | bit5 初始最小化 | bit6 居中 | bit7 透明
 *
 * 统一 state（nsoar_soar_window_state）：0 normal / 1 minimized /
 *   2 maximized / 4 fullscreen
 * ========================================================================== */

#if defined(_WIN32)

#include "rt_soar_win32.inc"

#elif defined(__APPLE__) && !defined(__ENVIRONMENT_IPHONE_OS_VERSION_MIN_REQUIRED__)

#include "rt_soar_macos.inc"

#elif defined(__linux__) && !defined(__ANDROID__) && !defined(__OHOS__)

#include "rt_soar_x11.inc"

#else

#include "rt_soar_surface.inc"

#endif

/* 兼容入口（所有后端通用）。 */

int64_t nsoar_soar_window_create_ex(const char* title, int64_t w, int64_t h, int64_t flags)
{
    return nsoar_soar_window_create_full(title, w, h, flags, -1, -1, 0, 0, 0, 0);
}

/* 旧入口：默认无头（flags = 0）。 */
int64_t nsoar_soar_window_create(const char* title, int64_t w, int64_t h)
{
    return nsoar_soar_window_create_ex(title, w, h, 0);
}
