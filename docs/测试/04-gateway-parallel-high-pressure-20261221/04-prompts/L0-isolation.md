# L0 执行提示

1. 读取 `INDEX.md` 和 `01-test-cases/L0-isolation.md`。
2. 运行 `runner/l0_inventory.py`，输出 `05-reports/l0-inventory.json`。
3. 运行 `python3 runner/model_guard.py` 的正控和负控。
4. 运行 `runner/l0_gate.py`，输出 `05-reports/l0-gate.json`；退出码 2 表示隔离补救仍阻塞，不得继续。只有退出码 0、状态 `PASS` 才能结束 L0，且仍不得启动压力流量。
5. 检查 211 现有容器和端口，只记录名称、状态和端口，不读取环境变量。
6. 检查 211 独立端口、独立 Docker network 和独立数据服务尚未启动。allowlist 只允许使用 campaign 自有、可回滚规则。
7. 只读角色未确认时不运行会话正文抽样。
8. 生成 `05-reports/l0-report.md`。
9. 若出现真实 provider、正常模型名、生产 DSN、凭据或原始 prompt，立即停止。

L0 结束时压力请求数必须为零。
