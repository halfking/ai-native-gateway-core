# 配置管理规范（SSOT：/etc/llm-gateway-go/env）

> 缘起：2026-11-29 handoff P1。245/154 都有 `/etc/llm-gateway-go/env`（SSOT）与
> 运行时 env（systemd `EnvironmentFile` 读的那份）两个文件；运维改 /etc、部署脚本改
> 运行时副本的历史让两者漂移。245 实证：部署失败期间运行时副本被脚本错误改写为
> 211 DB 指向，而 SSOT 仍是对的；反向也有 SSOT 停留旧值（OPS_NODE_REGION=154）
> 而运行时副本正确的形态。双文件无同步规则 ⇒ 每次出问题都要做一次「三角验证」
> （配置文件内容 / 进程实际 env / 实际连接测试）才能定位谁在撒谎。

## 1. 文件角色表

| 环境 | SSOT（单一事实源） | 运行时 env（进程实际读取） | 同步方向 |
|---|---|---|---|
| 245 | `/etc/llm-gateway-go/env` | `/opt/llm-gateway-go/.env` | 部署时 SSOT → 运行时 |
| 154 | `/etc/llm-gateway-go/env` | `/etc/llm-gateway-go/env`（同一文件） | 自拷贝 no-op，流水线统一走一遍 |
| 211 | 容器 env（部署时注入，.env 形态） | 容器环境变量 | Docker 形态，无双文件问题 |

- 245 systemd unit（`llmgo-245-canary@.service`）声明
  `EnvironmentFile=/opt/llm-gateway-go/.env` —— 进程只读运行时副本。
- **运维改配置一律改 SSOT**，下次部署自动同步生效；紧急需要立刻生效时改 SSOT 后
  手工执行一次同步 + restart，并保证两文件一致收场。
- **禁止只改运行时副本**：该改动会在下次部署时被 SSOT 覆盖（部署脚本会先备份
  旧副本为 `*.bak.presync.<时间戳>` 再同步）。

## 2. 部署流水线中的同步点（deploy-seamless.sh do_deploy）

步骤 `[0/9] 配置 SSOT 同步`（先于 PG 预检）：

1. 读取 `_env_file_for_target` 得到运行时 env 路径（245=/opt/llm-gateway-go/.env，
   154=/etc 本身）。
2. 运行时 env ≠ SSOT 时：备份旧副本 → `cp SSOT 运行时` → `chmod 0600` +
   `chown root:root`。
3. SSOT 文件不存在（新环境）→ 警告并沿用现有运行时 env 继续（不阻塞部署）。

后续 `[0/9] 部署前 PG 预检` 会对 env 文件再收敛一次 0600/root:root 权限。

## 3. 环境实测核对清单（修复/排查时用）

按「实证三角验证」逐项取证后再下结论：

```bash
# ① 配置文件内容（两份都要看）
ssh root@245 'grep -E "DATABASE_URL|CREDENTIAL_ENCRYPTION_KEY" /etc/llm-gateway-go/env'
ssh root@245 'grep -E "DATABASE_URL|CREDENTIAL_ENCRYPTION_KEY" /opt/llm-gateway-go/.env'

# ② 进程实际环境变量（systemd 形态：先找 MainPID）
ssh root@245 'pid=$(systemctl show llmgo-245-canary@8782 -p MainPID --value); \
  tr "\0" "\n" < /proc/$pid/environ | grep -E "DATABASE_URL|CREDENTIAL_ENCRYPTION_KEY"'

# ③ 实际连接测试（psql 直连验证凭据有效性）
ssh root@245 'PGPASSWORD=<从env取> psql -h 172.16.2.210 -U llm_gateway -d llm_gateway -c "select 1"'
```

三者不一致时的归因：①② 不一致 = 改配置后没 restart（进程还是旧 env）；①③ 不一致
= DB 侧密码被改但配置没跟上；②③ 不一致 = 进程 env 与磁盘配置漂移（带外手工改动）。

## 4. 值形态规范（历史事故教训）

- **Base64 密钥**：末尾 `=` padding 是值的一部分，复制时必须引号包裹
  （`CREDENTIAL_ENCRYPTION_KEY="...="`）；长度必须是 4 的倍数。245/154 曾因
  padding 丢失导致全量凭据解密失败。
- **DB 密码进 DSN 必须 URL 编码**：`@ → %40`、`# → %23`、`$ → %24`、`& → %26`、
  `/ → %2F`、`: → %3A`。252 密码含 `@#`，未编码形态会让 pgx 解析 DSN 直接失败。
- **DSN 里的明文密码**：env 文件 0600/root:root；禁止进仓库、禁止进日志回显。

## 5. 三环境数据库拓扑（2026-11-29 实测）

| 环境 | 数据库 | 用途 |
|---|---|---|
| 211 | 192.168.31.211:15432（独立 PG） | 生产，独立数据库 |
| 245 | 172.16.2.210:5432（252 PG） | 预发，**与 154 共享** 252 库 |
| 154 | 172.16.2.210:5432（252 PG） | 生产，**与 245 共享** 252 库 |

⚠️ 245 与 154 共库 ⇒ 245 上的迁移/数据操作直接影响 154。252 侧改密码必须同步
更新 245/154 两处 SSOT（2026-11-28 实证：只改 DB 侧没改依赖方 ⇒ 双机 28P01）。

## 6. 变更纪律

1. 改 SSOT（`/etc/llm-gateway-go/env`）——一处改，全环境语义一致。
2. 重跑 `bash scripts/deploy-245.sh`（或对应 154 入口）——流水线自动同步运行时
   副本并重启加载。
3. 验证三角（§3 三项）全部一致后收口。
4. 密钥/密码轮换时：先改数据侧，再同步全部依赖方 SSOT，最后逐环境重启验证——
   顺序反了会出现「旧密码已失效、新密码未下发」的断链窗口。
