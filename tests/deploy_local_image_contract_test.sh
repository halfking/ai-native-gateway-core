#!/usr/bin/env bash
# =============================================================================
# tests/deploy_local_image_contract_test.sh — 211 本地预构建镜像路径契约门
# （2026-12-21 本地镜像构建轮）
#
# 锁的是「本地 Docker 构建 linux/amd64 运行镜像 → 只上传镜像 + 最小载荷 →
# 目标机校验后 docker load 直接起槽」这条新路径的四件事：
#   A. 静态契约：开关默认值（deploy-211.sh 默认 1、引擎侧默认 0 兼容旧路径）、
#      远端分支在 DD_PREBUILT_IMAGE_FILE 非空时跳过 docker build、最小载荷
#      清单、Dockerfile.prebuilt 与根 Dockerfile runtime 阶段同形。
#   B. 本地构建行为（假 docker）：镜像平台强制 linux/amd64、Go 构建容器参数
#      （CGO=1/GOOS=linux/GOARCH=amd64/持久 GOCACHE/build tags 走位置参数）、
#      临时最小构建上下文**不含 .env/.git**、Dockerfile.prebuilt 来自最小上下文、
#      docker save|gzip 产物与 sha256/ID/platform 输出正确。
#   C. 负控：build tags 含非法字符 ⇒ 拒绝；本地基础镜像架构非 amd64 且拉不到 ⇒ 拒绝。
#   D. 目标机侧 dd_load_prebuilt_image 行为（假 docker）：sha256 不符 / 镜像 ID
#      不符 / 平台非 linux/amd64 ⇒ fail-closed 且**不 tag**；成功 ⇒ tag 成
#      $DD_GW_IMAGE、删归档、返回 0。
# =============================================================================
set -uo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
ENGINE="$REPO_ROOT/scripts/deploy-seamless-docker.sh"
LIB="$REPO_ROOT/scripts/lib/deploy-local-image.sh"
WRAPPER="$REPO_ROOT/scripts/deploy-211.sh"
PREBUILT_DOCKERFILE="$REPO_ROOT/Dockerfile.prebuilt"

PASS=0; FAIL=0; FAILED_NAMES=()
ok()  { PASS=$((PASS + 1)); printf '  ✓ %s\n' "$1"; }
bad() { FAIL=$((FAIL + 1)); FAILED_NAMES+=("$1"); printf '  ✗ %s\n' "$1"; }

TMP="$(mktemp -d "${TMPDIR:-/tmp}/deploy-local-image-test.XXXXXX")"
trap 'rm -rf "$TMP"' EXIT

echo "== A. 静态契约 =="
for f in "$ENGINE" "$LIB" "$WRAPPER" "$PREBUILT_DOCKERFILE"; do
  [[ -f "$f" ]] || { bad "缺少文件 $f"; }
done
if /opt/homebrew/bin/bash -n "$ENGINE" 2>/dev/null || bash -n "$ENGINE" 2>/dev/null; then
  ok "引擎语法通过"
else
  bad "引擎语法错误"
fi
bash -n "$LIB" && ok "本地镜像库语法通过" || bad "本地镜像库语法错误"

if grep -q 'DD_LOCAL_IMAGE_BUILD="${DD_LOCAL_IMAGE_BUILD:-1}"' "$WRAPPER"; then
  ok "deploy-211.sh 默认开启本地镜像构建（可用 DD_LOCAL_IMAGE_BUILD=0 回退）"
else
  bad "deploy-211.sh 未默认开启 DD_LOCAL_IMAGE_BUILD=1"
fi
if grep -q 'DD_LOCAL_IMAGE_BUILD="${DD_LOCAL_IMAGE_BUILD:-0}"' "$ENGINE"; then
  ok "引擎侧默认 0（不设开关时旧整仓同步+远端构建路径逐字不变）"
else
  bad "引擎侧 DD_LOCAL_IMAGE_BUILD 默认值不是 0"
fi

# 远端分支：DD_PREBUILT_IMAGE_FILE 非空 ⇒ dd_load_prebuilt_image；且 branch
# 必须在根 Dockerfile 检查/dd_ensure_base_images/build_gateway_image 之前。
python3 - "$ENGINE" <<'PY' > "$TMP/remote_branch.txt"
import re, sys
s = open(sys.argv[1], encoding="utf-8").read()
i_fn = s.index("dd_load_prebuilt_image() {")
# ★ 2026-12-22：分支条件新增「镜像已在目标机」（DD_PREBUILT_IMAGE_PRESENT=1）
m = re.search(r'if \[\[ -n "\$\{DD_PREBUILT_IMAGE_FILE:-\}"[^\n]*\]\]; then\n  dd_load_prebuilt_image', s)
if not m:
    print("BAD")
    sys.exit(0)
i_branch = m.start()
i_df = s.index('if [[ ! -f "$DD_REPO_ROOT/Dockerfile" ]]; then')
i_ensure = s.index("dd_ensure_base_images\n# ── 2026-12-18", i_df)
here = s.index("dd_publish_app_image\n", i_ensure)
# 成功条件：预构建分支在 Dockerfile 检查之前，且分支内（到 dd_publish_app_image 前）
# 含 dd_load_prebuilt_image 与 else，且 build_gateway_image 定义落在 else 侧。
block = s[i_branch:here]
ok = (i_fn < i_branch and i_branch < i_df and "dd_load_prebuilt_image" in block
      and "\nelse\n" in block and "build_gateway_image()" in block
      and 'DD_PREBUILT_IMAGE_PRESENT:-0}" == "1"' in s[i_branch:i_branch + 240])
print("OK" if ok else "BAD")
PY
if grep -q '^OK$' "$TMP/remote_branch.txt"; then
  ok "目标机侧预构建分支先于 Dockerfile 检查/基础镜像/build，且 load 与 build 互斥"
else
  bad "目标机侧预构建分支结构不符合预期（预构建路径仍可能跑 docker build？）"
fi

# 最小载荷清单：远端引擎运行期读取的路径必须在清单里
for p in Dockerfile version.json configs deploy/sql provider/client.go scripts/ops \
         scripts/apply-db-revision-sequence.sh scripts/deploy-lib-resolve.sh \
         scripts/deploy-lib-candidates.sh scripts/deploy-seamless-docker.sh \
         web/dist web/src web-mobile/dist web-mobile/src sql; do
  if grep -qF "      $p" "$ENGINE"; then
    ok "最小载荷清单含 $p"
  else
    bad "最小载荷清单缺 $p"
  fi
done

# Dockerfile.prebuilt 与根 Dockerfile runtime 阶段语义对齐
for pat in '^FROM \${RUNTIME_BASE_IMAGE}' 'WORKDIR /app' 'COPY llm-gateway ./llm-gateway' \
           'COPY web/dist ./web/dist' 'COPY config.example.yaml config.yaml' 'EXPOSE 8781' \
           'HEALTHCHECK' 'USER llmgw:llmgw' 'CMD \["\./llm-gateway"\]'; do
  if grep -qE "$pat" "$PREBUILT_DOCKERFILE"; then
    ok "Dockerfile.prebuilt 含 $pat"
  else
    bad "Dockerfile.prebuilt 缺 $pat"
  fi
done
if grep -v '^[[:space:]]*#' "$PREBUILT_DOCKERFILE" | grep -q 'apk add\|apk update'; then
  bad "Dockerfile.prebuilt 仍在 apk add（本地构建不应依赖网络源）"
else
  ok "Dockerfile.prebuilt 无 apk 网络依赖（alpine base 自带证书+busybox wget）"
fi

echo "== B. 本地构建行为（假 docker） =="
FAKE_REPO="$TMP/repo"
mkdir -p "$FAKE_REPO/web/dist" "$FAKE_REPO/scripts/lib"
printf '<html>dist</html>\n' > "$FAKE_REPO/web/dist/index.html"
printf 'server: {}\n' > "$FAKE_REPO/config.example.yaml"
printf 'FROM alpine:3.22\n' > "$FAKE_REPO/Dockerfile.prebuilt"
printf 'SECRET=should-never-enter-context\n' > "$FAKE_REPO/.env"
printf 'secret\n' > "$FAKE_REPO/.env.local"
mkdir -p "$FAKE_REPO/.git" && printf 'ref\n' > "$FAKE_REPO/.git/HEAD"
FAKE_BIN="$TMP/fake-bin"
mkdir -p "$FAKE_BIN"
cat > "$FAKE_BIN/docker" <<'SH'
#!/usr/bin/env bash
set -eu
printf '%s\n' "$*" >> "$FAKE_DOCKER_LOG"
case "${1:-}" in
  info) exit 0 ;;
  image)
    if [[ "${2:-}" == inspect ]]; then
      if [[ "$*" == *".Os}}/{{.Architecture"* ]]; then
        if [[ "$*" == *"badarch"* ]]; then echo linux/arm64; else echo linux/amd64; fi
        exit 0
      fi
      if [[ "$*" == *"{{.Id}}"* ]]; then
        case "$*" in
          *"$FAKE_REF"*) echo "${FAKE_IMAGE_ID:-sha256:1111111111111111111111111111111111111111111111111111111111111111}" ;;
          *) echo "sha256:2222222222222222222222222222222222222222222222222222222222222222" ;;
        esac
        exit 0
      fi
      exit 0
    fi
    ;;
  pull)
    [[ -n "${FAKE_PULL_OK:-}" ]] && exit 0
    echo "pull denied by stub" >&2; exit 1 ;;
  load)
    cat >/dev/null 2>&1 || true
    exit 0 ;;
  run)
    # 记录构建上下文目录并模拟容器产出二进制
    if [[ -n "${FAKE_CTX_DIR:-}" && -d "$FAKE_CTX_DIR" ]]; then
      find "$FAKE_CTX_DIR" -mindepth 1 -maxdepth 3 | sort > "$FAKE_CTX_LIST"
    fi
    mkdir -p "$FAKE_REPO/.build-local/prebuilt-image"
    printf 'MZfake-binary\n' > "$FAKE_REPO/.build-local/prebuilt-image/llm-gateway"
    exit 0 ;;
  build)
    # 找到最后一个参数（context 目录），落盘内容清单供测试断言
    for a in "$@"; do :; done
    [[ -n "${FAKE_CTX_LIST:-}" ]] && find "$a" -mindepth 1 -maxdepth 3 | sort > "$FAKE_CTX_LIST"
    cp -R "$a" "$FAKE_CTX_COPY"
    exit 0 ;;
  save)
    printf 'FAKE-IMAGE-TAR-CONTENT\n' ;;
  tag)
    exit 0 ;;
  *)
    exit 0 ;;
esac
SH
chmod +x "$FAKE_BIN/docker"

run_local_build() { # run_local_build <镜像引用> <输出tar> [额外 env...]
  local ref="$1" out="$2"; shift 2
  (
    set -euo pipefail
    export PATH="$FAKE_BIN:$PATH"
    export DD_TARGET=local-test
    export FAKE_DOCKER_LOG="$TMP/docker.log"
    export FAKE_REPO="$FAKE_REPO"
    export FAKE_REF="$ref"
    export DD_REPO_ROOT="$FAKE_REPO"
    log()  { :; }
    warn() { :; }
    die()  { printf 'DIED:%s\n' "$*" >&2; exit 9; }
    # shellcheck source=../scripts/lib/deploy-local-image.sh
    source "$LIB"
    DD_BUILD_TAGS="${FAKE_BUILD_TAGS-storage_s3,storage_oss}"
    dd_local_build_prebuilt_image "$FAKE_REPO" "$ref" "$out"
    printf '%s|%s|%s\n' "$DD_LOCAL_IMAGE_ID" "$DD_LOCAL_IMAGE_PLATFORM" "$DD_LOCAL_IMAGE_SHA256"
  )
}

: > "$TMP/docker.log"
export FAKE_CTX_LIST="$TMP/ctx-list.txt" FAKE_CTX_COPY="$TMP/ctx-copy"
out_b="$(run_local_build 'llm-gateway-local:testsha' "$TMP/out.tar.gz")" || true
if [[ "$out_b" == sha256:1111111111111111111111111111111111111111111111111111111111111111\|linux/amd64\|* ]]; then
  ok "本地构建输出 ID / platform / sha256"
else
  bad "本地构建输出不符合预期：${out_b:-<空>}"
fi
GOT_SHA=""
if [[ -f "$TMP/out.tar.gz" ]]; then
  if command -v sha256sum >/dev/null 2>&1; then
    GOT_SHA="$(sha256sum "$TMP/out.tar.gz" | awk '{print $1}')"
  else
    GOT_SHA="$(shasum -a 256 "$TMP/out.tar.gz" | awk '{print $1}')"
  fi
fi
if [[ -n "$GOT_SHA" && "$GOT_SHA" == "${out_b##*|}" ]]; then
  ok "归档 sha256 与 DD_LOCAL_IMAGE_SHA256 一致"
else
  bad "归档 sha256 不一致或归档缺失（got=${GOT_SHA:-空} want=${out_b##*|}）"
fi
if grep -q -- '--platform linux/amd64' "$TMP/docker.log" && grep -q -- 'CGO_ENABLED=1' "$TMP/docker.log" \
   && grep -q -- 'GOOS=linux' "$TMP/docker.log" && grep -q -- 'GOARCH=amd64' "$TMP/docker.log" \
   && grep -q -- 'GOCACHE=/tmp/go-build-cache' "$TMP/docker.log" \
   && grep -q -- '.build-local/.gocache-linux-amd64:/tmp/go-build-cache' "$TMP/docker.log"; then
  ok "Go 构建容器参数：linux/amd64 + CGO=1 + GOOS/GOARCH + 持久 GOCACHE 挂载"
else
  bad "Go 构建容器参数缺项（见 $TMP/docker.log）"
fi
if grep -q -- 'storage_s3,storage_oss' "$TMP/docker.log"; then
  ok "build tags 作为位置参数传给容器 shell（不拼命令串）"
else
  bad "build tags 未传给本地 Go 构建"
fi
if [[ -f "$TMP/ctx-list.txt" ]]; then
  if grep -q '/\.env$\|/\.env\.local$\|/\.git/' "$TMP/ctx-list.txt"; then
    bad "本地镜像构建上下文泄漏了 .env/.env.local/.git"
  else
    ok "本地镜像构建上下文不含 .env* / .git"
  fi
  if grep -q '/llm-gateway$' "$TMP/ctx-list.txt" && grep -q '/web/dist/index.html$' "$TMP/ctx-list.txt" \
     && grep -q '/config.example.yaml$' "$TMP/ctx-list.txt" && grep -q '/Dockerfile.prebuilt$' "$TMP/ctx-list.txt"; then
    ok "构建上下文只含二进制 + web/dist + config.example.yaml + Dockerfile.prebuilt"
  else
    bad "构建上下文缺项：$(tr '\n' ' ' < "$TMP/ctx-list.txt")"
  fi
else
  bad "假 docker 未捕获到镜像构建上下文"
fi

echo "== C. 负控 =="
: > "$TMP/docker.log"
rc_tags=0
(
  set -euo pipefail
  export PATH="$FAKE_BIN:$PATH" FAKE_DOCKER_LOG="$TMP/docker.log" FAKE_REPO="$FAKE_REPO"
  DD_TARGET=local-test; log(){ :; }; warn(){ :; }; die(){ exit 9; }
  source "$LIB"
  DD_BUILD_TAGS='storage_s3;rm -rf /'
  dd_local_build_prebuilt_image "$FAKE_REPO" 'x:y' "$TMP/bad.tar.gz"
) >/dev/null 2>&1 || rc_tags=$?
if [[ "$rc_tags" != "0" && ! -s "$TMP/docker.log" ]]; then
  ok "非法 build tags 在调用 docker 之前即拒绝"
else
  bad "非法 build tags 未被拒绝（rc=${rc_tags}，docker 调用数=$(wc -l < "$TMP/docker.log" | tr -d ' ')）"
fi

# 架构不对且 pull 失败 ⇒ die（不能拿 arm64 冒充 amd64）
rc_arch=0
(
  set -euo pipefail
  export PATH="$FAKE_BIN:$PATH" FAKE_DOCKER_LOG="$TMP/docker.log" FAKE_REPO="$FAKE_REPO"
  DD_TARGET=local-test; log(){ :; }; warn(){ :; }; die(){ printf 'DIED:%s\n' "$*" >&2; exit 9; }
  source "$LIB"
  DD_LOCAL_GO_BASE_IMAGE='badarch/golang:1.27.4'
  DD_LOCAL_RUNTIME_BASE_IMAGE='badarch/alpine:3.22'
  dd_local_build_prebuilt_image "$FAKE_REPO" 'x:y' "$TMP/badarch.tar.gz"
) >/dev/null 2>&1 || rc_arch=$?
if [[ "$rc_arch" == "9" ]]; then
  ok "基础镜像架构非 linux/amd64 且拉不到 ⇒ die（fail-closed）"
else
  bad "架构不对时未 fail-closed（rc=${rc_arch}）"
fi

echo "== D2. 仓库根 .build-local 是符号链接（干净工作树部署） =="
# 背景：干净工作树把 .build-local 符号链接到主仓缓存目录。整树 bind mount 进容器后，
#   容器里的 /src/.build-local 是**悬空**链接 ⇒ 旧实现 `-o /src/.build-local/...` 会以
#   `mkdir /src/.build-local: file exists` 失败（报错指不到真因）。
# 期望：宿主侧解析**真实路径**挂载，容器内输出走独立挂载 /out。
LINK_REPO="$TMP/link-repo"
SHARED_BL="$TMP/shared-build-local"
rm -rf "$LINK_REPO" "$SHARED_BL"
mkdir -p "$LINK_REPO/web/dist" "$SHARED_BL"
printf 'x\n' > "$LINK_REPO/Dockerfile.prebuilt"
printf 'x\n' > "$LINK_REPO/config.example.yaml"
printf '<html>\n' > "$LINK_REPO/web/dist/index.html"
ln -s "$SHARED_BL" "$LINK_REPO/.build-local"
SHARED_BL_REAL="$(cd "$SHARED_BL" && pwd -P)"

run_local_build_in() { # run_local_build_in <repo> <ref> <out>
  local repo="$1" ref="$2" out="$3"
  (
    set -euo pipefail
    export PATH="$FAKE_BIN:$PATH"
    export DD_TARGET=local-test
    export FAKE_DOCKER_LOG="$TMP/docker.log"
    export FAKE_REPO="$repo"
    export FAKE_REF="$ref"
    export DD_REPO_ROOT="$repo"
    log()  { :; }
    warn() { :; }
    die()  { printf 'DIED:%s\n' "$*" >&2; exit 9; }
    # shellcheck source=../scripts/lib/deploy-local-image.sh
    source "$LIB"
    DD_BUILD_TAGS="${FAKE_BUILD_TAGS-storage_s3,storage_oss}"
    dd_local_build_prebuilt_image "$repo" "$ref" "$out"
    printf '%s|%s|%s\n' "$DD_LOCAL_IMAGE_ID" "$DD_LOCAL_IMAGE_PLATFORM" "$DD_LOCAL_IMAGE_SHA256"
  )
}

: > "$TMP/docker.log"
rc_link=0
out_link="$(run_local_build_in "$LINK_REPO" 'llm-gateway-local:linksha' "$TMP/link.tar.gz")" || rc_link=$?
if [[ "$rc_link" == "0" && "$out_link" == sha256:1111111111111111111111111111111111111111111111111111111111111111\|linux/amd64\|* ]]; then
  ok "符号链接 .build-local ⇒ 本地构建仍成功（ID / platform / sha256 正常）"
else
  bad "符号链接 .build-local 构建失败（rc=${rc_link}，out=${out_link:-<空>}）"
fi
if grep -qF -- "-v ${SHARED_BL_REAL}/.gocache-linux-amd64:/tmp/go-build-cache" "$TMP/docker.log" \
   && grep -qF -- "-v ${SHARED_BL_REAL}/prebuilt-image:/out" "$TMP/docker.log"; then
  ok "符号链接场景：GOCACHE 与产物目录按**真实路径**挂载（不穿过悬空链接）"
else
  bad "符号链接场景挂载源不是真实路径（log=$(tr '\n' ' ' < "$TMP/docker.log")）"
fi
if grep -qF -- '-o /out/llm-gateway' "$TMP/docker.log" && ! grep -qF -- '/src/.build-local' "$TMP/docker.log"; then
  ok "符号链接场景：容器内输出走 /out，不再写 /src/.build-local"
else
  bad "容器内仍写 /src/.build-local 或未走 /out（log=$(tr '\n' ' ' < "$TMP/docker.log")）"
fi
if [[ -L "$LINK_REPO/.build-local" ]]; then
  ok "符号链接本身未被脚本改写（仍是链接）"
else
  bad "脚本改写了 .build-local（不再是符号链接）"
fi
# 负控：悬空符号链接（目标不存在）⇒ 必须 fail-closed，且不得调用 docker run
DANGLING_REPO="$TMP/dangling-repo"
rm -rf "$DANGLING_REPO"
mkdir -p "$DANGLING_REPO/web/dist"
printf 'x\n' > "$DANGLING_REPO/Dockerfile.prebuilt"
printf 'x\n' > "$DANGLING_REPO/config.example.yaml"
printf '<html>\n' > "$DANGLING_REPO/web/dist/index.html"
ln -s "$TMP/no-such-build-local" "$DANGLING_REPO/.build-local"
: > "$TMP/docker.log"
rc_dangling=0
run_local_build_in "$DANGLING_REPO" 'llm-gateway-local:dangsha' "$TMP/dang.tar.gz" >/dev/null 2>&1 || rc_dangling=$?
if [[ "$rc_dangling" == "9" ]] && ! grep -q -- '^run ' "$TMP/docker.log"; then
  ok "悬空符号链接 .build-local ⇒ fail-closed（未起构建容器）"
else
  bad "悬空符号链接未 fail-closed（rc=${rc_dangling}）"
fi

echo "== D. 目标机侧 dd_load_prebuilt_image（假 docker） =="
sed -n '/^dd_load_prebuilt_image() {/,/^}/p' "$ENGINE" > "$TMP/load-fn.sh"
if [[ ! -s "$TMP/load-fn.sh" ]]; then
  bad "无法从引擎抽取 dd_load_prebuilt_image"
else
  ok "已从引擎抽取真实 dd_load_prebuilt_image"
fi

# 生成一份真实 gzip 归档（内容随意，假 docker load 不解析）
printf 'fake-image-archive' | gzip -c > "$TMP/img.tar.gz"
IMG_SHA="$(if command -v sha256sum >/dev/null 2>&1; then sha256sum "$TMP/img.tar.gz" | awk '{print $1}'; else shasum -a 256 "$TMP/img.tar.gz" | awk '{print $1}'; fi)"

run_load_case() { # run_load_case <sha> <id> <platform> <archive copy path> [stub 返回的加载镜像 ID]
  local sha="$1" id="$2" plat="$3" arc="$4" stub_id="${5:-$2}"
  (
    set -euo pipefail
    DD_TARGET=t
    DD_PREBUILT_IMAGE_FILE="$arc"
    DD_PREBUILT_IMAGE_SHA256="$sha"
    DD_PREBUILT_IMAGE_REF='llm-gateway-local:test'
    DD_PREBUILT_IMAGE_ID="$id"
    DD_GW_IMAGE='llm-gateway-211:latest'
    log(){ :; }
    die(){ printf 'DIED:%s\n' "$*" >&2; exit 9; }
    DOCKER_LOG="$TMP/load-docker.log"
    : > "$DOCKER_LOG"
    docker() {
      printf 'DOCKER %s\n' "$*" >> "$DOCKER_LOG"
      case "${1:-}" in
        load) cat >/dev/null 2>&1 || true; return 0 ;;
        image)
          if [[ "${2:-}" == inspect ]]; then
            if [[ "$*" == *"{{.Id}}"* ]]; then echo "${CASE_ID}"; return 0; fi
            if [[ "$*" == *"Os}}/{{.Architecture"* ]]; then echo "${CASE_PLAT}"; return 0; fi
            [[ -n "${CASE_INSPECT_MISSING:-}" ]] && return 1
            return 0
          fi ;;
      esac
      return 0
    }
    export CASE_ID="$stub_id" CASE_PLAT="$plat"
    # shellcheck disable=SC1090
    source "$TMP/load-fn.sh"
    dd_load_prebuilt_image
  )
}

# 正控
cp "$TMP/img.tar.gz" "$TMP/ok.tar.gz"
rc=0
run_load_case "$IMG_SHA" 'sha256:aaaa' 'linux/amd64' "$TMP/ok.tar.gz" >/dev/null 2>&1 || rc=$?
if [[ "$rc" == "0" ]] && grep -q 'DOCKER tag llm-gateway-local:test llm-gateway-211:latest' "$TMP/load-docker.log" \
   && [[ ! -e "$TMP/ok.tar.gz" ]]; then
  ok "校验通过 ⇒ docker load → 校验 ID/平台 → tag 成 DD_GW_IMAGE → 删除归档"
else
  bad "正控失败（rc=${rc}，log=$(tr '\n' ' ' < "$TMP/load-docker.log")）"
fi
# 负控：sha 不一致
cp "$TMP/img.tar.gz" "$TMP/badsha.tar.gz"
rc=0
run_load_case '0000000000000000000000000000000000000000000000000000000000000000' 'sha256:aaaa' 'linux/amd64' "$TMP/badsha.tar.gz" >/dev/null 2>&1 || rc=$?
if [[ "$rc" == "9" ]] && ! grep -q 'DOCKER load' "$TMP/load-docker.log" && ! grep -q 'DOCKER tag' "$TMP/load-docker.log"; then
  ok "sha256 不一致 ⇒ 未 docker load、未 tag（fail-closed）"
else
  bad "sha256 不一致未 fail-closed（rc=${rc}）"
fi
# 负控：镜像 ID 不一致
cp "$TMP/img.tar.gz" "$TMP/badid.tar.gz"
rc=0
run_load_case "$IMG_SHA" 'sha256:expected' 'linux/amd64' "$TMP/badid.tar.gz" 'sha256:loaded-different' >/dev/null 2>&1 || rc=$?
if [[ "$rc" == "9" ]] && ! grep -q 'DOCKER tag' "$TMP/load-docker.log"; then
  ok "镜像 ID 不一致 ⇒ 拒绝启动（未 tag）"
else
  bad "镜像 ID 不一致未拒绝（rc=${rc}）"
fi
# 负控：平台非 amd64
cp "$TMP/img.tar.gz" "$TMP/badplat.tar.gz"
rc=0
run_load_case "$IMG_SHA" 'sha256:aaaa' 'linux/arm64' "$TMP/badplat.tar.gz" >/dev/null 2>&1 || rc=$?
if [[ "$rc" == "9" ]] && ! grep -q 'DOCKER tag' "$TMP/load-docker.log"; then
  ok "平台非 linux/amd64 ⇒ 拒绝启动（未 tag）"
else
  bad "平台非 linux/amd64 未拒绝（rc=${rc}）"
fi

echo "=========================================="
if [[ $FAIL -eq 0 ]]; then
  printf 'PASS: 本地预构建镜像契约门（%d 项）\n' "$PASS"
  exit 0
else
  printf 'FAIL: %d 项失败（通过 %d）\n' "$FAIL" "$PASS" >&2
  printf '失败项: %s\n' "${FAILED_NAMES[*]}" >&2
  exit 1
fi
