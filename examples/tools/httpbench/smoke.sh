#!/usr/bin/env bash
# httpbench 冒烟：本地 HTTP / HTTPS / HTTP 代理三种路径，文本与 JSON 输出。
set -u
HERE="$(cd "$(dirname "$0")" && pwd)"
ROOT="$(cd "$HERE/../../.." && pwd)"
NSOAR="${NSOAR:-$ROOT/Nsoar/bin/nsoar.exe}"
[ -x "$NSOAR" ] || NSOAR="$ROOT/Nsoar/bin/nsoar"
[ -x "$NSOAR" ] || { echo "找不到编译器: $NSOAR" >&2; exit 1; }

TMP="$(mktemp -d)"
P1=$((20000 + RANDOM % 8000))
P2=$((30000 + RANDOM % 8000))
P3=$((40000 + RANDOM % 8000))
PIDS=""
cleanup() { for p in $PIDS; do kill "$p" 2>/dev/null; done; rm -rf "$TMP"; }
trap cleanup EXIT
start() { "$@" & PIDS="$PIDS $!"; }
fail() { echo "FAIL: $*" >&2; exit 1; }

"$NSOAR" build "$ROOT/examples/tools/httpbench" -o "$TMP/httpbench" || exit 1
"$NSOAR" build "$ROOT/examples/test/httpbench_server/main.nsr" -o "$TMP/server" || exit 1
"$NSOAR" build "$ROOT/examples/test/httpbench_tls_server/main.nsr" -o "$TMP/tlsserver" || exit 1
"$NSOAR" build "$ROOT/examples/test/httpbench_proxy/main.nsr" -o "$TMP/proxy" || exit 1

start "$TMP/server" -port "$P1"
sleep 1

# 多轮并发压测：曾因 http 的全局复用标志在 worker 间互相覆盖，
# 偶发关闭仍在使用的连接（net.Write 无效句柄）。多轮以稳定覆盖该路径。
for round in 1 2 3; do
    OUT="$("$TMP/httpbench" -url "http://127.0.0.1:$P1/" -n 200 -c 8)"
    echo "$OUT" | grep -q "^ok: 200$" || { echo "$OUT"; fail "明文第 $round 轮 ok != 200"; }
    echo "$OUT" | grep -q "^failed: 0$" || { echo "$OUT"; fail "明文第 $round 轮 failed != 0"; }
done
echo "plain stress: 3 rounds ok"

JSON="$("$TMP/httpbench" -url "http://127.0.0.1:$P1/" -n 50 -c 5 -json)"
echo "$JSON"
echo "$JSON" | grep -q '"ok":50' || fail "JSON ok != 50"
echo "$JSON" | grep -q '"failed":0' || fail "JSON failed != 0"

# --- HTTPS（自签证书 + -insecure） ---
KEY="$TMP/key.pem"
CERT="$TMP/cert.pem"
PFX="$TMP/cert.pfx"
TLS_OK=0
if command -v openssl >/dev/null 2>&1; then
    # 相对路径 + 子 shell：MSYS 的路径转换会破坏 Windows 原生 openssl 的
    # /tmp 与 -subj "/CN=..." 参数，切到临时目录后用相对名生成。
    if ( cd "$TMP" && MSYS_NO_PATHCONV=1 openssl req -x509 -newkey rsa:2048 -nodes \
        -keyout key.pem -out cert.pem -subj "/CN=localhost" -days 1 >/dev/null 2>&1 ); then
        TLS_OK=1
    fi
fi
if [ "$TLS_OK" = 1 ]; then
    PFXARG=""
    case "$(uname -s)" in
        MINGW*|MSYS*|CYGWIN*)
            ( cd "$TMP" && MSYS_NO_PATHCONV=1 openssl pkcs12 -export -out cert.pfx \
                -inkey key.pem -in cert.pem -passout pass: >/dev/null 2>&1 ) || fail "生成 PFX 失败"
            PFXARG="-pfx $PFX"
            ;;
    esac
    start "$TMP/tlsserver" -port "$P2" -cert "$CERT" -key "$KEY" $PFXARG
    sleep 1
    TOUT="$("$TMP/httpbench" -url "https://127.0.0.1:$P2/" -n 100 -c 4 -insecure)"
    echo "$TOUT"
    echo "$TOUT" | grep -q "^ok: 100$" || fail "HTTPS ok != 100"
    echo "$TOUT" | grep -q "^failed: 0$" || fail "HTTPS failed != 0"
else
    echo "HTTPS: openssl 不可用，跳过"
fi

# --- HTTP 代理（客户端连接复用，代理每请求新建上游连接） ---
start "$TMP/proxy" -port "$P3"
sleep 1
POUT="$("$TMP/httpbench" -url "http://127.0.0.1:$P1/" -n 100 -c 4 -proxy "http://127.0.0.1:$P3")"
echo "$POUT"
echo "$POUT" | grep -q "^ok: 100$" || fail "代理 ok != 100"
echo "$POUT" | grep -q "^failed: 0$" || fail "代理 failed != 0"

echo "httpbench smoke OK (http=$P1 tls=$P2 proxy=$P3)"
