package hostplat

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// makeSDK 构造一个最小可用的假 SDK 目录树。
// 不传 rels 时直接在 root 下建 include/（模拟 macOS 的 *.sdk 布局）。
func makeSDK(t *testing.T, root string, rels ...string) {
	t.Helper()
	if len(rels) == 0 {
		rels = []string{"."}
	}
	for _, rel := range rels {
		dir := root
		if rel != "." {
			dir = filepath.Join(root, rel)
		}
		inc := filepath.Join(dir, "include")
		if err := os.MkdirAll(inc, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", inc, err)
		}
		if err := os.WriteFile(filepath.Join(inc, "stdio.h"), []byte("/* stub */\n"), 0o644); err != nil {
			t.Fatalf("write header: %v", err)
		}
	}
}

// TestResolveNDKFromEnv 验证 Android NDK 的标准布局能被识别。
func TestResolveNDKFromEnv(t *testing.T) {
	ndk := t.TempDir()
	rel := filepath.Join("toolchains", "llvm", "prebuilt", androidHostTag(), "sysroot")
	makeSDK(t, ndk, rel)

	t.Setenv("ANDROID_NDK_HOME", ndk)
	// 清掉更高优先级的变量，避免宿主机环境保护性干扰
	t.Setenv("ANDROID_NDK_ROOT", "")
	t.Setenv("ANDROID_NDK", "")

	got, ok := ResolveSDKSysroot("android", "arm64", "aarch64-linux-android", "NSOAR_NDK")
	if !ok {
		t.Fatalf("未识别 NDK 布局（期望 %s）", filepath.Join(ndk, rel))
	}
	want := filepath.Join(ndk, rel)
	if got != want {
		t.Errorf("sysroot = %q，期望 %q", got, want)
	}
}

// TestResolveNDKExplicitEnv 验证 NSOAR_NDK 优先级最高。
func TestResolveNDKExplicitEnv(t *testing.T) {
	low := t.TempDir()
	makeSDK(t, low, filepath.Join("toolchains", "llvm", "prebuilt", androidHostTag(), "sysroot"))
	high := t.TempDir()
	makeSDK(t, high, filepath.Join("toolchains", "llvm", "prebuilt", androidHostTag(), "sysroot"))

	t.Setenv("ANDROID_NDK_HOME", low)
	t.Setenv("NSOAR_NDK", high)

	got, ok := ResolveSDKSysroot("android", "arm64", "aarch64-linux-android", "NSOAR_NDK")
	if !ok {
		t.Fatal("未解析到 sysroot")
	}
	if want := filepath.Join(high, "toolchains", "llvm", "prebuilt", androidHostTag(), "sysroot"); got != want {
		t.Errorf("sysroot = %q，期望 NSOAR_NDK 指向的那个 %q", got, want)
	}
}

// TestResolveNDKVersioned 验证安装根下按版本目录自动选取。
func TestResolveNDKVersioned(t *testing.T) {
	base := t.TempDir()
	rel := filepath.Join("toolchains", "llvm", "prebuilt", androidHostTag(), "sysroot")
	oldV := filepath.Join(base, "21.0.0")
	newV := filepath.Join(base, "26.1.10909125")
	makeSDK(t, oldV, rel)
	makeSDK(t, newV, rel)

	t.Setenv("ANDROID_NDK_HOME", base)
	t.Setenv("NSOAR_NDK", "")

	got, ok := ResolveSDKSysroot("android", "arm64", "aarch64-linux-android", "NSOAR_NDK")
	if !ok {
		t.Fatal("未在版本目录下找到 sysroot")
	}
	if want := filepath.Join(newV, rel); got != want {
		t.Errorf("sysroot = %q，期望取最高版本 %q", got, want)
	}
}

// TestResolveHarmonyOS 验证 HarmonyOS 的 native/sysroot 布局。
func TestResolveHarmonyOS(t *testing.T) {
	sdk := t.TempDir()
	makeSDK(t, sdk, filepath.Join("native", "sysroot"))

	t.Setenv("OHOS_NDK_HOME", sdk)
	got, ok := ResolveSDKSysroot("harmonyos", "arm64", "aarch64-unknown-linux-ohos", "NSOAR_OHOS_SDK")
	if !ok {
		t.Fatal("未识别 HarmonyOS SDK 布局")
	}
	if want := filepath.Join(sdk, "native", "sysroot"); got != want {
		t.Errorf("sysroot = %q，期望 %q", got, want)
	}
}

// TestResolveAppleSDK 验证 macOS SDK（*.sdk 目录本身就是 sysroot）。
func TestResolveAppleSDK(t *testing.T) {
	sdk := filepath.Join(t.TempDir(), "MacOSX14.0.sdk")
	makeSDK(t, sdk) // 直接在根下建 include/

	t.Setenv("NSOAR_MACOS_SDK", sdk)
	got, ok := ResolveSDKSysroot("darwin", "arm64", "aarch64-apple-darwin", "NSOAR_MACOS_SDK")
	if !ok {
		t.Fatal("未识别 Apple SDK 布局")
	}
	if got != sdk {
		t.Errorf("sysroot = %q，期望 %q", got, sdk)
	}
}

// TestResolveNDKUsrInclude 验证 NDK 的 FHS 布局（<root>/usr/include）被识别。
// 真机实测：NDK r27c 的 sysroot 下是 usr/include，没有顶层 include/。
func TestResolveNDKUsrInclude(t *testing.T) {
	ndk := t.TempDir()
	sys := filepath.Join(ndk, "toolchains", "llvm", "prebuilt", androidHostTag(), "sysroot")
	if err := os.MkdirAll(filepath.Join(sys, "usr", "include"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NSOAR_NDK", ndk)
	got, ok := ResolveSDKSysroot("android", "arm64", "aarch64-linux-android", "NSOAR_NDK")
	if !ok {
		t.Fatal("未识别 NDK 的 usr/include 布局")
	}
	if got != sys {
		t.Errorf("sysroot = %q，期望 %q", got, sys)
	}
}

// TestResolveMissing 验证找不到时返回 false（不能把无效路径当成 sysroot）。
func TestResolveMissing(t *testing.T) {
	empty := t.TempDir()
	t.Setenv("NSOAR_NDK", empty)
	t.Setenv("ANDROID_NDK_HOME", "")
	t.Setenv("ANDROID_NDK_ROOT", "")
	t.Setenv("ANDROID_NDK", "")
	if p, ok := ResolveSDKSysroot("android", "arm64", "aarch64-linux-android", "NSOAR_NDK"); ok {
		t.Errorf("空目录不应被当作 sysroot，得到 %q", p)
	}
}

// TestAndroidLinkFlags 验证 NDK 特有的链接参数（D318）。
// 真机实测：库在 sysroot/usr/lib/<arch>/<api>/，crt 靠 -B 找，
// compiler-rt 在 NDK 自带的 lib/clang/<ver>/lib/linux/。
func TestAndroidLinkFlags(t *testing.T) {
	ndk := t.TempDir()
	prebuilt := filepath.Join(ndk, "toolchains", "llvm", "prebuilt", androidHostTag())
	sys := filepath.Join(prebuilt, "sysroot")
	// API 目录：21 与 34，应取 34
	api34 := filepath.Join(sys, "usr", "lib", "aarch64-linux-android", "34")
	for _, d := range []string{
		filepath.Join(sys, "usr", "lib", "aarch64-linux-android", "21"),
		api34,
		filepath.Join(prebuilt, "lib", "clang", "18", "lib", "linux"),
	} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	flags := AndroidLinkFlags(sys, "aarch64-linux-android")
	if len(flags) == 0 {
		t.Fatal("AndroidLinkFlags 返回空")
	}
	joined := strings.Join(flags, " ")
	for _, want := range []string{
		"-L" + api34, // 最高 API 级别的库目录
		"-B" + api34, // crt 文件搜索目录
		"-resource-dir=" + filepath.Join(prebuilt, "lib", "clang", "18"),
		"-landroid",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("缺少 %q，实际: %s", want, joined)
		}
	}
	// 无 sysroot 时返回 nil
	if f := AndroidLinkFlags("", "aarch64-linux-android"); f != nil {
		t.Errorf("空 sysroot 应返回 nil，得到 %v", f)
	}
}

// TestHighestAPIDir 验证从多个 API 目录中挑最大的数字目录。
func TestHighestAPIDir(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"21", "34", "9", "33"} {
		os.MkdirAll(filepath.Join(dir, n), 0o755)
	}
	os.MkdirAll(filepath.Join(dir, "notanumber"), 0o755)
	if got := highestAPIDir(dir); got != "34" {
		t.Errorf("highestAPIDir = %q，期望 34", got)
	}
	if got := highestAPIDir(filepath.Join(dir, "missing")); got != "" {
		t.Errorf("不存在的目录应返回空，得到 %q", got)
	}
}

// TestHarmonyOSLinkFlags 锁定鸿蒙静态链接的关键参数：
//   - `-static`：产物必须自包含 OHOS libc（`__fd_chk` 等专有符号只在 OHOS
//     libc 里，动态链接到 Alpine musl 会 `Error relocating ... symbol not found`）；
//   - `-fuse-ld=<NDK 自带 ld.lld>`：OHOS 的 libc.a 是 LLVM 15 位码，宿主
//     clang-18 的 lld 读不了（实测 "Not an enum attribute"）；
//   - `-resource-dir=` / `--rtlib=compiler-rt`：NDK 没有 libgcc。
func TestHarmonyOSLinkFlags(t *testing.T) {
	ndk := t.TempDir()
	lld := filepath.Join(ndk, "llvm", "bin", "ld.lld")
	rd := filepath.Join(ndk, "llvm", "lib", "clang", "15")
	libDir := filepath.Join(ndk, "llvm", "lib", "aarch64-linux-ohos")
	for _, d := range []string{
		filepath.Dir(lld),
		filepath.Join(rd, "lib", "aarch64-linux-ohos"),
		libDir,
	} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(lld, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(libDir, "libunwind.a"), []byte("!"), 0o644); err != nil {
		t.Fatal(err)
	}

	flags := HarmonyOSLinkFlags(ndk, "aarch64-unknown-linux-ohos")
	if len(flags) == 0 {
		t.Fatal("HarmonyOSLinkFlags 返回空")
	}
	joined := strings.Join(flags, " ")
	for _, want := range []string{
		"-static",
		"-fuse-ld=" + lld,
		"-resource-dir=" + rd,
		"--rtlib=compiler-rt",
		"-L" + libDir,
		"-l:libunwind.a",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("缺少 %q，实际: %s", want, joined)
		}
	}
	// 没有 lld 时仍要给出 -static + resource-dir，只是不带 -fuse-ld。
	bare := t.TempDir()
	if err := os.MkdirAll(filepath.Join(bare, "llvm", "lib", "clang", "15", "lib", "aarch64-linux-ohos"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := ohosLld(bare); got != "" {
		t.Errorf("无 ld.lld 时 ohosLld 应返回空，得到 %q", got)
	}
	bj := strings.Join(HarmonyOSLinkFlags(bare, "aarch64-unknown-linux-ohos"), " ")
	if strings.Contains(bj, "-fuse-ld=") {
		t.Errorf("无 ld.lld 时不应带 -fuse-ld，实际: %s", bj)
	}
	if !strings.Contains(bj, "-static") {
		t.Errorf("无 ld.lld 时仍应 -static，实际: %s", bj)
	}
	// 空 ndk 返回 nil。
	if f := HarmonyOSLinkFlags("", "aarch64-unknown-linux-ohos"); f != nil {
		t.Errorf("空 ndk 应返回 nil，得到 %v", f)
	}
}
