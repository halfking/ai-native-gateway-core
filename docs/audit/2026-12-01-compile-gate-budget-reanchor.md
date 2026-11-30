# 编译门预算锚在全量跑下恒死：换锚「首腿开始」＋包余量自守卫（2026-12-01）

> **窗口**: 2026-12-01 00:3x–02:xx ｜ **基线**: `c8605936f2`（macOS 侧合流后）
> **触发**: 上游 `c8605936f2`（修 3 处 Linux 容器真缺陷）的门读数全部在 Linux 容器取得；本轮补 macOS 侧终验时**全量 ursmcheck 实测 FAIL**——两次复现，单跑与合跑均绿。

---

## 一、现象与归因（逐层实证）

1. **实测红**：`go test ./scripts/ursmcheck/ -count=1 -timeout=3600s`（macOS，全量）⇒ **EXIT=1 / 墙钟 1611s**，唯一红点 ×2：`TestCompileGateTypeChecksTestFiles`、`TestCompileGateBuildAllPackages`。
2. **单跑皆绿**：两门各自单独跑（173s / 156s）与两腿合跑（125s）全 PASS ⇒ 非代码红、非机器负载抖动。
3. **红文案实锤**（完整输出日志）：`★ 整道门的总预算（25m0s）已用尽 ⇒ go vet ./... 没跑完`，且失败耗时 **0.01s / 0.06s** —— 腿**还没起**就被预算闸拦下。
4. **机制链**：`compileGateDeadline = time.Now().Add(25min)` 锚在**测试二进制启动**（包 init）⇒ 编译门按文件名字母序（`compile_gate_*`，c 前缀）排在 `agents_md_*`/`api_*`/`admin_*` 等大量慢门**之后**（L200/L203 轮新增的写分类扫描 732 调用点、op 清单 532 op、直写 500 棘轮全仓扫描等）⇒ 全量跑时其它门先吃掉 >25min ⇒ 轮到编译门时 remaining ≤ 0 ⇒ 恒死。全量墙钟 26.9min > 25min 预算是**结构性必现**，非抖动。
5. **同族历史**：L196 轮修过「单腿上限之和 > 包预算」的倒挂；本形态是**新维度**——单腿与整门预算都合规，但**包内其它门的耗时**把整门预算在轮到它之前耗光。上游设计注释明写原锚意图是「门吃包预算的一份，不追加」——但该设计隐含假设「编译门排在其它门之前或紧随其后」，字母序让它失效。

## 二、修法（换锚＋自守卫，`scripts/ursmcheck/compile_gate_test.go`）

1. **换锚**：`compileGateDeadline` 从「进程启动 + 25min」改为「**本门首腿开始** + 25min」（`ensureCompileGateDeadline` 以 `sync.Once` 置定，多腿共享同一截止点；`compileGateRemaining` 取值，未 ensure 时回落整门预算）。
2. **包余量自守卫**（保留原锚「不追加占包预算」的意图）：首腿开始时检查「进程启动 → 首腿开始」的耗时（＝其它门吃掉的部分）是否已 ≥ `包预算(60min) − 整门总预算(25min)`；超了 ⇒ 本门**起腿前**即红，文案明说「**包预算余量已被包内其它门耗尽**……不是机器慢也不是编译红」⇒ 归因指向真正的原因（其它门挤占），并给出处置提示（给慢门族减负或调大 GUARD_PACKAGES_SLOW 的 -timeout）。
3. **算术同源**：自守卫判定提取为纯函数 `ensureReserveCheck`，`ensureCompileGateDeadline` 与判据**调用同一函数**（无第二套语义）。
4. **错误形态扩展**：`compileGateTimeoutError` 增加 `reason` 字段——预算用尽带具体归因时优先输出（替换旧的同质文案）。

## 三、判据与负控

| 判据 | 命题 | 结果 |
|---|---|---|
| `TestCompileGateDeadlineReanchorHasTeeth` ① | 换锚语义：ensure 后剩余预算按新截止点递减、不升 | PASS |
| 同上 ② | 自守卫正臂：耗时 0 < 余量 ⇒ 不红 | PASS |
| 同上 ③ | **自守卫负臂（量具有牙）**：耗时 ≥ 余量 ⇒ 红、文案点名「其它门」 | PASS |
| 邻接预算门回归 | `TestCompileGateBudgetArithmetic` / `TestCompileGateCarrierBudgetNotInverted` | PASS（换锚不破坏既有预算判据） |
| **终验负控（行为级）** | 修复前全量跑两次复现恒死（1611s FAIL）；修复后全量复跑 | 见提交信息（macOS 全量终验读数） |

## 四、诚实边界

1. 修复前全量红的两次实测都在本机 macOS（Linux 容器侧上游已取过读数）；本修复是**跨平台通用机制**（不依赖平台），但「修复后全量绿」的行为级读数本轮只在 macOS 取得。
2. 换锚后编译门最坏可多占 (其它门耗时) 分钟——若未来其它门继续变慢触发自守卫，**红的方向是「其它门挤占」**（明确归因），此时该做的是给慢门减负或调包预算，属共享预算的 owner 侧决策（本轮登记不代决）。
3. `ensureCompileGateDeadline` 的「首腿」以 compileGateGo 首次调用为准；`TestCompileGateBudgetArithmetic` 等纯算术门不触发 ensure（它们不起子进程），时序无影响。
4. 上游 `c8605936f2` 的 Linux 容器读数与本修复无冲突（Linux 容器全量墙钟 < 25min 时原锚不会死；本修复让其不再依赖执行顺序）。
