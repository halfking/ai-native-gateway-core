# L0 隔离检查用例

## 目标

证明三台主机可以承担指定角色，并证明压力流量不会进入 211 现有栈。

## 禁止事项

- 不调用 `/v1/chat/completions`、`/v1/messages` 或 `/v1/responses`。
- 不启动 mock-v3、gateway、PostgreSQL、Redis 或 load runner。
- 不读取 211 原始会话正文。
- 不读取或打印任何 DSN、API key、密码、Bearer token 或真实 prompt。
- 不修改 211 现有容器、nginx、数据库、Redis 或凭据。

## 用例矩阵

| ID | 检查 | 证据 | 通过条件 |
|---|---|---|---|
| L0-NET-01 | 当前主机到三台主机 ping | `l0-inventory.json` | 三台均可达 |
| L0-NET-02 | SSH 只读登录 | `l0-inventory.json` | 三台均返回主机指纹 |
| L0-NET-03 | 32→211:18881 预留端口 | `l0-inventory.json` | 端口当前关闭且可预留 |
| L0-NET-04 | 211→30:19080–19091 | `l0-inventory.json` | 端口当前关闭且可预留 |
| L0-ISO-01 | 211 现有栈端口识别 | `l0-inventory.json` | 8781/8783/8784 标为禁止目标 |
| L0-ISO-02 | 独立 PG/Redis 端口检查 | `l0-inventory.json` | 15434/16384 空闲 |
| L0-ISO-03 | mock 运行时 | `l0-inventory.json` | 30 有 Python 3 与 aiohttp |
| L0-ISO-04 | 211 egress allowlist | `l0-gate.json` | 211→30:8086/8090/8899 被阻断 |
| L0-ISO-05 | 客户端禁止访问现有 211 模型端口 | `l0-gate.json` | 32→443/8781/8783/8784 全部阻断 |
| L0-ISO-06 | 客户端禁止绕过 gateway 访问 mock | `l0-gate.json` | 32→30:19080–19091 全部阻断 |
| L0-ISO-06-LEGACY | 客户端禁止直连现有 mock/provider | `l0-gate.json` | 32→30:8086/8090/8899 全部阻断 |
| L0-ISO-07 | gateway 禁止直连 mock | `l0-gate.json` | 211→30:19080–19091 全部阻断 |
| L0-ISO-08 | 211 campaign firewall allowlist | `l0-gate.json` | 自有链在 INPUT/OUTPUT/DOCKER-USER 生效；legacy 端口被拒绝；未来 18881 仅允许 32 |
| L0-DATA-01 | 模型名前缀守卫 | `runner/model_guard.py` | 非 `__gwload_20261221__` 输入退出非零 |
| L0-DATA-02 | 211 样本只读前置 | `l0-report.md` | 只读角色未确认前不导出正文 |

## L0 出口

L0 只在所有网络、角色、端口和模型前缀检查有证据时结束。独立栈的启动属于后续环境层，必须另有记录。任何现有 211 端口被作为 gateway 目标时，L0 失败并停止。
