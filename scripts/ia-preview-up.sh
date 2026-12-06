#!/usr/bin/env bash
# 在 llm-gateway-go-orca 本机打预览镜像并启动，库和 Redis 指向 211。
# 不 commit、不 push、不在 211 上部署。
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$REPO_ROOT"

IMAGE_TAG="${IMAGE_TAG:-llm-gateway-go:ia-preview-local}"
COMPOSE_FILE="${COMPOSE_FILE:-docker-compose.ia-preview.yml}"
ENV_FILE="${ENV_FILE:-.env.ia-preview}"
SSH_TARGET="${SSH_TARGET:-211}"
REMOTE_CONTAINER="${REMOTE_CONTAINER:-llm-gateway-211-a}"
DATA_ROOT="${IA_PREVIEW_DATA_ROOT:-$HOME/Downloads/kaixuan/llm-gateway-ia-preview}"
PREVIEW_URL="http://127.0.0.1:28781/?ia=next"

if [ -f "$REPO_ROOT/scripts/lib/gocache.sh" ]; then
  # shellcheck disable=SC1091
  . "$REPO_ROOT/scripts/lib/gocache.sh"
  gocache_use script || true
fi

echo "==> [1/5] 从 $SSH_TARGET 的 $REMOTE_CONTAINER 拉取环境并改写为局域网地址"
python3 - "$REPO_ROOT/$ENV_FILE" "$SSH_TARGET" "$REMOTE_CONTAINER" <<'PYENV'
import os, sys, subprocess, pathlib

out_path, ssh_target, container = sys.argv[1], sys.argv[2], sys.argv[3]
raw = subprocess.check_output(
    ["ssh", "-o", "BatchMode=yes", "-o", "ConnectTimeout=8", ssh_target,
     f"docker exec {container} printenv"],
    text=True,
)
skip = {"HOME", "HOSTNAME", "PATH", "PWD", "SHLVL", "TZ"}
env = {}
for line in raw.splitlines():
    if "=" not in line:
        continue
    k, v = line.split("=", 1)
    if k in skip:
        continue
    env[k] = v

def remap(v: str) -> str:
    v = v.replace("@acc-pg17:5432", "@host.docker.internal:25432")
    v = v.replace("acc-pg17:5432", "host.docker.internal:25432")
    v = v.replace("@salesdecorate-redis:6379", "@192.168.31.211:6379")
    v = v.replace("salesdecorate-redis:6379", "192.168.31.211:6379")
    return v

for k in list(env):
    env[k] = remap(env[k])

# Local image layout and safety overrides (do not talk to 211 goacos / update install).
env["LLM_GATEWAY_STATIC_DIR"] = "/opt/llm-gateway-go/web/dist"
env["LLM_GATEWAY_LISTEN"] = ":8781"
env["LLM_GATEWAY_ENV_FILE_PATH"] = ""
env["LLM_GATEWAY_UPDATE_SOURCE_URL"] = ""
env["GOACOS_ENABLED"] = "false"

required = [
    "LLM_GATEWAY_DATABASE_URL",
    "LLM_GATEWAY_REDIS_ADDR",
    "LLM_GATEWAY_REDIS_DB",
    "LLM_GATEWAY_SECRET_KEY",
    "LLM_GATEWAY_CREDENTIAL_ENCRYPTION_KEY",
]
missing = [k for k in required if not env.get(k)]
if missing:
    raise SystemExit(f"211 容器缺少必要环境变量: {', '.join(missing)}")

db, redis = env["LLM_GATEWAY_DATABASE_URL"], env["LLM_GATEWAY_REDIS_ADDR"]
if "host.docker.internal:25432" not in db:
    raise SystemExit("DATABASE_URL 未能改写到 host.docker.internal:25432")
if "192.168.31.211:6379" not in redis:
    raise SystemExit("REDIS_ADDR 未能改写到 192.168.31.211:6379")

path = pathlib.Path(out_path)
fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
with os.fdopen(fd, "w") as f:
    f.write("# Generated from 211 container env; remapped to LAN hosts. Do not commit.\n")
    for k in sorted(env):
        v = env[k].replace("\\", "\\\\").replace("\n", "\\n")
        f.write(f"{k}={v}\n")
os.chmod(path, 0o600)
print(f"wrote {path} ({len(env)} keys, mode 0600)")
print("database host: host.docker.internal:25432 (SSH tunnel to 211 localhost:5432)")
print("redis host: 192.168.31.211:6379 db=" + env.get("LLM_GATEWAY_REDIS_DB", "?"))
PYENV

echo "==> [2/5] 启动到 211 Postgres 的 SSH 隧道，并检查 Redis 可达"
# 211 的 pg_hba 拒绝本机局域网地址直连 llm_gateway；经 127.0.0.1:5432 走 trust，不改线上规则。
TUNNEL_PORT=25432
mkdir -p "$DATA_ROOT"
if nc -z -G 1 127.0.0.1 "$TUNNEL_PORT" 2>/dev/null; then
  echo "    已有 127.0.0.1:$TUNNEL_PORT 在听"
else
  ssh -f -N -o BatchMode=yes -o ExitOnForwardFailure=yes \
    -o ServerAliveInterval=30 -o ServerAliveCountMax=3 \
    -L "127.0.0.1:${TUNNEL_PORT}:127.0.0.1:5432" "$SSH_TARGET"
  echo "    已建立隧道 127.0.0.1:$TUNNEL_PORT -> 211:127.0.0.1:5432"
fi
lsof -nP -iTCP:"$TUNNEL_PORT" -sTCP:LISTEN -t 2>/dev/null | head -1 > "$DATA_ROOT/ssh-pg-tunnel.pid" || true
if ! nc -z -G 2 192.168.31.211 6379; then
  echo "!! 到不了 192.168.31.211:6379" >&2
  exit 1
fi
echo "    Redis 6379 可达；Postgres 走本机隧道 $TUNNEL_PORT"

if [ "${SKIP_BUILD:-}" = "1" ] && docker image inspect "$IMAGE_TAG" >/dev/null 2>&1; then
  echo "==> [3/5][4/5] SKIP_BUILD=1，复用已有镜像 $IMAGE_TAG"
else
echo "==> [3/5] 构建管理端（含预览壳）"
if [ ! -d web/node_modules ]; then
  (cd web && npm ci)
fi
(cd web && npm run build)

echo "==> [4/5] 编译 linux/arm64 二进制并打镜像 $IMAGE_TAG"
mkdir -p .build-local
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -mod=vendor \
  -ldflags="-s -w" -o .build-local/llm-gateway-go ./cmd/gateway
docker build -t "$IMAGE_TAG" -f Dockerfile.local-arm64 .

fi
echo "==> [5/5] 准备数据目录并启动容器（127.0.0.1:28781）"
mkdir -p "$DATA_ROOT"/{attachments,raw-logs,logs,backups}
export IA_PREVIEW_DATA_ROOT="$DATA_ROOT"
docker compose -f "$COMPOSE_FILE" --env-file "$ENV_FILE" up -d --force-recreate

echo "==> 等待健康检查"
for i in $(seq 1 30); do
  if curl -fsS -o /dev/null --max-time 2 http://127.0.0.1:28781/healthz; then
    echo "健康检查通过"
    echo "预览地址: $PREVIEW_URL"
    echo "旧菜单对照: http://127.0.0.1:28781/?ia=current"
    echo "停止: docker compose -f $COMPOSE_FILE --env-file $ENV_FILE down"
    exit 0
  fi
  sleep 2
done

echo "!! 容器已启动，但 60s 内健康检查未通过。日志：" >&2
docker compose -f "$COMPOSE_FILE" --env-file "$ENV_FILE" logs --tail 80 >&2
exit 1
