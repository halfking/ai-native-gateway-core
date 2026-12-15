#!/usr/bin/env bash
# 将远端 env 中的 LLM_GATEWAY_ADMIN_PASSWORD 同步到 users 表（JWT 登录 SSOT）。
#
# 语义（2026-12-05 起与 211 引擎 dd_sync_admin_password 对齐；细则见下方 REMOTE 段注释）：
#   · 口令来源 = 远端 env 的 LLM_GATEWAY_ADMIN_USER / LLM_GATEWAY_ADMIN_PASSWORD
#   · 已一致 ⇒ 零写（不动 users.password_hash / updated_at）；不一致 ⇒ pgcrypto 重写哈希
#   · users 表无该行 / 用户名不唯一 ⇒ 明确失败（不把问题甩给下游的登录 401）
#   · 写完当场验登录；口令走 stdin 不进 argv，任何待打印文本先脱敏
#   · 库连接串不作 psql 首参（2026-12-05 L344 收尾）：拆成 libpq 环境变量交给子进程
#     ⇒ 库口令同样不进 argv（细则见下方 REMOTE 段 pg_env_from_url 处注释）
#
# 调用方：scripts/deploy-seamless.sh 的 [9.1/9]（候选槽就绪后、切流前）；
#        scripts/ops/sync-245-env-from-154.sh。
# 离线契约门：tests/sync_admin_password_from_env_test.sh（真跑 REMOTE 段的 python 主体）。
# ⚠ 现有假远端夹具（tests/lib/fake-remote-host.sh）的假 ssh 不转发 stdin ⇒
#   deploy_seamless_state_machine_test.sh **不会执行** REMOTE 段 ⇒ 本脚本的核心逻辑
#   只由上面那道专用门覆盖。
set -euo pipefail

TARGET="${1:-154}"

case "$TARGET" in
  154)
    SSH_HOST="${LLM_GATEWAY_154_SSH:-root@47.97.111.154}"
    ENV_FILE="/etc/llm-gateway-go/env"
    SERVICE_NAME="${LLM_GATEWAY_ADMIN_SYNC_SERVICE:-${LLM_GATEWAY_154_SERVICE:-llm-gateway-go.service}}"
    HEALTH_URL="http://127.0.0.1:${LLM_GATEWAY_ADMIN_SYNC_PORT:-8781}/healthz"
    ;;
  245)
    SSH_HOST="${LLM_GATEWAY_245_SSH:-root@8.136.114.245}"
    ENV_FILE="/opt/llm-gateway-go/.env"
    SERVICE_NAME="${LLM_GATEWAY_ADMIN_SYNC_SERVICE:-${LLM_GATEWAY_245_SERVICE:-llmgo-245.service}}"
    HEALTH_URL="http://127.0.0.1:${LLM_GATEWAY_ADMIN_SYNC_PORT:-8781}/healthz"
    ;;
  *)
    echo "用法: $0 <154|245>" >&2
    exit 1
    ;;
esac
SSH_PORT="${LLM_GATEWAY_SSH_PORT:-${SSH_PORT:-25022}}"
# ★ 2026-12-05：ssh 参数统一走 deploy-lib/targets.sh 的 ssh_target_prepare ——
#   自拼直连选项在 245 上必然失败：245 的 sshd 只放行 252 源地址
#   （直连 25022 连续 3 次「Connection closed by 8.136.114.245 port 25022」，
#   从 252 发起同端口直连成功）。
#   ⇒ 2026-12-05 那次 245 部署就是在这里失败（预检 DB 未就绪）并触发
#     **自动回滚**的：候选槽已就绪、nginx 已切流、身份仲裁已过，却被回滚打回。
#   ⇒ 运维脚本与部署脚本必须共用同一份目标机解析口径。
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"
# ★ 2026-12-15（L433 轮 · 部署前实测）：★ **必须走 SSOT 解析器**、★ 不能直连仓内软链 ★
#   ★ 现象：★ 在**隔离 worktree**（★ /tmp/lgw-r433 ★）里部署 245 时本脚本报
#     ★ `scripts/deploy-lib/targets.sh: No such file or directory` ★
#     ⇒ ★ 该步骤失败 ⇒ 部署脚本判定「admin 密码同步或登录验证失败」⇒ **触发自动回滚** ★
#     ⇒ ★ 实测：★ 候选已就绪、★ nginx 已切流、★ 身份仲裁已过、★ 却因**这一行**被打回 ★
#   ★ 根因：★ `scripts/deploy-lib` 是**相对软链**（★ ../../../deploy-lib ★）⇒
#     ★ 只在**规范 checkout 深度**下解析得到 ⇒ ★ 隔离 worktree 里**悬空** ★
#     ⇒ ★ 本脚本此前**硬编码** `source "$ROOT/scripts/deploy-lib/targets.sh"`、★ 绕过了
#      仓内已有的 SSOT 解析器（★ scripts/deploy-lib-resolve.sh ★）★
#   ★ 修法：★ 改用 `deploy-lib-resolve.sh`（★ 它的候选链第一顺位就是
#     ★ `$AIAN_DEPLOY_LIB` ★ ⇒ ★ 调用方显式指定即生效、★ 永不被覆盖 ★）
#     ⇒ ★ 与部署入口（★ deploy-245.sh / deploy-154.sh ★）**同一份解析口径** ★
# shellcheck source=../deploy-lib-resolve.sh
source "$ROOT/scripts/deploy-lib-resolve.sh"
# shellcheck source=../deploy-lib/targets.sh
source "$AIAN_DEPLOY_LIB/targets.sh"
ssh_target_prepare "$TARGET" "$SSH_HOST" || { echo "ERROR: 解析 $TARGET 的 ssh 参数失败" >&2; exit 1; }
[[ -n "$SSH_TARGET_KEY" && -f "$SSH_TARGET_KEY" ]] || { echo "ERROR: missing SSH key for $TARGET" >&2; exit 1; }
SSH_HOST="$SSH_TARGET_HOST"

ssh_run() {
  ssh "${SSH_TARGET_OPTS[@]}" "$SSH_TARGET_HOST" "$@"
}

# 预检：等待远端 DB 就绪再尝试登录。
# 背景：admin/auth.go 在 db == nil 时 handleLogin 返回 503 database not configured，
# 与 /healthz 200 同时存在（旧 deploy 顺序会因此误触发回滚）。
# 这里循环探测 /healthz 200 且 journalctl 不出现 "postgres disabled"，
# 失败时打印明确诊断，避免 POST 触发误导性 503。
echo "[sync-admin] 预检 $TARGET DB 就绪 (service=$SERVICE_NAME, health=$HEALTH_URL)..."
SVC="$SERVICE_NAME"
HEALTH="$HEALTH_URL"
# ★ 2026-12-05：端口不再写死 ——
#   245/154 是蓝绿双槽（契约 8781/8782），**活跃槽会随切流翻转**：
#   2026-12-05 那次 245 部署回滚后活跃槽在 8782，而写死的 8781 上没有进程
#   ⇒ 预检 health=000000 ⇒ 被判成「DB 未就绪」。
#   ⇒ 预检改为在候选端口列表里逐个探，探到哪个健康用哪个；
#     并把探到的端口回传给后续登录步骤（否则登录会打到另一槽上）。
# 端口候选顺序：**部署显式指定的端口排最前**（蓝绿窗口里旧槽也还活着，
#   顺序错了就会把登录打到旧槽上）⇒ 其余候选兜底。
HEALTH_PORTS="${LLM_GATEWAY_ADMIN_SYNC_PORT:-} ${LLM_GATEWAY_ADMIN_SYNC_PORTS:-8781 8782}"
if ! PREFLIGHT_OUT="$(ssh_run "
  set +e
  deadline=\$(( \$(date +%s) + 60 ))
  while (( \$(date +%s) < deadline )); do
    pg_disabled=\$(journalctl -u '$SVC' --since '2 minutes ago' --no-pager -o cat 2>/dev/null | grep -c 'postgres disabled' || true)
    if [[ \"\$pg_disabled\" -gt 0 ]]; then
      echo 'pg_disabled'
      journalctl -u '$SVC' --since '2 minutes ago' --no-pager 2>/dev/null | grep 'postgres disabled' | tail -3
      exit 2
    fi
    for port in $HEALTH_PORTS; do
      health=\$(curl -sS -o /dev/null -w '%{http_code}' --max-time 5 \"http://127.0.0.1:\${port}/healthz\" 2>/dev/null || echo 000)
      if [[ \"\$health\" == '200' ]]; then
        echo \"ok:\${port}\"
        exit 0
      fi
    done
    sleep 1
  done
  echo \"deadline health=\$health\"
  exit 1
")"; then
  echo "[sync-admin] ✗ 预检失败 (DB 未就绪 / healthz 未返回 200 / postgres disabled)" >&2
  echo "[sync-admin] 诊断: ssh $SSH_TARGET_HOST 'journalctl -u $SVC --since '5 min ago' | grep -E \"postgres disabled|schema ensured\"'" >&2
  exit 1
fi
# 预检探到的活跃端口：后续登录必须打同一个端口。
SYNC_PORT="$(printf '%s\n' "$PREFLIGHT_OUT" | grep -o '^ok:[0-9]*' | head -1 | cut -d: -f2)"
[[ -n "$SYNC_PORT" ]] || { echo "[sync-admin] ✗ 预检未解析出可用端口（输出：${PREFLIGHT_OUT}）" >&2; exit 1; }
echo "[sync-admin] 活跃端口探测结果: $SYNC_PORT"

echo "[sync-admin] 远端核对 admin 口令 (env ↔ users.password_hash；已一致 ⇒ 零写) ($TARGET)..."
# 用预检探到的活跃端口（蓝绿双槽会翻转，写死端口会打到另一槽上）。
ssh_run "ENV_FILE='$ENV_FILE' TARGET='$TARGET' SYNC_PORT='$SYNC_PORT' bash -s" <<'REMOTE'
set -euo pipefail
# ★ 离线契约门：tests/sync_admin_password_from_env_test.sh（把下面这段 python 主体
#   从本文件里抠出来、用桩 psql / 桩登录端点真跑；改动主体后必须复跑那道门）。
# ★ 远端 Python 兼容性：245/154 实测 3.6.8 ⇒ 不用 walrus / capture_output / text=。
python3 <<'PY'
import json, os, re, subprocess, sys, time, urllib.error, urllib.request, uuid
from urllib.parse import unquote, urlsplit

def read_env(path):
    out = {}
    with open(path, encoding='utf-8') as f:
        for line in f:
            line = line.strip()
            if not line or line.startswith('#') or '=' not in line:
                continue
            k, v = line.split('=', 1)
            out[k] = v
    return out

env = read_env(os.environ['ENV_FILE'])
user = env.get('LLM_GATEWAY_ADMIN_USER', 'admin')
pw = env.get('LLM_GATEWAY_ADMIN_PASSWORD', '')
db = env.get('LLM_GATEWAY_DATABASE_URL', '')
if not user or not pw or not db:
    print('ERROR: missing ADMIN_USER/PASSWORD/DATABASE_URL in env', file=sys.stderr)
    sys.exit(1)

# ── 2026-12-05（L344 收尾）：库连接串不再作 psql 首参 ──────────────────────────
# 旧形态 `psql <连接串> …` ⇒ 连接串（含库口令）进 argv ⇒ 目标机上 ps 可见。
# 现在把 URI 拆成 libpq 环境变量交给子进程：argv 里没有连接串。
# 语义与 URI 形态一致——URI 里写了的分量覆盖环境里的同名 PG*；URI 里没写的分量
#   不动环境（libpq 的优先级本来就是「连接串 > 环境变量 > 默认值」⇒ 没写口令时
#   仍由环境或 ~/.pgpass 提供，与原来相同）。
# 每个连接参数对应哪个环境变量，用【显式映射表】，不靠「PG + 参数名大写」的规则推：
#   规则有两个例外——dbname→PGDATABASE、application_name→PGAPPNAME（不是 PGDBNAME /
#   PGAPPLICATION_NAME）。★ 这个坑是门先行当场抓到的：首版按规则推 ⇒ PGDATABASE 没设；
#   而生产库【库名恰好等于用户名】(llm_gateway) ⇒ psql 默认连「与用户同名的库」⇒
#   功能上照样连得上，只有按显式环境变量名比对的断言能钉住它。
# URI 查询串只做百分号解码、不把 + 当空格（libpq 同款，门 S11 钉住）。
#
# ★★ 2026-12-05（12h 修订审计轮 · P0-1）：**两个参数会改写【传输安全等级】、
#   却没有等价的环境变量口径** ⇒ 原样映射会【静默降级】、且连得上 ⇒ 必须自己算。
#   ① requiressl=1：libpq 在 URI 形态下把 sslmode 抬到 require
#      （实测 psql 18.6：?sslmode=disable&requiressl=1 仍强制 TLS ⇒
#       「server does not support SSL, but SSL was required」）；
#      而 PGREQUIRESSL 在 PGSSLMODE 已设时【不生效】
#      （实测：PGSSLMODE=disable PGREQUIRESSL=1 ⇒ 连得上、且没走 TLS）
#      ⇒ 同一个 DSN、两种形态、传输安全性不同 ⇒ 那正是本脚本要消除的偏差。
#      ⇒ **绝不写 PGREQUIRESSL**；改成把有效 sslmode 算出来写进 PGSSLMODE。
#   ② ssl=true：JDBC 兼容别名 ⇒ 等价 sslmode=require，但【只在 sslmode 缺席时生效】
#      （实测：?ssl=true ⇒ 强制 TLS；?ssl=true&sslmode=disable ⇒ disable 胜出）。
PG_ENV_NAMES = {
    'host': 'PGHOST', 'hostaddr': 'PGHOSTADDR', 'port': 'PGPORT',
    'dbname': 'PGDATABASE', 'user': 'PGUSER', 'password': 'PGPASSWORD',
    'passfile': 'PGPASSFILE', 'channel_binding': 'PGCHANNELBINDING',
    'target_session_attrs': 'PGTARGETSESSIONATTRS',
    'connect_timeout': 'PGCONNECT_TIMEOUT', 'client_encoding': 'PGCLIENTENCODING',
    'options': 'PGOPTIONS', 'application_name': 'PGAPPNAME', 'sslmode': 'PGSSLMODE',
    'sslcert': 'PGSSLCERT', 'sslkey': 'PGSSLKEY',
    'sslrootcert': 'PGSSLROOTCERT', 'sslcrl': 'PGSSLCRL', 'sslcrldir': 'PGSSLCRLDIR',
    'krbsrvname': 'PGKRBSRVNAME',
    'gsslib': 'PGGSSLIB', 'gssencmode': 'PGGSSENCMODE', 'service': 'PGSERVICE',
}

# 【带不过去、但丢掉也不让连接变弱】的参数 ⇒ 只提示、不中断。
#   判据＝丢掉它只让连接变慢/变吵，要么毫无影响、要么 psql 会【明确报错】（连不上）。
PG_BENIGN_DROP = {
    'fallback_application_name', 'keepalives', 'keepalives_idle',
    'keepalives_interval', 'keepalives_count', 'tcp_user_timeout',
    'sslpassword', 'sslcompression',
}

# 【带不过去、且丢掉会让连接【变弱但照样连得上】或【语义改变】】的参数 ⇒ 不猜、
#   直接点名失败。
#   require_auth / ssl_min_protocol_version / ssl_max_protocol_version /
#   sslnegotiation / sslcertmode / requirepeer / sslsni / replication /
#   load_balance_hosts / gssdelegation
# ★ 为什么不「映射到环境变量就好」：这些环境变量（PGREQUIREAUTH /
#   PGSSLMINPROTOCOLVERSION / PGSSLNEGOTIATION / …）只在 PG16~18 的 libpq 里存在
#   ⇒ 远端 psql 旧一点时会被【静默忽略】⇒ 连接照样连得上、但安全等级被悄悄降下来
#   ⇒ 那正是本轮要消灭的那类偏差 ⇒ 所以【不猜】：点名失败、让运维显式处理。
PG_REFUSE_DROP = {
    'require_auth', 'ssl_min_protocol_version', 'ssl_max_protocol_version',
    'sslnegotiation', 'sslcertmode', 'requirepeer', 'sslsni', 'replication',
    'load_balance_hosts', 'gssdelegation',
}

# SSL 强度（弱→强）：用于「取更强的一方」⇒ 保证环境变量口径【不强于】URI 形态。
_SSLMODE_STRENGTH = {'disable': 0, 'allow': 1, 'prefer': 2, 'require': 3,
                     'verify-ca': 4, 'verify-full': 5}
_SSLMODE_TRUE = ('1', 'true', 'yes', 'on')


def _effective_sslmode(sslmode, requiressl, ssl_flag):
    """算出【有效 sslmode】——libpq URI 形态下 ssl/requiressl 这两个别名会改写安全等级。

    ★ 两条规则都是实测出来的（psql 18.6，本机 PG17 服务端 ssl=off ⇒
      「require」必失败、「disable/allow/prefer」连得上 ⇒ 两者可区分）：
      ① ssl=true ⇒ sslmode=require，但**只在 sslmode 缺席时**生效；
      ② requiressl=1 ⇒ sslmode 至少抬到 require（**连显式的 disable 也抬**）。
    ⇒ 取【更强的一方】，绝不强于 URI 形态；verify-* 本来就强于 require ⇒ 保留。
    """
    if sslmode is None and (ssl_flag or '').lower() in _SSLMODE_TRUE:
        sslmode = 'require'
    if (requiressl or '').lower() in _SSLMODE_TRUE:
        if sslmode is None or _SSLMODE_STRENGTH.get(sslmode, 2) < _SSLMODE_STRENGTH['require']:
            sslmode = 'require'
    return sslmode


def pg_env_from_url(url, base):
    """URI 连接串 → libpq 环境变量。返回 (环境, 带不过去的参数名)。"""
    u = urlsplit(url)
    if u.scheme not in ('postgres', 'postgresql'):
        raise ValueError('连接串不是 postgres:// 或 postgresql:// 形态的 URI')
    parts = []
    if u.username:
        parts.append(('user', unquote(u.username)))
    if u.password:
        parts.append(('password', unquote(u.password)))
    if u.hostname:
        parts.append(('host', u.hostname))
    if u.port is not None:
        parts.append(('port', str(u.port)))
    name = unquote((u.path or '')[1:])
    if name:
        parts.append(('dbname', name))
    query = {}
    dropped = []
    for pair in u.query.split('&'):
        if not pair:
            continue
        k, _, v = pair.partition('=')
        k = unquote(k)
        if k in ('sslmode', 'requiressl', 'ssl'):
            query[k] = unquote(v)
        elif k in PG_ENV_NAMES:
            parts.append((k, unquote(v)))
        else:
            dropped.append(k)
    # sslmode / requiressl / ssl ⇒ 合成【有效 sslmode】后写进 PGSSLMODE。
    effective = _effective_sslmode(query.get('sslmode'),
                                    query.get('requiressl'),
                                    query.get('ssl'))
    if effective is not None:
        parts.append(('sslmode', effective))
    out = dict(base)
    for k, v in parts:
        out[PG_ENV_NAMES[k]] = v
    # ★ 2026-12-05（12h 修订审计轮 · P0-1）：【丢掉会让连接变弱却照样连得上】的参数
    #   在这里就点名失败（「提示但不中断」对这类参数不成立）⇒ 让它落进调用方的
    #   ValueError 兜底 ⇒ 在调 psql 之前停。
    hard = [k for k in dropped if k in PG_REFUSE_DROP]
    if hard:
        raise ValueError('库连接串里的参数 %s 带不过去、且【丢掉会让连接变弱或语义改变】'
                         '（没有跨 libpq 版本都成立的环境变量口径）⇒ 拒绝继续。'
                         '请改用等价的 sslmode/连接串形态，或升级目标机 psql。'
                         % ', '.join(hard))
    return out, sorted(set(dropped))


# 待打印文本先脱敏：口令本体、库连接串本体与库口令。
_secrets = [s for s in (pw, db) if s]


def redact(text):
    for s in _secrets:
        text = text.replace(s, '<REDACTED>')
    return re.sub(r'(postgres(?:ql)?://)[^/\s@]*@', r'\1<REDACTED>@', text)


try:
    pg_env, dropped = pg_env_from_url(db, os.environ)
except ValueError as e:
    # 只在切流前失败、不猜形态：非 URI / 端口非法等一律点名，不静默退回旧形态。
    print('[sync-admin] ✗ 库连接串拆不成 libpq 环境变量：%s' % redact(str(e)), file=sys.stderr)
    sys.exit(1)
if pg_env.get('PGPASSWORD'):
    _secrets.append(pg_env['PGPASSWORD'])
if dropped:
    # ★ 2026-12-05（12h 修订审计轮 · P0-1）：走到这里的都是【丢掉也不让连接变弱】的
    #   参数（判据见 PG_BENIGN_DROP）⇒ 只提示、不中断。
    print('[sync-admin] 提示：库连接串里的参数 %s 没有对应的 libpq 环境变量，本次未带过去'
          '（不影响连接安全性；libpq 的 URI 形态会带上它）' % ', '.join(dropped), file=sys.stderr)

# ── 2026-12-05（L337 审计轮）：与 211 引擎的 dd_sync_admin_password 对齐 ──────────
# 旧形态的三处缺口（211 那条腿 2026-12-04 落地时已修，本脚本一直没跟上）：
#   ① `psql -c "<含明文口令的 SQL>"` ⇒ 口令进 argv（目标机上 ps 可见）；
#      现在改走 stdin（-f -）⇒ 口令不进 argv。
#   ② psql 报错原样回显（报错会带出语句片段 ⇒ 口令）；现在打印前一律脱敏。
#   ③ 每次部署无条件 UPDATE（口令没变也重写哈希、动 users.updated_at）；
#      现在「已一致 ⇒ 零写」，且把「无该行 / 用户名不唯一」从下游 401 提前成
#      可执行的失败原因（旧形态无行时只会报「登录 401」，误导排障方向）。
# 实现成**单条语句、单次往返**（沿用 252 PG 连接吃紧时「少一次往返」的教训）：
#   found   = users 表里该用户名的行数
#   updated = 实际被改写的行数
#   found=1,updated=0 ⇒ 已一致（零写）｜found=1,updated=1 ⇒ 已同步
#   found=0 ⇒ 账号不存在｜found>1 ⇒ 用户名不唯一 ⇒ 两者都判失败。
# ★ 「不写」由数据库端保证，而不是靠主体事后判断：UPDATE 的 WHERE 里带
#   `NOT tgt.same`（已一致的行不被触碰）与 `n.c = 1`（用户名不唯一时一行都不改）。
#   只靠主体看到 found>1 再报错是【先写后拒】——多行早已被改成同一口令。
tag = 'pw_' + uuid.uuid4().hex


def dq(s):
    """dollar-quote：口令含 $ ' " & 也原样包住，不需要转义。"""
    return '$' + tag + '$' + s + '$' + tag + '$'


sql = (
    "WITH tgt AS (\n"
    "  SELECT id, COALESCE(password_hash = crypt(" + dq(pw) + ", password_hash), false) AS same\n"
    "  FROM users WHERE username = " + dq(user) + "\n"
    "), n AS (\n"
    "  SELECT count(*) AS c FROM tgt\n"
    "), upd AS (\n"
    "  UPDATE users u\n"
    "     SET password_hash = crypt(" + dq(pw) + ", gen_salt('bf', 10)),\n"
    "         must_change_password = false, updated_at = now()\n"
    "    FROM tgt, n\n"
    "   WHERE u.id = tgt.id AND NOT tgt.same AND n.c = 1\n"
    "  RETURNING u.id\n"
    ")\n"
    "SELECT (SELECT count(*) FROM tgt), (SELECT count(*) FROM upd);\n"
)

# 2026-09-18: the shared 252 PG runs near its connection ceiling (~90/100 with
# sibling products), so a single psql attempt randomly dies with
# "too many clients" and aborted three consecutive deploys AFTER the candidate
# had already passed every health gate. Retry connection-class failures.
# -X：不读 psqlrc（远端 root 的 psqlrc 不得影响发布路径）；-At：无对齐、只出行，
# 便于解析 found|updated；-w：永不交互式要口令（部署里卡住比失败更糟）。
# 连接信息全部在上面算出的 pg_env 里 ⇒ 这条命令行的 argv 里没有连接串、没有库口令。
psql_cmd = ['psql', '-X', '-w', '-v', 'ON_ERROR_STOP=1', '-At', '-f', '-']
transient = ('too many clients', 'starting server', 'terminating connection')
# 2026-09-18 D+1 retest: saturation is persistent (90+ idle sibling
# connections), a single success needs a ~80s window — 3×5s still failed.
out = ''
for attempt in range(1, 9):
    r = subprocess.run(psql_cmd, input=sql, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                       universal_newlines=True, env=pg_env)
    if r.returncode == 0:
        out = (r.stdout or '').strip()
        break
    err = r.stderr or r.stdout or ''
    if attempt < 8 and any(t in err for t in transient):
        print('[sync-admin] psql transient failure (attempt %d/8), retry in 10s: %s'
              % (attempt, redact(err.strip())[:200]), file=sys.stderr)
        time.sleep(10)
        continue
    print(redact(err), file=sys.stderr)
    sys.exit(r.returncode or 1)

# 解析 found|updated（取 stdout 里最后一行形如 N|M 的输出）。
m = None
for line in reversed(out.splitlines()):
    m = re.fullmatch(r'(\d+)\|(\d+)', line.strip())
    if m:
        break
if not m:
    print('[sync-admin] ✗ psql 输出无法解析（期望 found|updated 两列），实得: %r'
          % redact(out[:200]), file=sys.stderr)
    sys.exit(1)
found, updated = int(m.group(1)), int(m.group(2))

if found == 0:
    print('[sync-admin] ✗ users 表没有 username=%s 的行（env 的 LLM_GATEWAY_ADMIN_USER）⇒ 登录必 401；'
          '先建号，或核对 env 的 LLM_GATEWAY_ADMIN_USER' % user, file=sys.stderr)
    sys.exit(1)
if found > 1:
    print('[sync-admin] ✗ username=%s 在 users 表不唯一（%d 行）⇒ 拒绝改写：单条 UPDATE…FROM 会把多行改成'
          '同一口令；先消歧（登录查询只按 username 取首行，多行本身就是隐患）' % (user, found), file=sys.stderr)
    sys.exit(1)
if updated == 1:
    print('[sync-admin] admin 口令已同步进 users（凭据漂移已消除，user=%s）' % user)
else:
    print('[sync-admin] admin 口令已与 env 一致（零写：未触碰 users.password_hash / updated_at，user=%s）' % user)


body = json.dumps({'username': user, 'password': pw}).encode()
req = urllib.request.Request(
    'http://127.0.0.1:' + os.environ.get('SYNC_PORT', '8781') + '/api/auth/token',
    data=body,
    headers={'Content-Type': 'application/json'},
    method='POST',
)
try:
    with urllib.request.urlopen(req, timeout=15) as resp:
        print(resp.status)
        sys.exit(0)
except urllib.error.HTTPError as e:
    print(e.code, file=sys.stderr)
    if e.code == 503:
        print('admin/auth.go handleLogin returned 503 — db likely nil (postgres disabled). Run: journalctl -u <service> --since "5 min ago" | grep "postgres disabled"', file=sys.stderr)
    elif e.code == 401:
        print('login failed: invalid credentials (env password does not match users.password_hash). Check LLM_GATEWAY_ADMIN_USER/PASSWORD consistency.', file=sys.stderr)
    elif e.code == 429:
        print('login rate-limited; retry after backoff.', file=sys.stderr)
    sys.exit(1)
PY
REMOTE
echo "[sync-admin] ✓ admin 口令与 users 表一致且登录验证通过 (HTTP 200)"
