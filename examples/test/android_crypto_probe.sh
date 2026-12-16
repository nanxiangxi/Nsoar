#!/usr/bin/env bash
# 探针：在 Android 模拟器/真机上检查系统里有哪些可用密码学运行库。
#
# 目的：决定 Android 的 TLS/AES 后端是「dlopen 系统库」（几乎零成本）
# 还是必须「纯 Nsoar 实现」（工作量大）。只输出事实，不做判断。
set -u
echo "=== 设备信息 ==="
adb shell getprop ro.build.version.sdk
adb shell getprop ro.product.cpu.abi

echo "=== 系统里是否存在 libssl / libcrypto ==="
for d in /system/lib64 /system/lib /vendor/lib64 /vendor/lib; do
	adb shell "ls -l $d/ 2>/dev/null | grep -E 'lib(ssl|crypto)'" | sed "s|^|$d: |"
done

echo "=== 已加载模块中是否有 crypto ==="
adb shell "cat /proc/self/maps 2>/dev/null | grep -E 'lib(ssl|crypto)'" | head -5

echo "=== 关键符号是否可解析（dlopen 后用 dlsym 检查）==="
for sym in EVP_aes_128_gcm EVP_CIPHER_CTX_new SSL_CTX_new TLS_client_method; do
	# 用 system 的 libc dlopen 无法直接测符号，这里只列出库里的导出符号
	found=0
	for lib in /system/lib64/libcrypto.so /system/lib64/libssl.so; do
		if adb shell "test -f $lib" 2>/dev/null; then
			if adb shell "grep -c $sym $lib 2>/dev/null || true" | grep -qv '^0$'; then
				echo "  $sym -> $lib (字符串命中)"
				found=1
			fi
		fi
	done
	[ $found -eq 0 ] && echo "  $sym -> 未定位"
done
echo "=== 探针结束 ==="
