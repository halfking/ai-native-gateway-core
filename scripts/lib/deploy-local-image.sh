# shellcheck shell=bash
# scripts/lib/deploy-local-image.sh — 本地构建 linux/amd64 网关运行镜像（预构建路径）
#
# 被 scripts/deploy-seamless-docker.sh 的 --via 分支在 DD_LOCAL_IMAGE_BUILD=1 时
# source（只在**部署机**侧运行；目标机永远不 source 本文件）。
#
# ── 为什么需要它（2026-12-21 本地镜像构建轮）──────────────────────────────
# 旧 211 部署链路（--via）每次都要：
#   ① 整仓 tar 同步到 211（实测同步清单 34,903 文件 / ~9.5GB，含未剪枝的
#      binaries/ 等本地残留）；
#   ② 在 211 上 docker build 根 Dockerfile：apk add nodejs npm + npm install +
#      npm run build + apk add gcc musl-dev + CGO=1 go build。
# 目标机没有本地 Go 构建缓存，每次部署都是冷编译 + 网络拉包，慢且脆弱。
#
# 本库把「编译 + 打包镜像」搬到部署机本地（Docker 跨平台 linux/amd64）：
#   · Go 二进制：docker run --platform linux/amd64 <Go 构建镜像> CGO=1 go build，
#     GOCACHE 持久化在仓内 `.build-local/.gocache-linux-amd64`（跨次复用；
#     与仓内 gocache 脚本族隔离门一致）；
#   · 运行时镜像：把二进制 + web/dist + config.example.yaml 放进**临时最小
#     构建上下文**（不含 .env* / .git / 源码），用 Dockerfile.prebuilt 打出
#     linux/amd64 运行时镜像（无 apk 网络依赖，base alpine:3.22 自带证书）。
#
# 输出（成功时设置以下全局变量，供引擎上传与远端校验）：
#   DD_LOCAL_IMAGE_ID       镜像 ID（sha256:…）
#   DD_LOCAL_IMAGE_PLATFORM 期望为 linux/amd64
#   DD_LOCAL_IMAGE_SHA256   归档 tar.gz 的 sha256
#
# 输入（由引擎设置）：
#   DD_REPO_ROOT, DD_BUILD_TAGS
#   DD_LOCAL_GO_BASE_IMAGE      默认自动：本地已有 kx-base/golang:1.27.4-alpine-amd64
#                               则用它，否则 golang:1.27.4-alpine
#   DD_LOCAL_RUNTIME_BASE_IMAGE 默认 alpine:3.22
#
# ★ 本文件不调用外部的 deploy-lib（本地部署机可能没有共享 deploy-lib 检出），
#   自带基础镜像解析（本地 inspect → 离线 tar load → docker pull --platform）。

# 可移植 sha256（macOS 默认只有 shasum，Linux 有 sha256sum）。
dd_local_image_sha256() {
  local f="$1"
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$f" | awk '{print $1}'
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$f" | awk '{print $1}'
  else
    die "本机没有 sha256sum/shasum，无法计算镜像归档 sha256"
  fi
}

# 返回 "<os>/<arch>"（镜像不在本地时输出空串）。
dd_local_image_arch() {
  docker image inspect --format '{{.Os}}/{{.Architecture}}' "$1" 2>/dev/null || true
}

# dd_local_ensure_amd64_image <角色> <镜像名> [离线tar路径...]
#   保证本地存在该镜像且平台为 linux/amd64：
#     ① 本地已有且 amd64 ⇒ 直接用；
#     ② 给了离线 tar 且文件存在 ⇒ docker load 后再判（接受 .tar / .tar.gz）；
#     ③ 否则 docker pull --platform linux/amd64（要求镜像名可被 docker 解析）。
#   任一环节平台仍不是 amd64 ⇒ die（不拿 arm64 镜像冒充目标平台）。
dd_local_ensure_amd64_image() {
  local role="$1" img="$2"; shift 2
  local arch tb
  arch="$(dd_local_image_arch "$img")"
  if [[ "$arch" == "linux/amd64" ]]; then
    log "本地 ${role} 基础镜像：${img}（${arch}）"
    return 0
  fi
  if [[ -n "$arch" ]]; then
    warn "本地 ${role} 基础镜像 ${img} 平台是 ${arch}（需要 linux/amd64）⇒ 尝试重新获取 amd64"
  fi
  for tb in "$@"; do
    [[ -n "$tb" && -f "$tb" ]] || continue
    log "从离线包加载 ${role} 基础镜像：${tb}"
    case "$tb" in
      *.tar.gz|*.tgz) gunzip -c "$tb" | docker load >/dev/null || die "docker load 失败：${tb}" ;;
      *.tar.zst)      command -v zstd >/dev/null 2>&1 || die "缺少 zstd，无法解压 ${tb}"; zstd -dc "$tb" | docker load >/dev/null || die "docker load 失败：${tb}" ;;
      *)              docker load -i "$tb" >/dev/null || die "docker load 失败：${tb}" ;;
    esac
    arch="$(dd_local_image_arch "$img")"
    if [[ "$arch" == "linux/amd64" ]]; then
      log "本地 ${role} 基础镜像就绪：${img}（${arch}，来自 ${tb}）"
      return 0
    fi
  done
  log "本地缺少可用的 ${role} 基础镜像 ${img}（linux/amd64），尝试 docker pull --platform linux/amd64 …"
  if ! docker pull --platform linux/amd64 "$img" >/dev/null; then
    die "无法获取 ${role} 基础镜像 ${img}（linux/amd64）：本地无缓存、离线包未命中、docker pull 失败。可显式指定 DD_LOCAL_GO_BASE_IMAGE / DD_LOCAL_RUNTIME_BASE_IMAGE，或先 docker load 对应 amd64 镜像（如 ~/work/docker-base-images/lang-base/kx-base-golang-1.27.4-alpine-amd64.tar.gz），或设 DD_LOCAL_IMAGE_BUILD=0 回退目标机构建。"
  fi
  arch="$(dd_local_image_arch "$img")"
  [[ "$arch" == "linux/amd64" ]] || die "拉取后的 ${role} 基础镜像 ${img} 平台是 ${arch:-<缺失>}（需要 linux/amd64）"
  log "本地 ${role} 基础镜像就绪：${img}（${arch}，docker pull）"
}

# dd_local_build_prebuilt_image <仓库根> <镜像引用> <输出tar.gz路径>
#   结果写入全局 DD_LOCAL_IMAGE_ID / DD_LOCAL_IMAGE_PLATFORM / DD_LOCAL_IMAGE_SHA256。
dd_local_build_prebuilt_image() {
  local repo_root="$1" ref="$2" out_tar="$3"
  local build_tags="${DD_BUILD_TAGS-storage_s3,storage_oss}"
  if [[ -n "$build_tags" && ! "$build_tags" =~ ^[A-Za-z0-9_,-]+$ ]]; then
    die "LLM_GATEWAY_BUILD_TAGS 含非法字符（只允许字母数字/下划线/逗号/连字符）: ${build_tags}"
  fi
  command -v docker >/dev/null 2>&1 || die "本机没有 docker，无法本地构建镜像（可设 DD_LOCAL_IMAGE_BUILD=0 回退旧路径）"
  docker info >/dev/null 2>&1 || die "本机 docker 守护进程不可用（docker info 失败）"

  local runtime_base="${DD_LOCAL_RUNTIME_BASE_IMAGE:-alpine:3.22}"
  local go_base="${DD_LOCAL_GO_BASE_IMAGE:-}"
  if [[ -z "$go_base" ]]; then
    if [[ "$(dd_local_image_arch 'kx-base/golang:1.27.4-alpine-amd64')" == "linux/amd64" ]]; then
      go_base='kx-base/golang:1.27.4-alpine-amd64'
    else
      go_base='golang:1.27.4-alpine'
    fi
  fi
  local base_dir_new="${HOME}/work/docker-base-images/lang-base"
  local base_dir_old="${HOME}/work/docker-base-image/lang-base"
  dd_local_ensure_amd64_image "Go 构建" "$go_base" \
    "${base_dir_new}/kx-base-golang-1.27.4-alpine-amd64.tar.gz" \
    "${base_dir_old}/kx-base-golang-1.27.4-alpine-amd64.tar.gz"
  dd_local_ensure_amd64_image "运行时" "$runtime_base" \
    "${base_dir_new}/alpine-3.22-amd64.tar.gz" \
    "${base_dir_new}/alpine-3.22.tar.gz" \
    "${base_dir_old}/alpine-3.22-amd64.tar.gz" \
    "${base_dir_old}/alpine-3.22.tar.gz"

  [[ -f "$repo_root/Dockerfile.prebuilt" ]] || die "缺少 $repo_root/Dockerfile.prebuilt（本地镜像打包模板）"
  [[ -f "$repo_root/config.example.yaml" ]] || die "缺少 $repo_root/config.example.yaml"
  [[ -f "$repo_root/web/dist/index.html" ]] || die "缺少 $repo_root/web/dist/index.html（前端未构建？先跑 dd_build_web_dist）"

  # ★ 2026-12-22（干净工作树部署轮）：`.build-local` 可能是**符号链接**（把干净工作树
  #   指向主仓的 GOCACHE / 产物目录，复用编译缓存）。整树 bind mount 进容器后，
  #   容器里的 `/src/.build-local` 是**悬空**链接（它的目标路径在容器内不存在）⇒
  #   原先 `-o /src/.build-local/prebuilt-image/llm-gateway` 会以
  #   `mkdir /src/.build-local: file exists` 失败，而这个报错完全指不到真因。
  #   修法两条（一起用）：
  #     ① 宿主侧在 `.build-local` 是符号链接时改用**真实路径**（docker -v 的源不再
  #        穿过悬空链接）；真实目录时**逐字保持原路径**（既有契约测试断言不变）。
  #     ② 容器内输出改走**独立挂载 `/out`**，不再写 `/src` 内的 `.build-local`
  #        ⇒ 与「/src 内该路径是否可写」彻底解耦。
  # ★ 注意：`_bl` 与 `build_local` 必须**分两条 local 声明**——同一条 `local a=… b=$a`
  #   里，bash 会先完成整行词展开再赋值 ⇒ `$a` 展开为空（2026-12-22 首次实现踩过）。
  local _bl="$repo_root/.build-local" _bl_real=""
  local build_local="$_bl"
  if [[ -L "$_bl" ]]; then
    _bl_real="$(cd "$_bl" 2>/dev/null && pwd -P || true)"
    [[ -n "$_bl_real" && -d "$_bl_real" ]] \
      || die "仓库根的 .build-local 是符号链接但解析不出真实目录：${_bl}（目标不存在或不可进入）。请改成真实目录，或删掉该链接让脚本自建。"
    build_local="$_bl_real"
    log "仓库根 .build-local 是符号链接 ⇒ 改用真实目录 ${build_local}（容器内输出走独立挂载 /out）"
  fi

  # 专用 Go 缓存（仓内约定 `.build-local/.gocache-*`）：非符号链接时直接用仓内字面路径；
  # `.build-local` 是符号链接时沿用解析后的真实目录（避免容器内悬空链接）。
  local gocache="$repo_root/.build-local/.gocache-linux-amd64"
  if [[ "$build_local" != "$repo_root/.build-local" ]]; then
    gocache="$build_local/.gocache-linux-amd64"
  fi
  local artifact_dir="$build_local/prebuilt-image"
  mkdir -p "$gocache" "$artifact_dir" || die "无法创建本地构建目录：$gocache / $artifact_dir"
  rm -f "$artifact_dir/llm-gateway"

  log "本地编译 Go 二进制（linux/amd64, CGO=1, tags=${build_tags:-<none>}, GOCACHE=${gocache}）…"
  local t0 t1
  t0="$(date +%s)"
  # GOCACHE 挂进容器 `/tmp/go-build-cache`（宿主机持久目录）；容器内不带 GOPATH
  # 网络依赖（GOPROXY=off + vendor）。
  # ★ 传给 sh -c 的 build_tags 走位置参数 $1（不拼进命令串 ⇒ 无注入面）。
  docker run --rm --platform linux/amd64 \
    -v "$repo_root:/src" -w /src \
    -v "$gocache:/tmp/go-build-cache" \
    -v "$artifact_dir:/out" \
    -e CGO_ENABLED=1 -e GOOS=linux -e GOARCH=amd64 \
    -e GOCACHE=/tmp/go-build-cache -e GOTOOLCHAIN=local -e GOPROXY=off \
    "$go_base" sh -c '
      set -eu
      if ! command -v gcc >/dev/null 2>&1; then
        sed -i -e "s|dl-cdn.alpinelinux.org|mirrors.aliyun.com|g" -e "s|mirrors.tuna.tsinghua.edu.cn|mirrors.aliyun.com|g" /etc/apk/repositories
        apk add --no-cache gcc musl-dev
      fi
      if [ -n "${1:-}" ]; then
        go build -mod=vendor -tags "$1" -trimpath -buildvcs=false -ldflags="-s -w" -o /out/llm-gateway ./cmd/gateway
      else
        go build -mod=vendor -trimpath -buildvcs=false -ldflags="-s -w" -o /out/llm-gateway ./cmd/gateway
      fi
    ' _ "$build_tags" || die "本地 Go 构建失败（容器 ${go_base} --platform linux/amd64）。★ 若报错形如 mkdir /src/.build-local: file exists ⇒ 仓库根 .build-local 是符号链接且在容器内悬空；本版本已改走独立挂载 /out，出现该报错说明本文件被回退。"
  t1="$(date +%s)"
  [[ -s "$artifact_dir/llm-gateway" ]] || die "本地 Go 构建未产出二进制：$artifact_dir/llm-gateway"
  log "本地 Go 二进制就绪（$((t1 - t0))s，$(du -h "$artifact_dir/llm-gateway" | awk '{print $1}')）"

  # ── 临时最小构建上下文（绝不复用仓根上下文：仓根有 .env* 未进 .dockerignore）──
  local ctx=""
  ctx="$(mktemp -d "${TMPDIR:-/tmp}/dd-prebuilt-ctx.XXXXXX")" || die "创建临时镜像构建上下文失败"
  mkdir -p "$ctx/web"
  cp "$artifact_dir/llm-gateway" "$ctx/llm-gateway" || { rm -rf "$ctx"; die "复制二进制到构建上下文失败"; }
  cp -R "$repo_root/web/dist" "$ctx/web/dist" || { rm -rf "$ctx"; die "复制 web/dist 到构建上下文失败"; }
  cp "$repo_root/config.example.yaml" "$ctx/config.example.yaml" || { rm -rf "$ctx"; die "复制 config.example.yaml 到构建上下文失败"; }
  cp "$repo_root/Dockerfile.prebuilt" "$ctx/Dockerfile.prebuilt" || { rm -rf "$ctx"; die "复制 Dockerfile.prebuilt 到构建上下文失败"; }

  log "本地打包运行时镜像 ${ref}（runtime=${runtime_base}，平台 linux/amd64）…"
  local t2 t3
  t2="$(date +%s)"
  if ! docker build --platform linux/amd64 \
      -f "$ctx/Dockerfile.prebuilt" \
      --build-arg "RUNTIME_BASE_IMAGE=${runtime_base}" \
      -t "$ref" "$ctx"; then
    rm -rf "$ctx"
    die "本地 docker build 失败（Dockerfile.prebuilt，runtime=${runtime_base}）"
  fi
  rm -rf "$ctx"
  t3="$(date +%s)"

  DD_LOCAL_IMAGE_PLATFORM="$(docker image inspect --format '{{.Os}}/{{.Architecture}}' "$ref" 2>/dev/null || true)"
  [[ "$DD_LOCAL_IMAGE_PLATFORM" == "linux/amd64" ]] || die "本地构建的镜像平台是 ${DD_LOCAL_IMAGE_PLATFORM:-<缺失>}（期望 linux/amd64）⇒ 拒绝上传"
  DD_LOCAL_IMAGE_ID="$(docker image inspect --format '{{.Id}}' "$ref")"
  [[ -n "$DD_LOCAL_IMAGE_ID" ]] || die "取不到本地镜像 ID：$ref"

  mkdir -p "$(dirname "$out_tar")"
  log "导出镜像归档（docker save | gzip）→ ${out_tar} …"
  local t4 t5
  t4="$(date +%s)"
  if ! docker save "$ref" | gzip -1 > "$out_tar"; then
    rm -f "$out_tar"
    die "导出镜像归档失败：$out_tar"
  fi
  t5="$(date +%s)"
  [[ -s "$out_tar" ]] || { rm -f "$out_tar"; die "镜像归档为空：$out_tar"; }
  DD_LOCAL_IMAGE_SHA256="$(dd_local_image_sha256 "$out_tar")"
  [[ -n "$DD_LOCAL_IMAGE_SHA256" ]] || die "计算镜像归档 sha256 失败：$out_tar"
  log "本地镜像就绪：${ref}（id=${DD_LOCAL_IMAGE_ID:0:19}…, platform=${DD_LOCAL_IMAGE_PLATFORM}, build=$((t3 - t2))s, save=$((t5 - t4))s, 归档=$(du -h "$out_tar" | awk '{print $1}'), sha256=${DD_LOCAL_IMAGE_SHA256:0:12}…）"
}
