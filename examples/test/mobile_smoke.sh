#!/usr/bin/env bash
# 移动端 smoke：交叉构建所有用例；可选在模拟器/真机运行并比对 stdout。
set -u
ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
NSOAR="${NSOAR:-$ROOT/Nsoar/bin/nsoar.exe}"
if [ ! -x "$NSOAR" ]; then NSOAR="$ROOT/Nsoar/bin/nsoar"; fi
if [ ! -x "$NSOAR" ]; then echo "找不到编译器: $NSOAR" >&2; exit 1; fi

TARGETS="${MOBILE_TARGETS:-android-arm64,ios-arm64,harmonyos-arm64}"
RUN_CMD="${MOBILE_RUN_CMD:-}"
TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT

sdk_ready() {
	case "$1" in
		android-*) for v in NSOAR_NDK ANDROID_NDK_HOME ANDROID_NDK_ROOT ANDROID_NDK; do [ -n "${!v:-}" ] && return 0; done ;;
		ios-*) for v in NSOAR_IOS_SDK SDKROOT; do [ -n "${!v:-}" ] && return 0; done ;;
		harmonyos-*) for v in NSOAR_OHOS_SDK OHOS_NDK_HOME HARMONYOS_SDK_HOME; do [ -n "${!v:-}" ] && return 0; done ;;
	esac
	return 1
}

pass=0; fail=0; skip=0
IFS=',' read -ra target_list <<< "$TARGETS"
for t in "${target_list[@]}"; do
	t=$(echo "$t" | tr -d ' ')
	if ! sdk_ready "$t"; then
		echo "SKIP $t (未设置 SDK 环境变量)"
		skip=$((skip+1))
		continue
	fi
	for src in "$ROOT"/examples/test/mobile_smoke/*.nsr; do
		name=$(basename "$src" .nsr)
		out="$TMP/${t}-${name}"
		build_log="$TMP/${t}-${name}.log"
		"$NSOAR" build --target "$t" -o "$out" "$src" >"$build_log" 2>&1
		rc=$?
		if [ "$name" = "tls_reject" ]; then
			# 仅在没有 TLS 后端的平台（Android/HarmonyOS）应被拒绝；
			# iOS SecureTransport 与桌面平台都有后端，允许构建。
			case "$t" in
			android-*|harmonyos-*)
				if [ $rc -eq 0 ]; then
					echo "FAIL(build) $t/$name: 期望被平台门禁拒绝，实际成功"
					fail=$((fail+1))
				elif ! grep -q "目标平台能力检查失败" "$build_log"; then
					echo "FAIL(diag) $t/$name: 缺少平台能力诊断"
					cat "$build_log" >&2
					fail=$((fail+1))
				else
					echo "ok $t/$name (compile-rejected)"
					pass=$((pass+1))
				fi
				;;
			*)
				echo "skip $t/$name (该平台有 TLS 后端，不做拒绝断言)"
				skip=$((skip+1))
				;;
			esac
			continue
		fi
		if [ $rc -ne 0 ]; then
			echo "FAIL(build) $t/$name"
			cat "$build_log" >&2
			fail=$((fail+1))
			continue
		fi
		if [ -n "$RUN_CMD" ]; then
			got=$(bash -c "$RUN_CMD \"$out\"" 2>&1)
			want=$(cat "$ROOT/examples/test/mobile_smoke/$name.expected")
			if [ "$got" != "$want" ]; then
				echo "FAIL(run) $t/$name: 期望 '$want'，得到 '$got'"
				fail=$((fail+1))
				continue
			fi
			echo "ok $t/$name (run)"
		else
			echo "ok $t/$name (build-only)"
		fi
		pass=$((pass+1))
	done
done

echo "===== mobile smoke: $pass 通过, $fail 失败, $skip 跳过 ====="
[ $fail -eq 0 ]
