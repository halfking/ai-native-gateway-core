#!/usr/bin/env bash
# ★★ r1048 轮（★ 2026-10-29）：★ 本脚本在【宿主】上编译 Go ⇒ ⇒ 子进程会往 Go 的
# ★★ 构建缓存里写产物 ⇒ ⇒ 而那个缓存默认是【用户那个全局的】⇒ ⇒ 必须指向【专用缓存】
# ★★ （★ 目录约定与 6 GB 上限见 `scripts/lib/gocache.sh`；★ 理由与实测读数见
# ★★ `internal/gocache` 的包注释 ⇒ ⇒ ★★ 实测：★ **单包** `go test ./admin/` 就要
# ★★ **846 MB** ⇒ ⇒ ★★ 体积由【传递依赖闭包】决定 ⇒ ⇒ ★★ 按「编译范围」分层不成立）。
# ★★ 【失败安全】：★ 找不到共享入口 ⇒ ⇒ **不设 GOCACHE**（★ 宁可漏隔离 ⇒ ⇒ 也不要把
# ★★ GOCACHE 设成垃圾值 ⇒ ⇒ 那会让 go 直接报错 ⇒ ⇒ 把脚本弄坏）。
__gocache_dir="$(cd "$(dirname "${BASH_SOURCE[0]:-$0}")" 2>/dev/null && pwd)" || __gocache_dir=""
while [ -n "$__gocache_dir" ] && [ ! -f "$__gocache_dir/scripts/lib/gocache.sh" ] && [ "$__gocache_dir" != "/" ]; do
  __gocache_dir="$(dirname "$__gocache_dir")"
done
if [ -n "$__gocache_dir" ] && [ -f "$__gocache_dir/scripts/lib/gocache.sh" ]; then
  . "$__gocache_dir/scripts/lib/gocache.sh"
  gocache_use script
fi
# 会话优化 v4 — 本地构建 + 部署脚本（macOS arm64 宿主）
#
# 流程:
#   1. 宿主编译 linux/arm64 二进制（-mod=vendor，免拉构建镜像）
#   2. 用仓库 Dockerfile.local-arm64 打运行时镜像
#      （基础镜像 registry.kxpms.cn/kx-base:go-vue-alpine-slim-v2，
#        来源 ~/work/docker-base-images/v2-saved/kx-base_go-vue-alpine-slim-v2.tar.gz）
#   3. docker compose -f docker-compose.v4-local.yml up -d 部署
#
# 依赖的宿主服务实例（不重建）: llm-gateway-pg (citus/columnar)、nbjl-redis。
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$REPO_ROOT"

# Load shared local service credentials when present. The file is ignored by
# git and must remain local-only; compose enforces the gateway password.
if [ -f .env.local ]; then
  set -a
  # shellcheck disable=SC1091
  source .env.local
  set +a
fi

: "${LLM_GATEWAY_DB_PASSWORD:?set LLM_GATEWAY_DB_PASSWORD or create .env.local}"

# ★ L376 轮（★ 2026-12-06）：★ compose 把口令**原样**拼进 DSN
#   （postgres://llm_gateway:<口令>@llm-gateway-pg:5432/llm_gateway）⇒ ★ 而 pgx
#   走 url.Parse（★ vendor/github.com/jackc/pgx/v5/pgconn/config.go 里逐字实测 ★）
#   ⇒ ★ **未转义的裸 @ / / / # 会把 host 段错切**（★ 口令里的 %xx 会被 pgx 自己
#   解码、★ 语义不变 ★）⇒ ★ ⇒ 这里先 percent-encode 再交给 compose。
#   ★ 为什么在脚本里做而不是 compose 里：★ compose 不跑 shell（★ 没有命令替换 ★）★
#   ⇒ ★ 只能由脚本算好、★ 再用**同一个变量名**传给 compose（★ 兼容既有 .env.local
#   与「直接手跑 compose」的用法 ★）。
if ! command -v python3 >/dev/null 2>&1; then
  echo "!! python3 不可用：★ 无法 percent-encode 口令（★ 口令含裸 @ / / / # 时 DSN 会错切 ★）" >&2
  exit 1
fi
__enc_pwd="$(python3 -c 'import sys,urllib.parse;sys.stdout.write(urllib.parse.quote(sys.argv[1],safe=""))' "$LLM_GATEWAY_DB_PASSWORD")"
if [ -z "$__enc_pwd" ]; then
  echo "!! 口令 percent-encode 失败（★ 拒绝把未编码的口令交给 compose ★）" >&2
  exit 1
fi
export LLM_GATEWAY_DB_PASSWORD="$__enc_pwd"
unset __enc_pwd

IMAGE_TAG="llm-gateway-go:v4-local"

echo "==> [1/3] 编译 linux/arm64 二进制 (vendor 模式)"
mkdir -p .build-local
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -mod=vendor \
  -ldflags="-s -w" -o .build-local/llm-gateway-go ./cmd/gateway

if [ ! -f web/dist/index.html ]; then
  echo "!! web/dist 缺失：请在 web/ 下执行 npm ci && npm run build 后重试" >&2
  exit 1
fi

echo "==> [2/3] 构建镜像 $IMAGE_TAG"
docker build -t "$IMAGE_TAG" -f Dockerfile.local-arm64 .

# ★ L376 轮：★ compose 的四个 bind 源目录（★ 与 docker-compose.v4-local.yml 一致 ★）
#   在宿主上不存在时、★ docker 会**自动创建、★ 属主 root:root** ★ ⇒ 而镜像跑在
#   非 root 的 appuser（★ Dockerfile.local-arm64 第 35 行 USER appuser ★）⇒ ⇒
#   **首次部署即 permission denied**（★ L373 轮实测、★ 证据见 docs/audit/2026-12/ ★）。
#   ⇒ 这里先把目录建好。★ 属主改不动（★ chown 到别的 uid 要 root ★）⇒ ⇒ 只对
#   **本脚本新建的**目录放开写权限（★ 0777 ★ —— ★ 跨 uid 的 bind 目录在
#   Docker Desktop 上属主映射由 docker 决定、★ 宿主侧无法可靠 chown ★）。
#   ⇒ **已存在的目录一律不动**（★ 不擅自改宿主既有目录的权限 ★）—— ★ 那种情况
#   靠「容器里写不进去」的报错暴露、★ 由人决定怎么处理。
LOCAL_DATA_ROOT="${HOME}/Downloads/kaixuan/llm-gateway"
for __d in attachments raw-logs logs backups; do
  __p="$LOCAL_DATA_ROOT/$__d"
  if [ ! -d "$__p" ]; then
    mkdir -p "$__p" || { echo "!! 建目录失败：★ $__p ★" >&2; exit 1; }
    chmod 0777 "$__p" || echo "!! chmod 0777 失败：★ $__p ★（★ 容器可能写不进去 ★）" >&2
    echo "==> 已建 bind 目录（★ 0777 ★）：★ $__p ★"
  fi
done
unset __d __p

echo "==> [3/3] 部署 (docker-compose.v4-local.yml)"

# ★ L381 轮（★ owner 显式授权）：★ 部署前把 L373 轮坐实的四条前提做成**逐条诊断** ★
#   ⇒ ★ 预检脚本是**只读**的（★ 不建网络、不起容器、不建目录、不改权限 ★）
#   ⇒ ★ 退出码：0 = 无阻塞项（★ 继续部署 ★）；78 = 本机没有 docker ⇒ **本轮不可验**
#     （★ 继续、★ 但那不是「前提满足」★）；★ 其它非零 = 有阻塞项 ⇒ **中止、★
#     不进入部署** ★
#   ⇒ ★ 为什么放在 bind 目录建好**之后**：★ L376 那条修法把目录建出来并放开权限 ★
#     ⇒ ★ 预检看到的是**修法之后**的真实状态、★ 而不是修法之前 ⇒ ★ 它的判红才
#     ★ 真的意味着「还差什么」 ★
__preflight_rc=0
if [ ! -f "$REPO_ROOT/scripts/local-v4-preflight.sh" ]; then
  echo "!! 找不到部署预检脚本：★ $REPO_ROOT/scripts/local-v4-preflight.sh ★" >&2
  exit 1
fi
bash "$REPO_ROOT/scripts/local-v4-preflight.sh" || __preflight_rc=$?
if [ "$__preflight_rc" -ne 0 ] && [ "$__preflight_rc" -ne 78 ]; then
  echo "!! 部署前可达性预检未通过（★ 退出码 ${__preflight_rc} ★）⇒ ★ 中止、★ 不进入部署 ★" >&2
  exit "$__preflight_rc"
fi
unset __preflight_rc

docker compose -f docker-compose.v4-local.yml up -d

echo "==> 完成。健康检查: curl http://127.0.0.1:18781/healthz"
