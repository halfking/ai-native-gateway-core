#!/usr/bin/env bash
# deploy_build_tags_contract_test.sh —— 部署构建必须带 storage tag 的契约门
# （2026-12-16 P0-2）。
#
# ★ 这道门钉的是**一个真实事故链**：
#
#   ① 附件存储的 S3/MinIO 与 OSS 后端是 **build-tag gated**
#      （domains/attachments/storage_backend_s3.go 的 `//go:build storage_s3`、
#       storage_backend_oss.go 的 `//go:build storage_oss`）
#      ⇒ **不带 tag 的二进制里它们是 stub**
#      （storage_backend_s3_stub.go：返回 "not available - build with -tags …"）
#   ② cmd/gateway/attachment_storage_init.go 在构造失败时**静默退化**到
#      LocalStorageBackend（warn + 退化，不阻塞启动）
#   ③ ⇒ ⇒ 运维把 LLM_GATEWAY_STORAGE_TYPE 配成 s3，看起来「配好了」，
#      实际附件**仍然落在节点本地磁盘** ⇒ **多副本下副本 B 看不到副本 A
#      写入的附件** ⇒ 而界面上没有任何报错（只有一条 warn）
#
#   ⇒ 结论：这不是「配错环境变量」的问题，是**构建产物里根本没有那个后端**。
#   ⇒ 所以门要钉的是**构建命令行**，不是配置文件。
#
# ★ 门的三条腿：
#   ① 主构建路径（CGO=0 本机构建）必须带 -tags；
#   ② 容器回退构建路径（CGO=1 musl 静态）也必须带（★ 两条路径都产出上线
#      二进制 ⇒ 漏一条 ⇒ 换台构建宿主就退化成 stub）；
#   ③ 字符集守卫必须存在（★ build_tags 会被拼进 shell 命令行 ⇒ env 是
#      外部输入 ⇒ 不守卫就是命令注入面）。

set -uo pipefail

# 2026-12-17（24h 审计轮）：接入仓内专用 Go 构建缓存（r1047 约定，
# gocache_script_family_guard 门判据①——本脚本正文含 `go build` 字样
# （腿 2 的 grep 形态锚）⇒ 被量具判入「编译型」作用域 ⇒ 按先例
# （tests/anthropic_reasoning_trace_contract_test.sh 同款）接共享入口。
# ★ 本脚本实际不执行 go 命令（只 grep 部署脚本的构建形态），此接线为
# 满足量具作用域形态要求，无运行时副作用。
export GOCACHE="$("$(git rev-parse --show-toplevel)/scripts/lib/gocache.sh" guard)" pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
SEAMLESS="$ROOT/scripts/deploy-seamless.sh"

fail=0
note_fail() { printf 'FAIL: %s\n' "$1" >&2; fail=1; }
note_ok() { printf 'ok: %s\n' "$1"; }

[[ -f "$SEAMLESS" ]] || { echo "missing $SEAMLESS" >&2; exit 1; }

# ── 腿 0：语法必须通（★ 编辑构建命令最容易在这里把脚本改坏）────────────
if bash -n "$SEAMLESS" 2>/dev/null; then
  note_ok "deploy-seamless.sh 语法通过"
else
  note_fail "deploy-seamless.sh 语法错误（bash -n 失败）"
fi

# ── 腿 1：build tags 的默认值与变量名 ─────────────────────────────────
if grep -q 'LLM_GATEWAY_BUILD_TAGS' "$SEAMLESS"; then
  note_ok "存在 LLM_GATEWAY_BUILD_TAGS 开关"
else
  note_fail "没有 LLM_GATEWAY_BUILD_TAGS 开关 —— 构建 tag 无法被运维覆盖"
fi

if grep -qE 'storage_s3' "$SEAMLESS"; then
  note_ok "默认 build tags 含 storage_s3"
else
  note_fail "默认 build tags 不含 storage_s3 —— S3/MinIO 后端会是 stub"
fi

# ── 腿 2：两条构建路径都必须带 tags ──────────────────────────────────
# 本机构建（CGO=0）
if grep -qE 'go build .*build_tags_arg' "$SEAMLESS"; then
  note_ok "CGO=0 本机构建带 build tags"
else
  note_fail "CGO=0 本机构建没有带 build tags —— 该路径产出的二进制里 S3 后端是 stub"
fi

# 容器回退构建（CGO=1 musl）
if grep -qE 'BUILD_TAGS' "$SEAMLESS" && grep -qE 'go build .*\$BUILD_TAGS' "$SEAMLESS"; then
  note_ok "CGO=1 容器回退构建带 build tags"
else
  note_fail "CGO=1 容器回退构建没有带 build tags —— 换台构建宿主就会退化成 stub"
fi

# ── 腿 3：字符集守卫（★ build tags 会进 shell 命令行）──────────────────
if grep -qE 'A-Za-z0-9_,-\]\+' "$SEAMLESS"; then
  note_ok "build tags 有字符集守卫"
else
  note_fail "build tags 没有字符集守卫 —— LLM_GATEWAY_BUILD_TAGS 是外部输入"
fi

# ── 腿 4：源头事实 —— 后端确实是 tag gated（若上游取消 tag，这门应更新）─
if grep -q '^//go:build storage_s3' "$ROOT/domains/attachments/storage_backend_s3.go" 2>/dev/null; then
  note_ok "storage_backend_s3.go 仍是 build-tag gated（源头事实未变）"
else
  note_fail "storage_backend_s3.go 不再是 build-tag gated —— 门的前提变了，请重新评估是否还需要 build tags"
fi

# ── 腿 5：stub 必须**如实报错**（不能静默成功）───────────────────────
if grep -q 'not available - build with -tags' "$ROOT/domains/attachments/storage_backend_s3_stub.go" 2>/dev/null; then
  note_ok "S3 stub 如实报错（不会静默成功）"
else
  note_fail "S3 stub 不再报错 —— 缺后端会静默退化"
fi

# ── 腿 6：容器镜像构建（211 docker 蓝绿引擎）也必须带 build tags ────────
# 2026-12-18 实测：根 Dockerfile 与 deploy-seamless-docker.sh 的 docker build
# 此前都没有 tags ⇒ 211 镜像里 S3/OSS 后端是 stub ⇒ 显式切 minio/s3 时网关
# fail-fast（initAttachmentStorage os.Exit(1)）⇒ 部署起不来。
DOCKERFILE="$ROOT/Dockerfile"
DOCKER_ENGINE="$ROOT/scripts/deploy-seamless-docker.sh"
if [[ -f "$DOCKERFILE" ]] && grep -qE '^ARG BUILD_TAGS=storage_s3,storage_oss$' "$DOCKERFILE" \
   && grep -qE 'go build .*-tags .*BUILD_TAGS' "$DOCKERFILE"; then
  note_ok "Dockerfile 编译带 build tags（默认 storage_s3,storage_oss）"
else
  note_fail "Dockerfile 编译没带 build tags —— 211 容器镜像里 S3/OSS 后端是 stub"
fi
if [[ -f "$DOCKER_ENGINE" ]] && grep -qF 'LLM_GATEWAY_BUILD_TAGS-storage_s3,storage_oss' "$DOCKER_ENGINE" \
   && grep -qF -- '--build-arg "BUILD_TAGS=' "$DOCKER_ENGINE" \
   && grep -qF 'A-Za-z0-9_,-]' "$DOCKER_ENGINE"; then
  note_ok "docker 引擎透传 LLM_GATEWAY_BUILD_TAGS 并有字符集守卫"
else
  note_fail "docker 引擎未透传 build tags 或缺字符集守卫 —— 211 镜像构建会退化成 stub"
fi
if [[ -f "$DOCKER_ENGINE" ]] && bash -n "$DOCKER_ENGINE" 2>/dev/null; then
  note_ok "deploy-seamless-docker.sh 语法通过"
else
  note_fail "deploy-seamless-docker.sh 语法错误（bash -n 失败）"
fi

if [[ $fail -eq 0 ]]; then
  echo "PASS: deploy build-tags contract"
else
  echo "FAIL: deploy build-tags contract" >&2
fi
exit $fail
