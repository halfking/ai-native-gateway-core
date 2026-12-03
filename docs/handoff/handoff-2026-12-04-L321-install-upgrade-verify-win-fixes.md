# 安装与升级整体验证轮：Windows 编译回归修复、自更新两缺陷修复、live 全链路联测（2026-12-04）

> 本文件只写**实测事实**；「事实」与「归因」分开写，未独立验证的因果一律标注为待验。
> 台账（`AGENTS.md` **L321** 块，第 193 轮）是本轮 SSOT；本文件是下一轮会话的入口摘要。
> 本轮基线：本地 main `781e737564` → merge `origin/main`（5f57783e86，82+ 提交）→ 期间上游又进 `0a58d7c3bf`（与我改动重叠，快照-还原-FF merge-人工回填处置）。

---

## 一、修了什么（事实层）

### 1.1 admin/system_settings.go —— 上游 Windows 编译回归（修复本体 1）

- 事实：`getDiskSpace` 用 `syscall.Statfs`（仅 Linux/Unix 存在）⇒ `go build ./...` 在 Windows 整体失败（EXIT=1，`undefined: syscall.Statfs_t`）。
- 对照归因：`git show 781e737564:admin/system_settings.go` 已含 Statfs ⇒ 合并前基线就有；上游 `e71811530a`（2026-12-03 23:40）引入，**非本轮 merge 造成**。
- 修法（零语义变更）：`getDiskSpace` 按构建标签拆分——
  - `admin/system_settings_disk_unix.go`（`//go:build !windows`）：Statfs 原实现逐字搬移，保语义；
  - `admin/system_settings_disk_windows.go`（`//go:build windows`）：vendored `golang.org/x/sys/windows`（v0.48.0）的 `GetDiskFreeSpaceEx`（底层 GetDiskFreeSpaceExW）等价实现——total=总容量、available=调用者可用（对应 statfs 的 Bavail）、used=total−available、usedPercent 同公式、API 失败同返零值。
- 测试（`admin/system_settings_disk_windows_test.go` 新增）：
  - 正控 `TestGetDiskSpaceWindowsPositive`：真实 `C:\` ⇒ Total>0、UsedPercent∈(0,100]、Available≤Total；
  - 负控 `TestGetDiskSpaceWindowsNegative`：不存在路径 ⇒ 零值结构（与 POSIX 错误分支同语义）；
  - 变异自证：实现改恒零 ⇒ 正控 FAIL（教训：第一次变异因 unused import 编译失败，**编译失败不算转红证据**；改语义变异后真 FAIL）⇒ 恢复 ⇒ ok ＋ grep 回读无 MUTATION 残留。
- 结果：`go build ./...` EXIT=0（46–52s；merge 后复跑仍 0）。

### 1.2 autoupdate/downloader.go —— Rename 前句柄未关（修复本体 2）

- 事实：`Download()` 里 `defer out.Close()` 到函数返回才释放文件句柄，而 `os.Rename(tmpPath, finalPath)` 在句柄未关时执行——POSIX 允许，Windows 报 sharing violation（"being used by another process"）。
- 实测后果：自更新安装链（含 `TestMaintainLiveSelfUpdate`、`TestExecutor_ArtifactInstallEndToEnd`）在 Windows 上 **100% 死在 download rename 这一步**。
- 修法：Rename 前显式 `_ = out.Close()`；defer 保留作幂等兜底（os.File.Close 二次调用返回错误但被忽略）。跨平台纯改进，无行为变化。

### 1.3 autoupdate/installer.go —— 执行位检查在 Windows 恒假（修复本体 3）

- 事实：`verifyBinaryStructure` 的 `info.Mode().Perm()&0111 == 0` 检查——Windows/NTFS 上 Go 只对 `.exe` 扩展名的文件置执行位；下载制品文件名 `llm-gateway-go`（无扩展名）恒判「file is not executable」⇒ 安装 100% 回滚。
- 修法：`runtime.GOOS != "windows"` 门。魔数校验（ELF/Mach-O/PE）＋最小体积（1MiB 地板）两条硬门不变——Windows 分支不放松任何真实校验，仅去掉在 NTFS 上语义不成立的位检查。

## 二、测试证据（事实层，均注明树与 -race 口径）

| 验证面 | 命令/方法 | 读数 |
|---|---|---|
| 全量编译 | `go build ./...`（GOFLAGS=-mod=vendor） | 修复前 EXIT=1（Statfs）→ 修复后 **EXIT=0**（46–52s），merge `0a58d7c3bf` 后复跑仍 0 |
| admin 磁盘正负控 | `go test ./admin/ -run TestGetDiskSpace` | ok（变异转红已证） |
| installer 模块 | `cd installer && go test ./... -count=1`（独立 go.mod，根模块跑不了） | **ok×13 / FAIL×2**（dbinit、dockerutil，见 §三） |
| autoupdate 全包 | `go test ./autoupdate/ -count=1` | 修复前 FAIL 5 条 → 修复后 **ok（7.2s）**，复跑第二次 ok |
| live 全链路 | `MAINTAIN_LIVE_BASE_URL=http://127.0.0.1:18973 go test ./autoupdate/ -run TestMaintainLiveSelfUpdate` | 修复前死在 rename → 修复后 **PASS 5.1s**（检索→manifest→下载→sha256→安装→配置三合同→回滚→还原全绿），第二次复跑 ok |
| 基线对照 | 干净 `781e737564` worktree 跑 autoupdate | 红 8 条（比当前树还多 3）⇒ 当前 5 红全是基线既有 ⇒ **零新增回归** |
| 黑盒 doctor | 真编 `llm-gw-installer.exe`（2s）→ `doctor` | EXIT=0；✓OS/内核/winget/容器引擎 none/网络四层源；⚠️磁盘 0GB/内存 0MB＝Windows 取值缺陷（登记） |
| 黑盒 upgrade check | `--master-url https://llmgo.kxpms.cn` | HTTP 200，服务端实测 `latest_version=""`＋`update_available:false` ⇒「已是最新」；坏 master（127.0.0.1:1）⇒ rc=1 优雅报错 |
| 布局守卫负控 | 假 master（恒报有更新）＋ data-dir 放 `compose.yml` | rc=1＋「检测到 compose.yml…请使用离线升级包…只支持 systemd 单机布局」 |
| 布局守卫对照组 | 同假 master＋干净 data-dir | rc=1 但错误变 `download: dial tcp refused` ⇒ **守卫未触发**，判别力证实 |

## 三、6 红（installer 模块）逐条归因（事实+归因分列）

1. `dockerutil/TestRunDocker{TimesOutOnHungDaemon,ReturnsStdout}` ＋ `dbinit/TestWaitForPG{ReturnsWhenDockerHangs,SucceedsWhenReady}`（4 条）：fixture 写**无扩展名假 docker 脚本＋`#!/bin/sh`**，Windows `exec.LookPath`（PATHEXT 语义）解析不到 ⇒ fixture 根本没跑起来。事实：PATH 前置 `Git\bin` 无济于事（扩展名才是关键）。归因：测试基础设施 Windows 不兼容，非产品代码缺陷。旁证：`TestRunDockerReportsRealFailure` 因只需 err≠nil 而「顺带绿」——护栏盲区如实登记。
2. `dbinit/TestFreshDbBuilderReplicatesInstallerSeed`：测试硬编码 `exec.Command("python3",…)`；本机 `python3` 解析到 WindowsApps 商店 stub（exit 9009）。真实 python 在 `AppData\Local\Programs\Python\Python313\python.exe`（无 python3.exe 别名）。
3. `dbinit/TestCoverageGateParsesSameDeliverySurface`：**PATH 前置 `C:\Program Files\Git\bin` 后转绿** ⇒ 纯环境缺件（测试进程 PATH 无 bash），非代码缺陷。

## 四、ursmcheck 与环境限制（事实层）

- `TestInstallerReachability{LedgerIsRecomputable,LedgerPinsItsInputs}` 红 2 条：ledger 头 `manifest=438 package_up=438 rows=1038`，当前清单/分发包已是 **440**（上游新增迁移未重生成 reachability 台账）。干净 HEAD worktree 对照同红 ⇒ 上游遗留，登记不代修。
- `scripts/build-upgrade-package.sh` 硬依赖 `docker build`/`docker save`（第 2/5 步导出 images.tar）；本机 Docker daemon 不可用（named pipe 不存在）⇒ 整包构建本机跑不了。第 1 步 `CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -mod=vendor` 跨平台编译腿可独立跑（本轮未跑完整包，登记环境限制）。

## 五、并行车道冲突处置实录（2026-12-04 01:2x）

- 落笔前 fetch 发现远端又进 `5f57783e86..0a58d7c3bf`，且改动面与我的 `admin/system_settings.go` 重叠（上游：摘 `fmt` import＋两处 `writeInternalErr` 收口；我：摘 `syscall` import＋`getDiskSpace` 拆分）⇒ merge 被拒。
- 处置：快照我的版本（`.tmp-installer/system_settings.mine.go`）→ `git checkout -- <file>` 还原 → FF merge `0a58d7c3bf` → 人工回填我的两处增量（合并树上两者都保留）→ 重编 admin EXIT=0 ＋ 磁盘测试 ok ＋ 全量 build EXIT=0 ＋ grep 验证 `writeInternalErr`（上游增量）与 Statfs 摘除（我的增量）都在。
- 台账取号在 **merge 后新树**重做四查：`L321` 全 0 ⇒ 终取 L321／第 193 轮（提交信息最高 192）。

## 六、下一轮入口（已探到、未做）

1. **installer 假 docker fixture 的 Windows 适配**（4 红）：fixture 需按 GOOS 写 `docker.bat`/`docker.exe` 或走 `exec.LookPath` 之外的显式路径注入；`TestRunDockerReportsRealFailure` 的「顺带绿」盲区应一并补强（负控判别）。
2. **python3 依赖治理**（1 红）：`TestFreshDbBuilderReplicatesInstallerSeed` 改用显式 python 路径或 skip-if-missing 治理（owner 拍板）。
3. **reachability 台账重生成**（2 红）：`db-object-census.py reachability` 重生成（owner 拍板，属上游增量）。
4. **doctor Windows 取值缺陷**：磁盘/内存读数恒 0（`getDiskSpace` 在 installer 侧另有实现或未接）——本轮只登记，未定位 installer 侧实现。
5. **compose 形态整装 E2E**：需 Docker daemon（本机不可用）——离线升级包全链路（build→apply→健康检查→自动回滚）待有 Docker 的机器跑。

## 七、纪律备注

- 独立 go.mod 模块必须进目录跑：根模块 `go test ./installer/...` 静默报 setup failed，第一次误读为「无测试」。
- 编译失败不算「负控转红」：变异自证必须保持可编译（unused import 会把语义变异变成编译失败）。
- 假脚本 fixture 在 Windows 上的 PATHEXT 陷阱：无扩展名 `#!/bin/sh` 文件 exec 不起来。
- PowerShell 5.1 目录列表偶发空输出（`Get-ChildItem` 格式化坑）⇒ `cmd /c dir /b` 可靠；`[System.IO.File]::ReadAllBytes` 相对路径基于进程 CWD 而非 cd 过的 CWD。
