/* ============================================================================
 * rt_soar.inc —— soar GUI 平台层入口：**剩余 C 后端**的分发
 *
 * 每个后端实现同一套符号 `nsoar_soar_*`（由 soar 的 intrinsic
 * `platform.nsr` 的 `__soar_window_*` 调用），语义一致。
 *
 * ⚠️ **Windows 与 Linux 已经不在这里了**，都迁到 Nsoar 自己写的平台层：
 *   · platform_win.nsr  + platform_win_bind.nsr  （//build: windows）
 *   · platform_x11.nsr  + platform_x11_bind.nsr  （//build: linux）
 *     两者用 `extern fn` 绑系统 API 或 dlopen(dlsym) + mem.call 实现。
 * D238 结论：窗口平台层是**算法层**（窗口表 / 事件环形队列 / 消息翻译 /
 * 像素提交），必须用 Nsoar 写，不得留在 C 运行时。
 * 以后 macOS / 移动端表面同样迁走后，本文件整体删除。
 *
 * 剩余后端（同一目录，按目标平台 #include）：
 *   rt_soar_macos.inc   macOS（Cocoa，objc runtime，无 ObjC 源码）—— 完整
 *   rt_soar_surface.inc iOS / Android / HarmonyOS / 其它       —— 宿主注入表面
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

#if defined(_WIN32) || (defined(__linux__) && !defined(__ANDROID__) && !defined(__OHOS__))

/* Windows / Linux：soar 平台层在 Nsoar 侧（platform_win.nsr / platform_x11.nsr）。
 * 本文件在这两个平台上不提供任何 nsoar_soar_* 符号 —— 少一段 C 就少一份
 * 「每加一个功能就往运行时加代码」。 */

#elif defined(__APPLE__) && !defined(__ENVIRONMENT_IPHONE_OS_VERSION_MIN_REQUIRED__)

#include "rt_soar_macos.inc"

#else

#include "rt_soar_surface.inc"

#endif

#if !defined(_WIN32) && !(defined(__linux__) && !defined(__ANDROID__) && !defined(__OHOS__))

/* 兼容入口（剩余 C 后端通用）。 */

int64_t nsoar_soar_window_create_ex(const char* title, int64_t w, int64_t h, int64_t flags)
{
    return nsoar_soar_window_create_full(title, w, h, flags, -1, -1, 0, 0, 0, 0);
}

/* 旧入口：默认无头（flags = 0）。 */
int64_t nsoar_soar_window_create(const char* title, int64_t w, int64_t h)
{
    return nsoar_soar_window_create_ex(title, w, h, 0);
}

#endif
