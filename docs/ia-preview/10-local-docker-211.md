# 本地 Docker 预览（库和 Redis 指向 211）

阅读日期：Asia/Shanghai 2026-12-06。
**尚未 git commit / push。** 不会在 211 上部署或替换线上容器。

## 怎么用

在工作树 `/Users/xutaohuang/workspace/ai-native-tools/llm-gateway/llm-gateway-go-orca`：

```bash
bash scripts/ia-preview-up.sh
```

然后打开 [http://127.0.0.1:28781/](http://127.0.0.1:28781/)（新 IA / 左侧边栏为默认入口，无需 `?ia=next`）。
旧菜单对照：`http://127.0.0.1:28781/?ia=current`。

停止：

```bash
bash scripts/ia-preview-down.sh
```

## 实际连到哪里

| 项 | 值 |
|---|---|
| 本机发布 | 仅 `127.0.0.1:28781` |
| 211 数据库 | `acc-pg17`，经本机 SSH 隧道 `127.0.0.1:25432` → 211 的 `127.0.0.1:5432`（不改 pg_hba） |
| 211 Redis | 线上网关实际使用的 `salesdecorate-redis`，`192.168.31.211:6379`，**DB 5** |
| 镜像 | 本机构建 `llm-gateway-go:ia-preview-local`（arm64，含未提交的预览壳） |
| 环境文件 | `.env.ia-preview`（从容器 `llm-gateway-211-a` 拉取后改写主机名，`0600`，被 git 忽略） |

## 安全约束

- 这是第二个会写入 211 库和 Redis 的进程。预览请先当只读，不要改计费或系统设置。
- 不注册 goacos，不跑 `deploy-211`，自更新安装面留空。
- 需要在 31 网段直连 211。
- 凭据解密使用与 211 相同的加密密钥，只留在本机 env 文件里。
