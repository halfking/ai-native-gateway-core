# LLM Gateway Dockerfile
#
# MEDIUM hardening (2026-08-29):
#   - Runtime image pins a non-root user (UID 65532, GID 65532) and the
#     final USER directive switches to it. The previous Dockerfile ran the
#     binary as root, which let any container-escape vuln inherit root.
#   - Digest pinning is opt-in via GO_IMAGE_DIGEST / RUNTIME_IMAGE_DIGEST
#     build args. CI overrides them with the immutable @sha256:... value
#     resolved from the registry; leaving them empty falls back to the
#     mutable tag (local dev only — production builds must pin).

ARG BASE_REGISTRY=registry.kxpms.cn/kx-base
# Default to the exact compiler required by go.mod. Private mirrors can override this argument with a digest-pinned reference.
ARG GO_BASE_IMAGE=golang:1.27.4-alpine
ARG GO_IMAGE_DIGEST=
ARG RUNTIME_BASE_IMAGE=${BASE_REGISTRY}/alpine:3.22
ARG RUNTIME_IMAGE_DIGEST=

# 构建阶段
FROM ${GO_BASE_IMAGE}${GO_IMAGE_DIGEST:+@${GO_IMAGE_DIGEST}} AS builder

# 2026-12-18 P0-2：构建必须带 storage_s3,storage_oss（与 deploy-seamless.sh /
# deploy-test-gate.sh 同款默认值）。不带 tag ⇒ domains/attachments 的 S3/OSS
# 后端是 stub（"not available - build with -tags …"）⇒ 网关在
# LLM_GATEWAY_STORAGE_TYPE=s3|minio 时 initAttachmentStorage fail-fast 退出。
# 运维可经 LLM_GATEWAY_BUILD_TAGS 覆盖（deploy-seamless-docker.sh 透传为 --build-arg）。
ARG BUILD_TAGS=storage_s3,storage_oss

# China network: proxy.golang.org is unreachable, use goproxy.cn instead.
# The offline-package build script already does this; Docker builds need it too.
ENV GOPROXY=https://goproxy.cn,direct
ENV GOTOOLCHAIN=local

WORKDIR /app

# 复制依赖文件
COPY go.mod go.sum ./
# Local runtime modules are replaced by paths in this repository. Vendored
# sources make this layer independent of those paths and the module proxy.
COPY vendor/ ./vendor/

# 复制源代码
COPY . .

# 删除 macOS AppleDouble 元数据（`._foo` 与 `.DS_Store`），否则 go:embed 打到
# 二进制里后 i18n 加载 `._ar.json` 就会 panic: invalid character '\x00' looking
# for beginning of value。2026-10-13 真机部署第一轮翻车原因。
#
# ⚠️ 2026-10-13 12h 审计轮（P1）修正：本行此前**排在 `COPY . .` 之前**，那时镜像里
# 只有 go.mod/go.sum，`find` 什么也没删；紧接着的 COPY 又把 `._*` 原样带了进来
# ⇒ 这一层等于没写。必须排在 COPY 之后才成立。
# 同步脚本（deploy-seamless-docker.sh）的 --exclude 是第一道防线，这里是第二道；
# 但真正的兜底应是 .dockerignore（它与构建上下文怎么来的无关）。
RUN find . -type f \( -name '._*' -o -name '.DS_Store' \) -delete

# 2026-12-06: 前端构建（三级配额制UI）
# ★ 2026-12-09（L421 部署轮）：★ 本阶段**必须自己切源** ⇒ 理由有二 ★
#   ① 原实现直接 `apk --no-cache add nodejs npm` ⇒ 用基础镜像里**预置的源**
#      （211 的 kx-base-golang 实测是 **mirrors.tuna.tsinghua.edu.cn**）★
#      ⇒ 而下一段编译阶段那句 `sed 's/dl-cdn.alpinelinux.org/mirrors.aliyun.com/g'`
#      对**清华源 URL 不匹配** ⇒ **是空操作** ⇒ 两段用的其实是同一个源 ★
#   ② 2026-12-09 实测（211 真机）：**清华源 v3.24 的索引与包体不同步** ⇒
#      `sqlite-libs-3.54.1-r0`（nodejs 的依赖）**HTTP 404** ⇒
#      前端构建阶段必然失败 ⇒ **全仓任何 Docker 镜像都构建不出来**（★ 211 部署实测两次翻车 ★）
#      ⇒ 切**阿里云源**后同一条命令实测 `OK: 279.8 MiB in 55 packages` ⇒ 通过 ★
#   ⇒ 故本阶段显式切源（★ 两种源都覆盖、★ 对已是阿里云的镜像幂等 ★）
RUN sed -i -e 's|dl-cdn.alpinelinux.org|mirrors.aliyun.com|g' \
          -e 's|mirrors.tuna.tsinghua.edu.cn|mirrors.aliyun.com|g' \
          /etc/apk/repositories && \
    apk update && \
    apk --no-cache add nodejs npm && \
    cd /app/web && \
    npm install && \
    npm run build && \
    cd /app

# 编译
# 2026-09-05: 双模式存储架构引入 mattn/go-sqlite3（CGO 包，lite 模式必需）。
#   - 显式安装 gcc/musl-dev 保证 C 工具链存在（部分精简 golang-alpine 镜像不含）；
#   - CGO_ENABLED=1：CGO_ENABLED=0 构建会在编译期直接失败（go-sqlite3 无 cgo 存根
#     不含 SQLiteConn.Exec 等）。sqlite3.c 由 go-sqlite3 静态编入二进制，
#     运行时仅动态依赖 musl libc，与 alpine:3.22 运行时兼容。
#   - full 模式行为不受影响（SQLite 驱动不会被打开）。
# 2026-11-11: 添加 China mirror 以解决 Alpine 官方源 TLS 错误
RUN sed -i 's/dl-cdn.alpinelinux.org/mirrors.aliyun.com/g' /etc/apk/repositories \
    && apk update \
    && apk --no-cache add gcc musl-dev \
    && CGO_ENABLED=1 GOOS=linux go build -mod=vendor -tags "${BUILD_TAGS}" -o /app/bin/llm-gateway ./cmd/gateway

# 运行阶段
# Compose the digest-pinned reference when the CI-provided digest is
# non-empty; otherwise fall back to the mutable tag (dev only).
FROM ${RUNTIME_BASE_IMAGE}${RUNTIME_IMAGE_DIGEST:+@${RUNTIME_IMAGE_DIGEST}} AS runtime

RUN sed -i 's/dl-cdn.alpinelinux.org/mirrors.aliyun.com/g' /etc/apk/repositories \
    && apk update \
    && apk --no-cache add ca-certificates wget \
    && addgroup -g 65532 -S llmgw \
    && adduser -u 65532 -S -G llmgw llmgw

WORKDIR /app

# 复制二进制文件
COPY --from=builder /app/bin/llm-gateway .

# 复制前端构建产物（2026-12-06: 三级配额制UI）
COPY --from=builder /app/web/dist ./web/dist

# 复制配置文件
COPY config.example.yaml config.yaml

# Ensure the non-root user owns everything we might write to at runtime
# (e.g. fsstore, ledger ndjson).
RUN chown -R llmgw:llmgw /app

# 暴露端口
EXPOSE 8781

# 健康检查
HEALTHCHECK --interval=30s --timeout=5s --start-period=60s --retries=3 \
  CMD wget --no-verbose --tries=1 --spider http://localhost:8781/healthz || exit 1

# Drop root privileges before exec.
USER llmgw:llmgw

# 运行
CMD ["./llm-gateway"]
