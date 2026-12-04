#!/usr/bin/env bash
# =============================================================================
# tests/sync_admin_password_from_env_test.sh
# —— scripts/ops/sync-admin-password-from-env.sh 远端 python 主体的离线契约门
# =============================================================================
# 为什么要有这道门（判据纪律）：
#   · 被测主体此前【零覆盖】：deploy_seamless_state_machine_test.sh 用的假 ssh
#     （tests/lib/fake-remote-host.sh）只执行 `bash -c "$script"`、不转发 stdin ⇒
#     `ssh_run "… bash -s" <<'REMOTE'` 的远端脚本被整个丢弃 ⇒ 那道门从来没有执行过
#     本脚本的核心逻辑。
#   · 这条腿每次 154/245 部署都在生产机上跑，且处理的是管理员明文口令。只断言
#     rc 的测试对下面五条契约【没牙】：
#     ① 口令不进 argv（旧形态 `psql -c "<含口令 SQL>"` ⇒ 目标机上 ps 可见）
#     ② 失败输出脱敏（psql 报错会回显语句片段 ⇒ 带出口令）
#     ③ 已一致 ⇒ 零写（否则每次部署都重写哈希、动 users.updated_at）
#     ④ 无该行 / 用户名不唯一 ⇒ 可执行的失败原因，而不是甩给下游 401
#     ⑤ 库连接串不进 argv（2026-12-05 L344 收尾）：旧形态 `psql <连接串>` ⇒ 库口令
#        在 argv 里、目标机 ps 可见。现在拆成 libpq 环境变量（PGHOST/…/PGPASSWORD）
#        交给子进程；桩 psql 记录 argv **与 PG* 环境**，两边都钉。
#   · 「不写」必须是数据库端保证的：主体看到 found>1 再报错是【先写后拒】——
#     多行早已被改成同一口令。真库腿 R4 钉的就是这一点。
#
# 测的是【真代码】：从被测脚本里抠出 `python3 <<'PY' … PY` 主体原样执行，不是复制品。
# 被测脚本可用 SYNC_ADMIN_SCRIPT 覆盖（只给变异验证用）。
#
# 两条腿：
#   · 桩腿（必跑）：桩 psql（记录 argv、PG* 环境与 stdin）+ 桩登录端点（真 HTTP）。
#   · 真库腿（本机有 docker 且有 postgres:15-alpine 镜像时自动跑）：一次性容器里
#     建最小 users 表，把主体产出的**同一条 SQL** 真打进去，钉住 found|updated
#     语义与「零写不动 updated_at」；容器里的真 psql 经 PG* 环境变量连上库
#     ⇒ 「环境变量口径真的连得上」不是推断。容器用后即删、不发布端口。
#     SYNC_ADMIN_TEST_REQUIRE_REALSQL=1 ⇒ 真库腿缺件即红（「恒 SKIP 是盲区不是绿灯」）。
#
# 用法:
#   bash tests/sync_admin_password_from_env_test.sh
#   SYNC_ADMIN_TEST_REQUIRE_REALSQL=1 bash tests/sync_admin_password_from_env_test.sh
#   SYNC_ADMIN_SCRIPT=/tmp/mutant.sh bash tests/sync_admin_password_from_env_test.sh  # 变异验证
# 退出码：0 全绿；1 有红；2 门自身没做成（抠不出主体 / python3 缺失）。
# =============================================================================
set -uo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
SCRIPT="${SYNC_ADMIN_SCRIPT:-$ROOT/scripts/ops/sync-admin-password-from-env.sh}"
TMP="$(mktemp -d "${TMPDIR:-/tmp}/sync-admin-gate.XXXXXX")"
STUB_PID=""; PG_NAME=""
trap 'cleanup' EXIT

pass=0; fail=0; real_status="SKIPPED"
ok()   { pass=$((pass+1)); printf '  ok   %s\n' "$1"; }
bad()  { fail=$((fail+1)); printf '  FAIL %s\n' "$1"; }
check() { if [[ "$2" == "$3" ]]; then ok "$1"; else bad "$1 (期望=$2 实得=$3)"; fi; }
has()   { if grep -qF -- "$2" <<<"$3"; then ok "$1"; else bad "$1（未找到：$2）"; fi; }
hasnt() { if grep -qF -- "$2" <<<"$3"; then bad "$1（不应出现）"; else ok "$1"; fi; }
nonzero() { if [[ "$2" -ne 0 ]]; then ok "$1"; else bad "$1（应失败却 rc=0）"; fi; }

cleanup() {
  [[ -n "$STUB_PID" ]] && kill "$STUB_PID" 2>/dev/null
  [[ -n "$PG_NAME" ]] && docker rm -f "$PG_NAME" >/dev/null 2>&1
  rm -rf "$TMP"
}

command -v python3 >/dev/null 2>&1 || { echo "门没做成：缺 python3" >&2; exit 2; }
[[ -f "$SCRIPT" ]] || { echo "找不到被测脚本：$SCRIPT" >&2; exit 2; }

# ── 夹具口令：带 $ ' " & ` ⇒ 钉住 dollar-quote「原样包住、不需要转义」──────────
PW="p'w\$&\`\"x"
# 夹具库口令：故意含必须 URL 编码的字符（%40 ＝ @）⇒ 钉住「进环境变量前已解码」。
DBPW='s3cr@et-db'
DBPW_ENC='s3cr%40et-db'
URL="postgresql://gw:${DBPW_ENC}@10.0.0.9:5432/llm_gateway?sslmode=disable"
PATH_ORIG="$PATH"

mkdir -p "$TMP/bin" "$TMP/rec"

# ── 1. 从被测脚本里抠出 python 主体（保证测的是真代码）────────────────────────
blocks="$(grep -c "^python3 <<'PY'\$" "$SCRIPT")"
if [[ "$blocks" != "1" ]]; then
  echo "门没做成：被测脚本里 \`python3 <<'PY'\` 块应恰好 1 处，实得 $blocks" >&2; exit 2
fi
awk "/^python3 <<'PY'\$/{f=1; next} f && /^PY\$/ {exit} f {print}" "$SCRIPT" >"$TMP/body.py"
[[ -s "$TMP/body.py" ]] || { echo "门没做成：抠不出 python 主体" >&2; exit 2; }
if python3 -m py_compile "$TMP/body.py" 2>"$TMP/pyc.err"; then ok "主体语法可编译"; else
  bad "主体语法可编译（$(head -c 200 "$TMP/pyc.err")）"; fi

# ── 2. 桩 psql：记录 argv、PG* 环境与 stdin，按 $REC/mode 应答 ─────────────────
cat >"$TMP/bin/psql" <<'EOF'
#!/usr/bin/env bash
d="$PSQL_RECORD_DIR"
n=$(( $(ls "$d"/call.*.argv 2>/dev/null | wc -l | tr -d ' ') + 1 ))
printf '%s\n' "$@" >"$d/call.$n.argv"
env | grep '^PG[A-Z_][A-Z_]*=' | sort >"$d/call.$n.env"
cat >"$d/call.$n.stdin"
mode="$(cat "$d/mode" 2>/dev/null || echo 'ok:1|0')"
case "$mode" in
  ok:*)      printf '%s\n' "${mode#ok:}" ;;
  transient) if (( n == 1 )); then echo 'FATAL:  sorry, too many clients already' >&2; exit 1; fi
             printf '1|0\n' ;;
  fail:*)    printf '%s\n' "${mode#fail:}" >&2; exit 3 ;;
esac
exit 0
EOF
chmod +x "$TMP/bin/psql"

# ── 3. 桩登录端点：真 HTTP（主体用 urllib 打 127.0.0.1:$SYNC_PORT/api/auth/token）──
cat >"$TMP/login_stub.py" <<'EOF'
import http.server, sys
modefile, record = sys.argv[1], sys.argv[2]
class H(http.server.BaseHTTPRequestHandler):
    def do_POST(self):
        n = int(self.headers.get('Content-Length') or 0)
        body = self.rfile.read(n)
        with open(record, 'ab') as f:
            f.write(self.path.encode() + b'\n' + body + b'\n')
        code = int(open(modefile).read().strip() or 200)
        out = b'{"access_token":"stub","api_key":"stub"}' if code == 200 else b'{"error":"stub"}'
        self.send_response(code)
        self.send_header('Content-Type', 'application/json')
        self.send_header('Content-Length', str(len(out)))
        self.end_headers()
        self.wfile.write(out)
    def log_message(self, *a):
        pass
srv = http.server.HTTPServer(('127.0.0.1', 0), H)
open(modefile + '.port', 'w').write(str(srv.server_address[1]))
srv.serve_forever()
EOF
echo 200 >"$TMP/rec/login"
python3 "$TMP/login_stub.py" "$TMP/rec/login" "$TMP/rec/login.body" &
STUB_PID=$!
for _ in $(seq 1 50); do [[ -s "$TMP/rec/login.port" ]] && break; sleep 0.1; done
[[ -s "$TMP/rec/login.port" ]] || { echo "门没做成：桩登录端点没起来" >&2; exit 2; }
PORT="$(cat "$TMP/rec/login.port")"

# ── 4. 运行器 ────────────────────────────────────────────────────────────────
# env -i 清空环境（不留代理 / 残留 LLM_GATEWAY_*），只给主体要的键。
mk_env() { # $1=path $2=user $3=password $4=url
  { echo "LLM_GATEWAY_DATABASE_URL=$4"; echo "LLM_GATEWAY_ADMIN_USER=$2"
    echo "LLM_GATEWAY_ADMIN_PASSWORD=$3"; } >"$1"
}
run_body() { # $1=env 文件 $2=PATH 前置目录 ⇒ RC/OUT/ERR
  rm -f "$TMP/rec"/call.* "$TMP/rec"/real.* "$TMP/rec/login.body"
  RC=0
  OUT="$(env -i PATH="$2:$PATH_ORIG" HOME="$TMP" ENV_FILE="$1" SYNC_PORT="$PORT" \
        PSQL_RECORD_DIR="$TMP/rec" no_proxy='127.0.0.1' NO_PROXY='127.0.0.1' \
        python3 "$TMP/body.py" 2>"$TMP/stderr")" || RC=$?
  ERR="$(cat "$TMP/stderr")"
}
calls()     { ls "$TMP/rec"/call.*.argv 2>/dev/null | wc -l | tr -d ' '; }
argv_all()  { cat "$TMP/rec"/call.*.argv 2>/dev/null; }
stdin_all() { cat "$TMP/rec"/call.*.stdin 2>/dev/null; }
# 第 $1 次 psql 调用收到的 PG* 环境（键=值，已排序）
env_n()     { cat "$TMP/rec/call.$1.env" 2>/dev/null; }
# dollar-quote 形态：$<tag>$<口令>$<tag>$（tag = pw_ + 32 位十六进制；两侧同一个 tag）
check_dq() {
  python3 - "$1" "$2" <<'PY'
import re, sys
sql, pw = sys.argv[1], sys.argv[2]
sys.exit(0 if re.search(r'(\$pw_[0-9a-f]{32}\$)' + re.escape(pw) + r'\1', sql) else 1)
PY
}

echo "── 桩腿 ──"

# S1 已一致 ⇒ 零写、恰好一次 psql、口令不进 argv、SQL 走 stdin 且被 dollar-quote 包住
echo 'ok:1|0' >"$TMP/rec/mode"; echo 200 >"$TMP/rec/login"
mk_env "$TMP/env" admin "$PW" "$URL"
run_body "$TMP/env" "$TMP/bin"
check "S1 已一致 ⇒ rc=0" 0 "$RC"
has  "S1 明说「已一致·零写」" "零写" "$OUT"
hasnt "S1 不把零写说成「已同步」" "已同步" "$OUT"
check "S1 恰好一次 psql（单条语句单次往返）" 1 "$(calls)"
hasnt "S1 ★口令不进 argv" "$PW" "$(argv_all)"
# ★ 2026-12-05（L344 收尾）：原「边界：库连接串仍作 psql 首参」在这里被翻成负控。
#   连接信息改走 libpq 环境变量 ⇒ argv 里不许再有连接串 / 库口令 / 库主机。
#   下面 7 条里任何一条红，都说明库凭据又回到了目标机的 ps 里。
hasnt "S1 ★库连接串不进 argv（无 postgresql://）" "postgresql://" "$(argv_all)"
hasnt "S1 ★库口令不进 argv（已解码形态）" "$DBPW" "$(argv_all)"
hasnt "S1 ★库口令不进 argv（URL 编码形态）" "$DBPW_ENC" "$(argv_all)"
hasnt "S1 ★库主机不进 argv" "10.0.0.9" "$(argv_all)"
check "S1 ★argv 首参不是连接串（首参＝-X）" "-X" "$(head -n 1 "$TMP/rec/call.1.argv" 2>/dev/null)"
check "S1 ★连接信息经 libpq 环境变量抵达：PGHOST" "PGHOST=10.0.0.9" "$(env_n 1 | grep '^PGHOST=')"
check "S1 连接信息经 libpq 环境变量抵达：PGPORT" "PGPORT=5432" "$(env_n 1 | grep '^PGPORT=')"
check "S1 连接信息经 libpq 环境变量抵达：PGUSER" "PGUSER=gw" "$(env_n 1 | grep '^PGUSER=')"
check "S1 连接信息经 libpq 环境变量抵达：PGDATABASE" "PGDATABASE=llm_gateway" "$(env_n 1 | grep '^PGDATABASE=')"
check "S1 ★PGPASSWORD＝解码后的库口令（URL 里的 %40 已还原）" "PGPASSWORD=$DBPW" "$(env_n 1 | grep '^PGPASSWORD=')"
check "S1 连接串查询串里的参数也经环境变量抵达：PGSSLMODE" "PGSSLMODE=disable" "$(env_n 1 | grep '^PGSSLMODE=')"
has  "S1 -w：永不交互式要口令（部署里卡住比失败更糟）" "-w" "$(argv_all)"
check "S1 SQL 走 stdin（-f -）而非 -c" "-f
-" "$(tail -n 2 "$TMP/rec/call.1.argv" 2>/dev/null)"
if check_dq "$(stdin_all)" "$PW"; then ok "S1 口令被 dollar-quote 原样包住（含 \$ ' \" & \`）"; else bad "S1 口令未被 dollar-quote 包住"; fi
has  "S1 UPDATE 带「已一致不触碰」条件（NOT tgt.same）" "AND NOT tgt.same" "$(stdin_all)"
has  "S1 UPDATE 带「仅恰一行才写」条件（n.c = 1）⇒ 用户名不唯一时数据库端一行都不改" "AND n.c = 1" "$(stdin_all)"
has  "S1 写入时清 must_change_password" "must_change_password = false" "$(stdin_all)"
[[ -s "$TMP/rec/login.body" ]] && ok "S1 仍当场验登录（桩端点收到请求）" || bad "S1 没有验登录"
if grep -qF -- "\"username\": \"admin\"" "$TMP/rec/login.body" 2>/dev/null || \
   grep -qF -- "\"username\":\"admin\"" "$TMP/rec/login.body" 2>/dev/null; then
  ok "S1 登录用的是 env 里的同一个用户名"
else bad "S1 登录请求体的 username 不是 env 的 admin"; fi

# S2 不一致 ⇒ 同步；仍是一次 psql
echo 'ok:1|1' >"$TMP/rec/mode"; echo 200 >"$TMP/rec/login"
run_body "$TMP/env" "$TMP/bin"
check "S2 不一致 ⇒ rc=0" 0 "$RC"
has  "S2 明说「已同步」" "已同步" "$OUT"
check "S2 恰好一次 psql" 1 "$(calls)"

# S3 无该行 ⇒ 可执行失败，且不把问题甩给下游登录
echo 'ok:0|0' >"$TMP/rec/mode"; echo 200 >"$TMP/rec/login"
run_body "$TMP/env" "$TMP/bin"
nonzero "S3 users 无该行 ⇒ rc≠0" "$RC"
has  "S3 ★失败原因点名「没有 username=… 的行」" "没有 username=admin 的行" "$ERR"
[[ ! -e "$TMP/rec/login.body" ]] && ok "S3 失败发生在登录门之前（没有下游 401 来掩盖真因）" || bad "S3 无该行时不应继续去登录"

# S4 用户名不唯一 ⇒ 拒绝（真库腿 R4 钉「一行都没被改」）
echo 'ok:2|0' >"$TMP/rec/mode"; echo 200 >"$TMP/rec/login"
run_body "$TMP/env" "$TMP/bin"
nonzero "S4 用户名多行 ⇒ rc≠0" "$RC"
has  "S4 ★失败原因点名「不唯一」" "不唯一" "$ERR"
[[ ! -e "$TMP/rec/login.body" ]] && ok "S4 失败发生在登录门之前" || bad "S4 多行时不应继续去登录"

# S5 psql 报错回显口令 ⇒ 输出必须脱敏
echo "fail:ERROR:  syntax error at or near \"${PW}\"" >"$TMP/rec/mode"; echo 200 >"$TMP/rec/login"
run_body "$TMP/env" "$TMP/bin"
nonzero "S5 psql 失败 ⇒ rc≠0" "$RC"
has  "S5 失败原因保留（ERROR 可见）" "ERROR" "$ERR"
hasnt "S5 ★失败输出已脱敏（口令不出现）" "$PW" "$OUT$ERR"

# S5b psql 报错回显【库口令】⇒ 输出同样脱敏（库凭据与管理员口令同级）
echo "fail:FATAL:  password authentication failed (sent: ${DBPW})" >"$TMP/rec/mode"; echo 200 >"$TMP/rec/login"
run_body "$TMP/env" "$TMP/bin"
nonzero "S5b psql 失败 ⇒ rc≠0" "$RC"
has  "S5b 失败原因保留（FATAL 可见）" "FATAL" "$ERR"
hasnt "S5b ★失败输出已脱敏（库口令不出现）" "$DBPW" "$OUT$ERR"

# S6 同步后登录 401 ⇒ 失败
echo 'ok:1|1' >"$TMP/rec/mode"; echo 401 >"$TMP/rec/login"
run_body "$TMP/env" "$TMP/bin"
nonzero "S6 登录 401 ⇒ rc≠0" "$RC"
has  "S6 带 401 诊断" "401" "$ERR"

# S7 env 缺口令 ⇒ 失败且完全不碰 psql
mk_env "$TMP/env-noadd" admin "" "$URL"
echo 'ok:1|1' >"$TMP/rec/mode"; echo 200 >"$TMP/rec/login"
run_body "$TMP/env-noadd" "$TMP/bin"
nonzero "S7 缺口令 ⇒ rc≠0" "$RC"
check "S7 缺口令 ⇒ 一次 psql 都不调用" 0 "$(calls)"
has  "S7 明说缺什么" "missing ADMIN_USER/PASSWORD/DATABASE_URL" "$ERR"

# S8 连接类瞬时失败 ⇒ 沿用 8×10s 重试（252 PG 连接吃紧的既有教训不能丢）
echo transient >"$TMP/rec/mode"; echo 200 >"$TMP/rec/login"
run_body "$TMP/env" "$TMP/bin"
check "S8 首次 too many clients ⇒ 重试后 rc=0" 0 "$RC"
check "S8 重试 ⇒ 共两次 psql" 2 "$(calls)"
has  "S8 重试过程可见" "transient failure (attempt 1/8)" "$ERR"

# S9 psql 输出不可解析 ⇒ 失败（不许把「读数看不懂」当成成功）
echo 'ok:garbage' >"$TMP/rec/mode"; echo 200 >"$TMP/rec/login"
run_body "$TMP/env" "$TMP/bin"
nonzero "S9 输出不可解析 ⇒ rc≠0" "$RC"
has  "S9 明说「无法解析」" "无法解析" "$ERR"

# S10 远端 Python 3.6 兼容（245/154 实测 3.6.8）：静态守卫，拒绝 3.7+ 语法/API
py36_bad=':=|capture_output|text=True|f"[^"]*\{[a-zA-Z_][a-zA-Z0-9_]*=\}|removeprefix|removesuffix|math\.prod|cached_property'
if grep -qE -- "$py36_bad" "$TMP/body.py"; then bad "S10 主体含 3.7+ 语法/API（245/154 的 Python 3.6.8 跑不了）"; else ok "S10 主体不含 3.7+ 语法/API（远端 3.6.8 可跑）"; fi

# S11 查询串参数：有 libpq 环境变量的映射过去；没有的打提示、不中断。
#     `application_name=a+b`：libpq 对 URI 查询串只做百分号解码、不把 + 当空格
#     （实测 psql 15：URI 形态下 application_name＝`a+b`）⇒ 环境变量口径必须一致。
URL_Q="postgresql://gw:${DBPW_ENC}@10.0.0.9:5432/llm_gateway?sslmode=require&connect_timeout=7&application_name=a+b&fallback_application_name=fa"
mk_env "$TMP/env-q" admin "$PW" "$URL_Q"
echo 'ok:1|0' >"$TMP/rec/mode"; echo 200 >"$TMP/rec/login"
run_body "$TMP/env-q" "$TMP/bin"
check "S11 查询串参数可映射 ⇒ rc=0" 0 "$RC"
check "S11 sslmode ⇒ PGSSLMODE" "PGSSLMODE=require" "$(env_n 1 | grep '^PGSSLMODE=')"
check "S11 connect_timeout ⇒ PGCONNECT_TIMEOUT" "PGCONNECT_TIMEOUT=7" "$(env_n 1 | grep '^PGCONNECT_TIMEOUT=')"
check "S11 ★application_name ⇒ PGAPPNAME（+ 原样保留，不当空格）" "PGAPPNAME=a+b" "$(env_n 1 | grep '^PGAPPNAME=')"
has  "S11 查询串覆盖不了 URI 分量：PGHOST 仍是 URI 里的主机" "PGHOST=10.0.0.9" "$(env_n 1 | grep '^PGHOST=')"
has  "S11 没有 libpq 环境变量可表达的参数 ⇒ 点名提示（不静默丢）" "fallback_application_name" "$ERR"
hasnt "S11 ★argv 里仍没有连接串" "postgresql://" "$(argv_all)"

# S12 非 URI 形态的连接串 ⇒ 明确失败、不调用 psql（不猜、不静默退化成旧形态）
mk_env "$TMP/env-kv" admin "$PW" "host=10.0.0.9 port=5432 dbname=llm_gateway user=gw password=${DBPW}"
echo 'ok:1|0' >"$TMP/rec/mode"; echo 200 >"$TMP/rec/login"
run_body "$TMP/env-kv" "$TMP/bin"
nonzero "S12 非 URI 形态连接串 ⇒ rc≠0" "$RC"
has  "S12 失败点名「不是 URI 形态」" "URI" "$ERR"
check "S12 此时不调用 psql" 0 "$(calls)"
hasnt "S12 ★失败输出不含库口令" "$DBPW" "$OUT$ERR"

# S13 连接串没写库口令 ⇒ 不凭空造 PGPASSWORD（保持 libpq 原优先级：环境 / ~/.pgpass）
mk_env "$TMP/env-nopw" admin "$PW" "postgresql://gw@10.0.0.9:5432/llm_gateway"
run_body "$TMP/env-nopw" "$TMP/bin"
check "S13 没写库口令 ⇒ PGPASSWORD 不出现" "" "$(env_n 1 | grep '^PGPASSWORD=')"
check "S13 其余分量照常抵达" "PGUSER=gw" "$(env_n 1 | grep '^PGUSER=')"

# S14 连接串本身坏了（端口非数字）⇒ 在调用 psql 之前失败
mk_env "$TMP/env-badport" admin "$PW" "postgresql://gw:${DBPW_ENC}@10.0.0.9:abc/llm_gateway"
run_body "$TMP/env-badport" "$TMP/bin"
nonzero "S14 端口非法 ⇒ rc≠0" "$RC"
check "S14 此时不调用 psql" 0 "$(calls)"
hasnt "S14 ★失败输出不含库口令" "$DBPW" "$OUT$ERR"

# ── S15~S19（2026-12-05 12h 修订审计轮 · P0-1）：libpq 参数口径的【安全等级】不能静默降级
#   背景（实测 psql 18.6 ⇒ 本机 PG17 服务端 ssl=off ⇒ 「require」必失败、
#   「disable/allow/prefer」连得上 ⇒ 两者可区分）：
#     URI ?sslmode=disable&requiressl=1  ⇒ 仍强制 TLS（"SSL was required"）
#     ENV PGSSLMODE=disable PGREQUIRESSL=1 ⇒ 连得上、且【没走 TLS】⇒ 口令明文传输
#   ⇒ 原样映射 requiressl→PGREQUIRESSL 会让【同一个 DSN、两种形态、传输安全性不同】。

# S15 requiressl=1 ⇒ 有效 sslmode 必须是 require（不是 disable）
URL_RQ="postgresql://gw:${DBPW_ENC}@10.0.0.9:5432/llm_gateway?sslmode=disable&requiressl=1"
mk_env "$TMP/env-rq" admin "$PW" "$URL_RQ"
echo 'ok:1|0' >"$TMP/rec/mode"; echo 200 >"$TMP/rec/login"
run_body "$TMP/env-rq" "$TMP/bin"
check "S15 requiressl=1 ⇒ rc=0" 0 "$RC"
check "S15 ★requiressl=1 ⇒ sslmode 被抬到 require（不被 disable 压过）" "PGSSLMODE=require" "$(env_n 1 | grep '^PGSSLMODE=')"
check "S15 ★绝不写 PGREQUIRESSL（PGSSLMODE 已设时它不生效 ⇒ 会静默退回 disable）" "" "$(env_n 1 | grep '^PGREQUIRESSL=')"
hasnt "S15 ★argv 里仍没有连接串" "postgresql://" "$(argv_all)"

# S16 ssl=true（JDBC 兼容别名）⇒ 等价 sslmode=require
URL_SSL="postgresql://gw:${DBPW_ENC}@10.0.0.9:5432/llm_gateway?ssl=true"
mk_env "$TMP/env-ssl" admin "$PW" "$URL_SSL"
run_body "$TMP/env-ssl" "$TMP/bin"
check "S16 ssl=true ⇒ rc=0" 0 "$RC"
check "S16 ★ssl=true ⇒ PGSSLMODE=require" "PGSSLMODE=require" "$(env_n 1 | grep '^PGSSLMODE=')"

# S17 ssl=true 且显式给了 sslmode ⇒ 显式值胜出（libpq URI 形态的实测规则）
URL_SSL2="postgresql://gw:${DBPW_ENC}@10.0.0.9:5432/llm_gateway?ssl=true&sslmode=disable"
mk_env "$TMP/env-ssl2" admin "$PW" "$URL_SSL2"
run_body "$TMP/env-ssl2" "$TMP/bin"
check "S17 ssl=true+sslmode=disable ⇒ rc=0" 0 "$RC"
check "S17 ★显式 sslmode 胜出（不被 ssl=true 盖成 require）" "PGSSLMODE=disable" "$(env_n 1 | grep '^PGSSLMODE=')"

# S18 带不过去、且【丢掉会让连接变弱】的参数 ⇒ 点名失败（不静默降级）
for hardparam in require_auth ssl_min_protocol_version sslnegotiation; do
  URL_HARD="postgresql://gw:${DBPW_ENC}@10.0.0.9:5432/llm_gateway?${hardparam}=x"
  mk_env "$TMP/env-hard" admin "$PW" "$URL_HARD"
  run_body "$TMP/env-hard" "$TMP/bin"
  nonzero "S18 ${hardparam} ⇒ rc≠0（不许静默丢掉）" "$RC"
  check "S18 ${hardparam} ⇒ 此时不调用 psql" 0 "$(calls)"
  has "S18 ${hardparam} ⇒ 失败信息点名该参数" "$hardparam" "$ERR"
  hasnt "S18 ${hardparam} ⇒ ★失败输出不含库口令" "$DBPW" "$OUT$ERR"
done

# S19 丢掉也不让连接变弱的参数 ⇒ 仍然只是提示、不中断（老行为不许被误伤）
URL_BEN="postgresql://gw:${DBPW_ENC}@10.0.0.9:5432/llm_gateway?sslmode=disable&keepalives_idle=30"
mk_env "$TMP/env-ben" admin "$PW" "$URL_BEN"
run_body "$TMP/env-ben" "$TMP/bin"
check "S19 无害参数 ⇒ rc=0（不中断）" 0 "$RC"
has "S19 无害参数 ⇒ 点名提示" "keepalives_idle" "$ERR"
check "S19 无害参数 ⇒ 仍照常连上" "PGHOST=10.0.0.9" "$(env_n 1 | grep '^PGHOST=')"

# ── 真库腿：一次性 postgres 容器 ───────────────────────────────────────────────
echo "── 真库腿 ──"
can_real=0
if command -v docker >/dev/null 2>&1 && docker info >/dev/null 2>&1 && \
   docker image inspect postgres:15-alpine >/dev/null 2>&1; then can_real=1; fi
if [[ "$can_real" != "1" ]]; then
  echo "  SKIP 真库腿（需要 docker + postgres:15-alpine 镜像）"
  if [[ "${SYNC_ADMIN_TEST_REQUIRE_REALSQL:-0}" == "1" ]]; then bad "真库腿被要求必跑，但环境缺件"; fi
else
  PG_NAME="sync-admin-gate-pg-$$-$RANDOM"
  if ! docker run -d --rm --name "$PG_NAME" -e POSTGRES_HOST_AUTH_METHOD=trust \
        postgres:15-alpine >/dev/null 2>&1; then
    PG_NAME=""
    echo "  SKIP 真库腿（容器起不来）"
    if [[ "${SYNC_ADMIN_TEST_REQUIRE_REALSQL:-0}" == "1" ]]; then bad "真库腿被要求必跑，但容器起不来"; fi
  else
    real_status="RAN"
    # 库内查询（验证用）
    realdb_q() { # 额外参数透传给 psql（如 --single-transaction）
      docker exec -i "$PG_NAME" psql -h 127.0.0.1 -X -At -F ' | ' -v ON_ERROR_STOP=1 -U postgres -d postgres "$@" -f -
    }
    # 带口令变量的验证查询（SQL 里用 :'pw'，不拼串）
    realdb_qv() {
      docker exec -i "$PG_NAME" psql -h 127.0.0.1 -X -At -F ' | ' -v ON_ERROR_STOP=1 -v "pw=$PW" -U postgres -d postgres -f -
    }
    # 就绪判据必须是 TCP：postgres 镜像的 entrypoint 会先起一个只听 unix socket 的
    # 临时库跑初始化、再关停换成正式库 ⇒ 走 socket 探测会连到那个即将被关停的临时库。
    for _ in $(seq 1 120); do
      docker exec "$PG_NAME" psql -h 127.0.0.1 -X -At -U postgres -d postgres -c 'SELECT 1' >/dev/null 2>&1 && break
      sleep 0.5
    done
    # 单事务建表：任一句失败不留半套 schema。
    realdb_q --single-transaction <<'SQL' >/dev/null
CREATE EXTENSION IF NOT EXISTS pgcrypto;
CREATE TABLE users (
  id serial PRIMARY KEY,
  username varchar NOT NULL,
  password_hash text,
  must_change_password boolean NOT NULL DEFAULT true,
  updated_at timestamptz NOT NULL DEFAULT now()
);
INSERT INTO users (username, password_hash) VALUES ('admin', crypt('old-pass', gen_salt('bf', 10)));
INSERT INTO users (username, password_hash)
VALUES ('dup', crypt('dup-pass-1', gen_salt('bf', 10))), ('dup', crypt('dup-pass-2', gen_salt('bf', 10)));
SQL
    # 主体的 psql 换成「容器内真 psql」：tee 旁路记录一份 stdin，再原样喂给真 psql。
    # 容器里的 psql 收不到本进程的环境 ⇒ 用 `docker exec -e NAME`（不带值＝从当前
    # 环境取值，argv 里没有值）把主体放进环境的 PG* 原样转交 ⇒ 真库腿连库走的
    # 就是环境变量口径本身。argv 照旧旁路记录（钉「里面没有连接串」）。
    mkdir -p "$TMP/bin-real"
    cat >"$TMP/bin-real/psql" <<EOF
#!/usr/bin/env bash
printf '%s\n' "\$@" >"$TMP/rec/real.argv"
env | grep '^PG[A-Z_][A-Z_]*=' | sort >"$TMP/rec/real.env"
fw=()
while IFS= read -r v; do fw+=( -e "\$v" ); done < <(env | grep -o '^PG[A-Z_][A-Z_]*' | sort -u)
tee "$TMP/rec/real.stdin" | docker exec -i "\${fw[@]}" $PG_NAME psql "\$@"
exit "\${PIPESTATUS[1]}"
EOF
    chmod +x "$TMP/bin-real/psql"
    # 容器内 psql ⇒ 库地址就是容器自己的 localhost
    RURL="postgresql://postgres@127.0.0.1:5432/postgres"
    echo 200 >"$TMP/rec/login"

    # R1 不一致 ⇒ 写入：新哈希能验新口令、旗标清掉、updated_at 前进
    t0="$(realdb_q <<<"SELECT to_char(updated_at,'YYYYMMDDHH24MISS.US') FROM users WHERE username='admin'")"
    mk_env "$TMP/env" admin "$PW" "$RURL"
    run_body "$TMP/env" "$TMP/bin-real"
    check "R1 不一致 ⇒ rc=0" 0 "$RC"
    has  "R1 明说「已同步」" "已同步" "$OUT"
    hasnt "R1 ★真库也是经 PG* 环境变量连上的：进容器的 argv 里没有连接串" "postgresql://" "$(cat "$TMP/rec/real.argv" 2>/dev/null)"
    check "R1 环境变量口径：PGHOST/PGPORT/PGDATABASE 三项抵达真 psql" "PGDATABASE=postgres
PGHOST=127.0.0.1
PGPORT=5432" "$(grep -E '^PG(HOST|PORT|DATABASE)=' "$TMP/rec/real.env" 2>/dev/null)"
    check "R1 ★新哈希能验新口令、must_change_password=false" "true | false" \
          "$(realdb_qv <<<"SELECT (password_hash = crypt(:'pw', password_hash))::text, must_change_password::text FROM users WHERE username='admin';")"
    t1="$(realdb_q <<<"SELECT to_char(updated_at,'YYYYMMDDHH24MISS.US') FROM users WHERE username='admin'")"
    [[ -n "$t1" && "$t1" != "$t0" ]] && ok "R1 updated_at 前进（确实写了）" || bad "R1 updated_at 未变（没写进去？）"
    [[ -s "$TMP/rec/real.stdin" ]] && ok "R1 进库的正是主体产出的 SQL（已旁路记录）" || bad "R1 没记录到进库的 SQL"

    # R2 再跑一次 ⇒ 零写：updated_at 逐微秒不变、哈希不变
    h1="$(realdb_q <<<"SELECT md5(password_hash) FROM users WHERE username='admin'")"
    run_body "$TMP/env" "$TMP/bin-real"
    check "R2 已一致 ⇒ rc=0" 0 "$RC"
    has  "R2 明说「零写」" "零写" "$OUT"
    t2="$(realdb_q <<<"SELECT to_char(updated_at,'YYYYMMDDHH24MISS.US') FROM users WHERE username='admin'")"
    check "R2 ★零写：updated_at 逐微秒不变" "$t1" "$t2"
    check "R2 ★零写：哈希不变" "$h1" "$(realdb_q <<<"SELECT md5(password_hash) FROM users WHERE username='admin'")"

    # R3 无该行 ⇒ 失败，库里没有任何新增/改写
    n_before="$(realdb_q <<<"SELECT count(*) || '|' || string_agg(md5(password_hash), ',' ORDER BY id) FROM users")"
    mk_env "$TMP/env" ghost "$PW" "$RURL"
    run_body "$TMP/env" "$TMP/bin-real"
    nonzero "R3 users 无该行 ⇒ rc≠0" "$RC"
    has  "R3 失败原因点名 ghost" "没有 username=ghost 的行" "$ERR"
    check "R3 库零变化（行数与全部哈希）" "$n_before" "$(realdb_q <<<"SELECT count(*) || '|' || string_agg(md5(password_hash), ',' ORDER BY id) FROM users")"

    # R4 用户名不唯一 ⇒ 失败，且两行哈希都原封不动（★ 钉「数据库端拒绝改写」）
    d_before="$(realdb_q <<<"SELECT string_agg(md5(password_hash), ',' ORDER BY id) FROM users WHERE username='dup'")"
    mk_env "$TMP/env" dup "$PW" "$RURL"
    run_body "$TMP/env" "$TMP/bin-real"
    nonzero "R4 用户名不唯一 ⇒ rc≠0" "$RC"
    has  "R4 失败原因点名「不唯一」" "不唯一" "$ERR"
    check "R4 ★一行都没被改写（先写后拒的形态会在这里红）" "$d_before" \
          "$(realdb_q <<<"SELECT string_agg(md5(password_hash), ',' ORDER BY id) FROM users WHERE username='dup'")"
    docker rm -f "$PG_NAME" >/dev/null 2>&1; PG_NAME=""
  fi
fi

echo
echo "──────────────────────────────────────────────"
echo " summary: $pass passed, $fail failed（真库腿: ${real_status}）"
[[ "$fail" -eq 0 ]] && exit 0
exit 1
