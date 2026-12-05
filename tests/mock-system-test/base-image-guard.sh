#!/bin/bash
# =====================================================================
# mock-only 栈的**基础镜像守卫**（★ 2026-12-05 L354 轮 ★）
# =====================================================================
# ★ 为什么要有这个文件：★ `MOCK_GO_IMAGE` / `MOCK_RUNTIME_IMAGE` /
# ★ `MOCK_PG_IMAGE` 这些变量名**长得像「产物镜像」**、★ 实则是「**构建基础镜像**」★
# ★ ⇒ ★ 而 harness 自己的用法注记里**没有一句话点破这一点** ⇒ ★ 于是调用方很容易
# ★ 把「产物镜像」传进去（★ 本轮实测就踩了 ★）★
#
# ★ ★★ 【★ 本轮实测的失败形态（★ 2026-12-05 16:4x ★）★★】★★：
# ★ `MOCK_GO_IMAGE=lgw-mock-only-gateway:local bash run-mock-only.sh up`
# ★ ⇒ ★ mock-upstream 的构建报
# ★   `process "/bin/sh -c CGO_ENABLED=0 GOOS=linux … go build …" did not complete
# ★    successfully: exit code: 127`
# ★ ⇒ ★ **exit 127 ＝ 容器里没有 `go` 这个命令** ⇒ ★ 因为那个镜像是**网关产物**
# ★   （★ 里面只有编译好的二进制、★ **没有 go 工具链** ★）
# ★ ⇒ ★ 而报错信息只说「构建失败」、★ **完全看不出是「传错了镜像」** ★
# ★ ⇒ ★ 而它**第一次能起栈**是靠 buildkit 的**陈旧缓存**掩盖的 ★
# ★   （★ 上下文一变、★ 缓存失效、★ 那个 RUN 层真跑、★ 就炸了 ★）★
#
# ★ ⇒ ★ 所以：★ **起栈前主动验一次** ★ —— ★ 基础镜像必须真的是基础镜像 ★
#
# ★ ★★ 【★ 守卫的两道判据（★ 分开、★ 各管一件事 ★）★★】★★：
# ★   ① **形状判据**：★ 镜像**不许**是 mock 栈自己的产物镜像 ★
# ★      （★ 查标签、★ 再查产物标记文件 —— ★ 标签可以被改、★ 标记文件改不掉 ★）
# ★   ② **能力判据**：★ 基础镜像里**必须真的有**构建要用的命令 ★
# ★      （★ GO_BASE_IMAGE 必须有 `go`；★ 运行时/PG 基础镜像必须有 `sh` ★）
# ★ ⇒ ★ ① 拦住「传了产物镜像」、★ ② 拦住「传了个太瘦的基础镜像」 ★
# =====================================================================

# ★ mock 栈自己的**产物镜像**标签（★ 这些是产物、★ 不是基础镜像 ★）。
MOCK_ONLY_PRODUCT_IMAGE_LABELS=(
  "lgw-mock-only-gateway:local"
  "lgw-mock-only-upstream:local"
  "lgw-mock-only-pg:local"
)

# ★ 产物镜像里的**标记文件**（★ 标签能被改、★ 这些改不掉 ★）。
# ★   /app/llm-gateway              ＝ 网关产物（Dockerfile runtime 段的 COPY 目标）
# ★   /usr/local/bin/mock-upstream  ＝ 模拟供应商产物
# ★   /docker-entrypoint-initdb.d/10-init.sh ＝ mock PG 产物
MOCK_ONLY_PRODUCT_IMAGE_MARKERS=(
  "/app/llm-gateway"
  "/usr/local/bin/mock-upstream"
  "/docker-entrypoint-initdb.d/10-init.sh"
)

# ★ 本机没有 docker 时**不拦**（★ 拦不住就明说、★ 别假装验过了 ★）。
mock_guard_docker_available() {
  command -v docker >/dev/null 2>&1
}

# ★ 镜像里有没有某个命令（★ 真的起一个容器探、★ 不靠猜 ★）。
#
# ★ 用 `--entrypoint sh` 覆盖镜像自带的 entrypoint ⇒ ★ 不会启动镜像里的服务 ★
# ★ ⇒ ★ 对网关产物镜像（★ alpine 底、★ 有 sh ★）安全 ★
image_has_cmd() {
  local img="$1" cmd="$2"
  [[ -n "$img" ]] || return 1
  mock_guard_docker_available || return 1
  docker run --rm --entrypoint sh "$img" -c "command -v '$cmd' >/dev/null 2>&1" >/dev/null 2>&1
}

# ★ 兼容旧调用点（★ 上一版门/上一版脚本用的是这两个名字 ★）。
image_has_go() { image_has_cmd "$1" go; }
image_has_sh() { image_has_cmd "$1" sh; }

# ★ 镜像里有没有某个**标记文件**（★ 用来认出「这是产物镜像」 ★）。
image_has_marker() {
  local img="$1" path="$2"
  [[ -n "$img" ]] || return 1
  mock_guard_docker_available || return 1
  docker run --rm --entrypoint sh "$img" -c "test -e '$path'" >/dev/null 2>&1
}

# ★ 这个镜像**是不是** mock 栈自己的产物镜像（★ 标签 or 标记文件 ★）。
is_product_image() {
  local img="$1" p
  [[ -n "$img" ]] || return 1
  for p in "${MOCK_ONLY_PRODUCT_IMAGE_LABELS[@]}"; do
    if [[ "$img" == "$p" ]]; then
      return 0
    fi
  done
  for p in "${MOCK_ONLY_PRODUCT_IMAGE_MARKERS[@]}"; do
    if image_has_marker "$img" "$p"; then
      return 0
    fi
  done
  return 1
}

# ★ 把「基础镜像用错了」这件事**说成人话**（★ 起栈前的最后一道闸 ★）。
#
# ★ 入参：$1＝变量名（★ 如 MOCK_GO_IMAGE ★）／$2＝变量值
# ★       $3＝基础镜像里必须有的命令／$4＝正确的默认值（★ 用来在报错里给可抄值 ★）
assert_base_image_has_cmd() {
  local var="$1" img="$2" cmd="$3" default="$4"

  if [[ -z "$img" ]]; then
    cat >&2 <<EOF
[fatal] ${var} 是空的 ⇒ ★ 它是**构建用的基础镜像**、★ 不是产物镜像 ★
        ★ 正确值（★ 本机默认 ★）：★ ${default}
EOF
    return 1
  fi

  # ★ ① 形状判据（★ 标签命中就不必再起容器探了 ★）
  local p
  for p in "${MOCK_ONLY_PRODUCT_IMAGE_LABELS[@]}"; do
    if [[ "$img" == "$p" ]]; then
      cat >&2 <<EOF
[fatal] ${var}=${img} 是 mock 栈自己的**产物镜像** ⇒ ★ 它不能当**构建基础镜像**用 ★
        ★ 产物镜像是本次构建**产出**的（★ compose 里写死 ★）、★ 里面只有编译好的二进制 ★
        ★ 拿它当基础镜像时：★ mock-upstream 构建报 exit 127（★ ＝ 容器里没有 go ★）
        ★ 而那句报错**完全看不出**是传错了镜像 ⇒ ★ 所以在这里提前拦下来 ★
        ★ 正确值（★ 本机默认 ★）：★ ${default}
EOF
      return 1
    fi
  done

  # ★ ② 能力判据（★ 真起容器探 ★）
  if ! image_has_cmd "$img" "$cmd"; then
    if ! mock_guard_docker_available; then
      cat >&2 <<EOF
[warn] 本机没有 docker ⇒ ★ 跳过 ${var} 的基础镜像校验（★ 没有真的验过 ★）
EOF
      return 0
    fi
    cat >&2 <<EOF
[fatal] ${var}=${img} 里没有 '${cmd}' ⇒ ★ 它**不是可用的构建基础镜像** ★
        ★ 本轮的实测：★ 传错时 mock-upstream 构建报 exit 127（★ ＝ 容器里没有该命令 ★）
        ★ 而那句报错**完全看不出**是传错了镜像 ⇒ ★ 所以在这里提前拦下来 ★
        ★ 正确值（★ 本机默认 ★）：★ ${default}
EOF
    return 1
  fi

  # ★ ③ 能力过了、★ 再查一次标记文件（★ 只在「本来会被放行」时才做、★ 省一次容器启动 ★）
  if is_product_image "$img"; then
    cat >&2 <<EOF
[fatal] ${var}=${img} 里带着 mock 栈的**产物标记文件** ⇒ ★ 它是产物镜像、★ 不是基础镜像 ★
        ★ 正确值（★ 本机默认 ★）：★ ${default}
EOF
    return 1
  fi

  return 0
}
