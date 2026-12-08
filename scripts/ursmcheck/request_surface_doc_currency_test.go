package ursm_test

// request_surface_doc_currency_test.go —— ★★ **设计页漂移门**（2026-10-24 §3.19）。
//
// # 这道门补的是哪块缺口
//
// 计划书 **P2-3「子系统设计页」**的验收条款是三条：
//
//	① 页面在仓内；
//	② 每条断言有 file:line；
//	③ ★★ **与代码漂移有门禁**。
//
// ★ ①② 达成了（`docs/subsystems/request-surface.md`），★ 但 ③ **客观未达成**：
// ★ 全仓 `*_test.go` 对该页的引用数 = **0** ⇒ ★ **那页没有任何门守护**
// ⇒ ⇒ 而且该页**自带一句不实自陈**（「本页的每条断言都有 file:line，且有门禁对拍现实」）
// ⇒ ⇒ ★★ 而它引用的 4 处 `file:line` **从诞生起就是错的**
// （链在 `main.go:7717-7738`，实际是 `7724-7743`；`registry.go:34`，实际是 `:36` …）
// ⇒ ⇒ ★★ **这正是本轮「认证审计」要消除的那一类缺陷**：交付物里的断言失真。
//
// # ★ 为什么这道门不是「扫描器」而是「对拍表」
//
// ★ 本页的断言是**自然语言**（「链在 main.go 的这几行」）⇒ **不可直接机读**。
// ⇒ ⇒ 但它的**证据**是**可机读的**：`file:line` + 「那一行必须含某个关键字」。
// ⇒ ⇒ 所以门里维护一张**对拍表**：每条 = 「页面引用的位置」+「目标范围」+「范围内必须出现的关键字」。
// ⇒ ⇒ ★ 这样：★ 页面保持自然可读；★ 判据**可执行**；★ **页面漂了 ⇒ 门红**。
//
// # ★★ 八条判据（C1–C6 ＋ **C8** ＋ **C9**）
//
// ★★ **编号是「跨门共用序列」** ⇒ ★★ 本门**不含 C7**（★ **C7** 归**横幅口径对账门**
// `scripts/ursmcheck/magpie_plan_currency_test.go`）⇒ ★★ C8 / C9 是**后补**的两条
// ⇒ ★★ ⇒ **计数与判据列表必须一起更新**（★ 本文件头与审计档 §四 都登记了这个数 ⇒ ★ 漂了会被**计数对账门**抓到）。
//
//	C1 ★★ **覆盖性**：★ 页面里出现的**每一处** `file:line` 引用，
//	   **都必须**在对拍表里有一项覆盖它（★ 少登记一处 ⇒ 那一处就没门看管 ⇒ 红）。
//	C2 ★ **对拍表每项的行号范围必须在文件内**（引用指向不存在的行 ⇒ 红）。
//	C3 ★★ **对拍表每项的范围内必须出现指定关键字**，
//	   且 ★★ **关键字必须出现在【代码行】或【注释行】——由该项声明**：
//	   · `evidenceCode` ⇒ 关键字必须在**非注释**行（★ 防止「注释里也有这个词」蒙混过关）；
//	   · `evidenceComment` ⇒ 关键字必须在**注释**行（★ 有些断言的证据**就是**自陈注释）。
//	C4 ★ **页面自陈不许失实**：自陈里点名的门必须**真的存在**，且必须点名本门。
//	C5 ★ **指向不存在文件的引用，必须在页面上被显式标为「外部」**
//	   （★ 例：magpie 侧的 `internal/gateway/routing.go`）⇒ 否则红。
//	C6 ★ **量具自检**：本门的三个判别函数都必须有牙（喂合成样本必须判对）。
//	C8 ★★★ **第三方对账**：★ 认证表（审计档 §3.18.3）↔ 设计页的**同语义区间**必须**精确相等**
//	   ⇒ ★ 只盯页面的门抓不到「两份权威互相矛盾」⇒ ⇒ 必须引入**第三方**来对拍。
//	C9 ★ **C8 的量具自检**：喂合成样本给「认证表行区间提取器」⇒ 必须给出预期值（★ 防 C8 恒绿）。
//
// # ★★ 「被测集合」的问题（★ 本门特意避开的坑）
//
// ⇒ ★ 本门的对拍表在**门文件里**，**不从本页派生** ⇒
//   ⇒ ★★ 改页面 ⇒ 表不变 ⇒ 门会红（正确）；
//   ⇒ ★★ 改代码 ⇒ 表不变 ⇒ 门会红（正确）；
//   ⇒ ★★ 改表 ⇒ 就是**改断言** ⇒ ★★ 这是**显式**的动作（要改门文件）⇒ 不会静默通过。
//
// # ★★ 两条踩过的坑（★ 变异挖出来的）
//
// ① ★★ C1 一开始写成「页面**包含**这条引用」⇒ ★ 页面有**两处**链引用时，
//    ★ 改其中一处 ⇒ 另一处仍满足「包含」⇒ ⇒ **漏检** ⇒ ★ 改成**逐处覆盖**。
// ② ★★ C3 一开始用「字符串出现」判关键字 ⇒ ★ `v2pipe-` 在**注释**里也有
//    ⇒ ★ 把合成逻辑删了它仍绿 ⇒ ⇒ 改成**区分代码行 / 注释行**。

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// requestSurfaceDocRelPath 是被守的设计页。
const requestSurfaceDocRelPath = "docs/subsystems/request-surface.md"

// evidenceKind 声明一条对拍项的证据在**代码行**还是**注释行**。
type evidenceKind int

const (
	// evidenceCode：关键字必须出现在**非注释**行。
	evidenceCode evidenceKind = iota
	// evidenceComment：关键字必须出现在**注释**行（★ 有些断言的证据就是自陈注释）。
	evidenceComment
)

// docEvidence 一条「设计页引用 ↔ 源码」的对拍项。
type docEvidence struct {
	// file 是被引用的仓内文件（相对仓根）。
	file string
	// from/to 是行号区间（闭区间，1-based）。
	from, to int
	// mustContain 是该区间内**必须出现**的关键字（★ 语义锚）。
	mustContain string
	// kind 声明证据在代码行还是注释行。
	kind evidenceKind
	// certRef 指向审计档 §3.18.3 认证表里**对应同一语义对象**的那一行（如 `A1`）。
	//
	// ★★ 为什么需要它：★★ 本仓出现过「**同一交付里两份文件写了两组行号**」——
	// ★★ 认证表 A1 说链在 `main.go:7725-7743`，而设计页写的是另一组
	// ★★ ⇒ ⇒ 两份都是「权威」，却互相矛盾 ⇒ ⇒ 读者拿到哪份都可能是错的。
	// ★★ ⇒ 门无法从「页面自己」发现这种矛盾 ⇒ ⇒ 必须引入**第三方**（认证表）来对拍。
	//
	// ★ 留空 = 认证表**未以同一语义对象**覆盖本项 ⇒ 不对拍（★ 避免假红）。
	// ★ 非空 = 该项的 (file, from, to) 必须与认证表那一行读到的区间**精确相等**。
	certRef string
	// why 是给红报告看的说明。
	why string
}

// requestSurfaceDocEvidence 是本门的对拍表。
//
// ★★ **页面上每一处 `file:line` 引用都必须在表里**（C1 会核对覆盖面）。
//
// ★★★ **第三次重钉（2026-10-27 03:4x 合并轮）**：★ 中间件链的行号又漂了
//
//	—— `7725-7743` → **`7758-7776`**（★ **整体 +33 行**：本仓多模态/元数据
//	两轮往 `cmd/gateway/main.go` 里插了 33 行 ⇒ Recovery 7758 / Logging 注释
//	7760-7767 / maintain 注释 7749-7754 / Auth 7773 / SecurityHeaders 7776）。
//	⇒ ★ **同一次漂移的三个面必须一起改**，否则门会红：
//	① **本对拍表**（门的事实源）；② `docs/subsystems/request-surface.md`（被守页面，
//	   C1 要求**精确相等**不是「区间重叠」⇒ 差一行就红）；
//	③ **认证表**（审计档 §3.18.3 的 A1 行，C8 要求与本表**精确相等**）。
//	⇒ ★★ **漂移史**：`7724-7740` → `7725-7743` → `7758-7776`（★ 三次里有
//	★★ 两次是**别的会话**改 `main.go` 带的 ⇒ ⇒ 「行号会漂」不是偶发，
//	★★ 是**常态** ⇒ ⇒ 每次动 `main.go` 的中间件链，**必须回头重钉这三处**）。
//
// ★★ **第四次重钉（2026-10-28 分支审计轮）**：wip/01~07 合并往 main.go 插了 30 行
//
//	（sessionid/taskbus/billing 装配）⇒ 链整体 +30：Recovery 7800 / Logging 注释
//	7802-7809 / maintain 注释 7791-7796 / SecurityHeaders 7818；main_pipeline.go
//	启动日志 1112 → 1123、v2pipe- 合成块 749-758 → 755-768。三面已同钉。
//
// ★★ **第五次重钉（2026-10-30 24h 审计第 8 轮）**：origin 又有并行会话改 main.go
//
//	⇒ 链整体再漂：Recovery 7893 / Logging 注释 7895-7902 / maintain 注释 7884-7889 /
//	SecurityHeaders 7911。三面（本表 · 设计页 · 认证表 A1）同钉。
//
// ★★ **第六次重钉（2026-10-30 同轮晚些）**：并行会话（model-credibility catalog 端点
//
//	handler.go:1603-1608 的 6 条路由）又把 main.go 推了 7 行 ⇒ Recovery 7900 /
//	Logging 注释 7902-7909 / maintain 注释 7891-7896 / SecurityHeaders 7918。
//	三面同钉（本表 · request-surface.md · 认证表 A1）。
//
// ★★ **第七次重钉（2026-11-02 验证轮）**：探测物理隔离车道那几轮（12f34ff30 /
// 9773e9266 / caa1c5f32 / a440cba9e）往 main.go 插的行 ⇒ 相对上次重钉链整体
// +83：Recovery 7983 / Logging 注释 7985-7992 / maintain 注释 7974-7979 /
// Auth 7998 / SecurityHeaders 8001。三面同钉（本表 · request-surface.md ·
// 认证表 A1）。
// ★★ **第八次重钉（2026-11-03 同步轮）**：主链相对第七次再漂 **+73**
//   ⇒ Recovery 8056 / Logging 注释 8058-8065 / maintain 注释 8047-8052 /
//   Auth 8071 / SecurityHeaders 8074（链本体 8047-8074）。
//   ★ 漂移来源：第七次重钉（2026-11-02）之后 `cmd/gateway/main.go` 又被
//   别的会话推了行（`af0e77795` 等并入的 22 提交）⇒ **「行号会漂」第八次
//   被实测证实** ⇒ 判据不变：**动 main.go 的中间件链 ⇒ 回头重钉这三处**。
// ⇒ ★ 第八次了：★ 「行号会漂」是**常态**而非偶发 ⇒ ⇒ 每轮动 main.go 的
// 中间件链，**必须回头重钉这三处**（本门 C1/C7/C8 会当场红给你看）。
//
// ★★ **第八次重钉（2026-11-02 第二十六轮）**：★ 并行会话那 22 个提交
//
//	（userscript capture 端点 / outbox×taskbus 归并 / freellm SSO cookie 域 等）
//	往 main.go 插的行 ⇒ 链整体 **+73**：Recovery **8056** / Logging 注释
//	**8058-8065** / maintain 注释 **8047-8052** / Auth **8071** /
//	SecurityHeaders **8074**。三面同钉（本表 · request-surface.md · 认证表 A1）。
// ⇒ ★★ 本次重钉的**归因**（★ 为什么要写下来）：★ 这 +73 行**不是**本轮改的，
//	是**并行会话的提交**带进来的 ⇒ ★★ 「门红了」的第一现场在**他们的提交**上，
//	不是在这轮合并上 ⇒ ⇒ ★ 归因必须靠**在未改动的新 main 树上复跑同一道门**
//	来判（★ 本轮实测：新 main 树上该门同样红 ⇒ 归因成立）。

// ⇒ ★★ **本轮踩到的坑（留给下一轮）**：★ 重钉时**共享工作树里还有并行会话未提交
//
//	的 main.go 改动（+9 行）** ⇒ 若按**工作树**的行号钉，则本对拍表在**本提交的
//	干净树**里对不上 ⇒ **提交后门会红** ⇒ ⇒ ★★ **行号类产物必须按「将要提交的
//	那棵树」生成，不能按共享工作树生成**（路由快照同理）⇒ 判据：**共享仓里「派生产物」
//	的一致性基准是提交树，不是工作树**。
//
// ★★ **第十次重钉（2026-11-04 12h 审计轮）**：★ 本轮 12h 审计的 **B-2** 修复
//
//	（★ 会话 hash TTL 的**唯一真值**：`sessionTTL` 只算一次、两个写点共用）
//	在 `cmd/gateway/main.go` **顶部**插了 **+10 行** ⇒ ★ 链整体再漂 **+11**
//	（★ 顶部 +10 / 中段搬走 `sessionTTL := ...` −1 / `NewWiring` 装配点 +2）。
//	⇒（第十一次重钉，2026-11-09：MCP 网关轮 be33b0202 带的漂移）Recovery **8204** / Logging 注释 **8206-8213** /
//	maintain 注释 **8195-8201** / Auth **8219** / SecurityHeaders **8222**（链本体 **8192-8224**）。
//
// ⇒ ★★★ **这次漂移是「自己引入」的**（★ 前九次里有几次是并行会话带的，
// 　★ 这一次不是 ⇒ ⇒ **本门红 ⇒ 就是自己动过 main.go**）⇒ ⇒ 归因更直接：
// 　★ 不用再去找并行会话，**直接按「将要提交的那棵树」重钉三面**即可。
//
// ⇒ ★★ **归因的实测命令**（留给下一轮直接抄）：
//
//	git diff <漂移前> <漂移后> -- cmd/gateway/main.go
//
//	★ ★ 注意：**别按工作树钉、按提交树钉**（★ 见上面「本轮踩到的坑」）。
//
// ★★ **第十次仍然要钉三面**（★ 少一面 ⇒ C1/C8 当场红给你看）：
//
//	① 本对拍表（本文件）；② `docs/subsystems/request-surface.md`（被守页面）；
//	③ 认证表 A1（审计档 §3.18.3）。
//
// ⇒ ⇒ ★ **本门的有牙之处正在于此**：★ 它**当场**把「自己改了 main.go 却没重钉」
// 　抓出来 ⇒ ⇒ ★ 这不是门的缺陷，是门**在干活** ⇒ ⇒ 修法只有一个：**重钉**。
// 2026-11-09 48h 审计：运营接线与 featured 分层在 main.go 链前新增 42 行；
// 三处证据区间整体 +42，语义锚与判据均不变，设计页/认证表 A1 同步。
// 2026-11-09 大请求实施：RAW 入口装配插入链前；重钉实际 builder 与独立注释，
// 不扩大证据范围。main_pipeline.go 同步重钉日志及 request-id 合成/写回本体。
// 同日合入远端 MCP 指标/quote-path 修复：main.go 净增 12 行，三处窗口精确平移。
// 2026-11-11（48h 审计第二轮）：window 迁移再平移（CI 载体接线轮改动 main.go 上游
// 行数 ⇒ 链体整体下移 47 行），语义锚与判据不变，不扩大证据范围。
// 2026-11-12（48h 审计第四轮）：第十六次重钉（并行提交再推移 main.go 行号，
// 窗口 8370-8395 → 8396-8415；Recovery :8397 … SecurityHeaders :8415），语义锚与判据不变。
// 2026-11-13（53 增量移交四项收口轮）：第十七次重钉（本轮 armor 缺省披露块与
// PR-V4-11 detector 桥接线在链前净增 34 行，窗口 8396-8415 → 8430-8449；
// Recovery :8431 … SecurityHeaders :8449；Logging 注释 8407-8414 → 8433-8440；
// maintain 注释 8364-8369 → 8390-8395；main_pipeline.go 启动日志 :1124 → :1137），
// 语义锚与判据不变，设计页/认证表 A1 同步。
// 2026-11-13（48h 审计轮修复：user_content 全形态提取器移植 + 探针卫生清理）：
// 第十八次重钉（并行提交再推移 main.go 行号，窗口 8430-8449 → 8449-8468；
// Recovery :8450 … SecurityHeaders :8468；Logging 注释 8433-8440 → 8452-8459；
// maintain 注释 8390-8395 → 8409-8414；main_pipeline.go 启动日志 :1137 → :1147），
// 语义锚与判据不变，设计页/认证表 A1 同步。
// 2026-11-13（r1047 复核轮）：第十九次重钉（r1047 影子判官 Phase 0 的
// sanitizejudge 装配接线在链前净增 15 行——git log 3153b6b1e..HEAD -- main.go
// 实证 f7182bba2/d1b0ca449；窗口 8449-8468 → 8464-8483；Recovery :8450 → :8465、
// Auth :8465 → :8480、SecurityHeaders :8468 → :8483；Logging 注释 8452-8459 →
// 8467-8474；maintain 注释 8409-8414 → 8424-8429；main_pipeline.go 启动日志
// :1147 无漂移），语义锚与判据不变，设计页/认证表 A1 同步。
// 2026-11-14（插件运行时修复与安全依赖升级整合轮）：第二十次重钉，
// 候选 main.go 链体 8464-8483 → 8527-8546（整体 +63）；Recovery :8528、
// Auth :8543、SecurityHeaders :8546；Logging 注释 8530-8537、maintain 注释
// 8487-8492。仅按实际位置平移，语义锚、窗口宽度与判据不变；设计页/认证表 A1 同步。
// main_pipeline.go 的入口帽修复落定后，启动日志 :1147 → :1156，
// D09 合成/写回窗口 770-781 → 779-790；语义锚、kind 与窗口宽度不变。
//
// ★★ **第二十一次重钉（2026-11-18 并行提交再推移 + PI 阶段重排轮）**：
//
//	★ main.go 链体 8527-8546 → **8912-8931**（整体 **+385**）；
//	  Recovery :8528 → **:8913**、Auth :8543 → **:8928**、
//	  SecurityHeaders :8546 → **:8931**；Logging 注释 8530-8537 → **8915-8922**、
//	  maintain 注释 8487-8492 → **8872-8877**。
//	★ main_pipeline.go：启动日志 :1156 → **:1286**（+130）；
//	  D09 合成/写回窗口 779-790 → **825-836**（+46，合成点 :787 → :833）。
//	★ ⇒ 仅按【实际位置】平移，语义锚、kind 与窗口宽度均不变（未放宽任何判据）。
//	★ ⇒ ★ 归因实测：`git log --oneline b61983481..HEAD -- cmd/gateway/main.go`
//	  ⇒ 20 个并行提交（b2c43d044 / 3bd889d52 / f9537b469 / e6e23b76b /
//	  e1f228010 / 14c7824a7 …）净增 620 行；main_pipeline.go 侧是上游把
//	  governance_prompt_injection 阶段前移/再前移的两个提交（e0a136cda /
//	  6761fba1b）⇒ 净增 185 行 ⇒ ★★ 「行号会漂」第二十一次被实测证实。
//
//	★★ **第二十一次重钉的【同轮二次平移】**：★ 本次重钉的测量窗口内，
//	**共享工作树里的并行会话正在改 `cmd/gateway/main.go` 与
//	`cmd/gateway/main_pipeline.go`（未提交：main.go +14/−8、main_pipeline.go
//	+23/−7）** ⇒ ★ 行号在**测量之后、复跑之前**又各推了 **+6 / +4**
//	⇒ ★★ ⇒ 同一轮里连推两次（+385 之后又 +6）⇒ ★★ 这就是「行号会漂是常态」
//	的**活体**样本 ⇒ ★ 判据纪律不变：**按复跑那一刻的现状钉**，并把
//	「钉在什么时刻」写清楚。
//
//	★★ **第二十六次重钉（2026-11-26 合并轮三十一）**：★ 上游 PI 分析取证轮
//	（L123）在 `cmd/gateway/main.go` 的 PI 处理器注册处净增 **9 行**
//	（⇒ 链体 9215-9234）＋ ★ 本车道探针第四处修正在**探针 worker 接线处**
//	加了两个调用点（各 2 行；⇒ 链体 9210-9229）⇒ ★ 两笔**在合并树内叠加**
//	⇒ ★ 本次最终值（★ 合并树逐锚点实测、★ 不是按位移量推算 ★）：
//	main.go 链体 9217-9237（Recovery :9218、Auth :9234、SecurityHeaders :9237；
//	★ 2026-11-26 审计轮：并行车道的音频端点笔（/v1/audio/converse）在 main.go
//	链体之前净增 **14 行** ⇒ ★ 本次重钉（★ 逐锚点实测合并树、★ 不是按位移量推算 ★））、
//	Logging 注释 9220-9227、maintain 注释 9173-9178；
//	★★ **第二十七次重钉（2026-11-26 第 32 轮）**：★ 上游计费 P0 批次又在链体之前
//	净增 **16 行** ⇒ ★ 合并树逐锚点实测（★ 不是按位移量推算 ★）：Recovery **:9234**、
//	Auth **:9250**、SecurityHeaders **:9253** ⇒ 链体 **9233-9253**；
//	Logging 注释 **9236-9243**、maintain 注释 **9189-9194**（★ 上面一行保留上一轮值作历史 ★）。
//	main_pipeline.go 启动日志 :1523、D09 合成/写回窗口 1030-1040（合成点 :1035）
//	（★ 本轮 main_pipeline.go **无漂移** ⇒ 两处锚点沿用上一轮值 ★）。
var requestSurfaceDocEvidence = []docEvidence{
	{
		// ★★ 2026-11-24 第二十四次重钉（★ 合并轮二十一）：★ 原锚 [9144,9163]
		// ★ ⇒ ★ 上游在 `func main()` 早期插了约 62 行（★ 含 request_reconciliation
		// ★ 与 provider_invoice_evidence 两族接线）⇒ ★ Recovery 构造从 9144 漂到
		// ★ **9206** ⇒ ★ 本门按现状重钉为 [9206,9225] ★。
		// ★ 漂移归属：★ 上游那 22 笔改 cmd/gateway/main.go ⇒ ★ 我方只改对拍表、
		// ★ 不动上游代码（★ 与历次同款处置）。
		// ★★ 2026-11-26 第二十六次重钉（★ 合并轮三十一）：★ 上游 PI 分析取证轮
		// ★ （L123）在 `cmd/gateway/main.go` 的 PI 处理器注册处净增 **9 行**
		// ★ （⇒ 链体 9215-9234）＋ ★ 本车道探针第四处修正在**探针 worker
		// ★ 接线处**净增 **4 行**（两个调用点 × 2 行；⇒ 链体 9210-9229）
		// ★ ⇒ ★ 两笔**在合并树内叠加** ⇒ ★ **逐锚点实测合并树**
		// ★ （★ 不是按位移量推算 ★）：Recovery **9219**、Auth **9235**、
		// ★ SecurityHeaders **9238** ⇒ ★ 本门按现状重钉为 [9219,9238] ★。
		// ★★ 漂移归属（★ 实测、★ 不是推断）：★ 两笔漂移**都是真实改动**
		// ★ （上游 PI 接线 ＋ 本车道探针判据接线）⇒ ★ 本门、设计页引用与
		// ★ 认证表 A1 **三面同口径**同步重钉（★ 缺一面 ⇒ C1/C8 当场红 ★）。
		// ★★ ★★ 辅助函数刻意放**独立文件**（cmd/gateway/probe_plan_lookup.go）★★
		// ★★ ⇒ ★★ 它不占 main.go 的行 ⇒ ★★ 本车道位移只有两个调用点的 4 行 ★★。
		// ★★ 2026-11-26 合并轮（codex/211-statistics-v2-release 并入）：★
		// ★ 本车道 20 笔与上游 76 笔在同一合并树叠加 ⇒ ★ 逐锚点实测合并树：
		// ★ Recovery **9204**、Auth **9220**、SecurityHeaders **9223**
		// ★ ⇒ ★ 本门按现状重钉为 [9204,9223] ★。
		// ★★ 2026-11-26 审计轮重钉：★ 并行车道的音频端点笔在 main.go 链体**之前**
		// ★ 净增 14 行 ⇒ ★ 逐锚点实测合并树：Recovery **9218**、Auth **9234**、
		// ★ SecurityHeaders **9237** ⇒ ★ 本门按现状重钉为 [9217,9237] ★
		// ★（★ 覆盖链体起点 `middleware.NewBuilder()` 到 SecurityHeaders 那一行 ★）。
		// ★ 漂移归属（★ 实测、★ 不是推断 ★）：★ 并行车道的 `4f5b0be72c`
		// ★（feat(audio): 级联语音会话端点 /v1/audio/converse）在 `func main()` 里
		// ★ 插入了 14 行 ⇒ ★ ⇒ 我方只改对拍表与文档引用、★ 不动上游代码
		// ★（★ 与历次同款处置 ★★）。
		// ★★ 2026-11-27 第二十九次重钉（★ 合并轮三十三）：★ 上游 casdoor 模式闭环 P0
		// ★ （`842f53987`）在 `cmd/gateway/main.go` 链体**之前**净增 **13 行** ⇒
		// ★ 合并树逐锚点实测（★ 不是按位移量推算 ★）：Recovery **:9247**、
		// ★ Auth **:9263**、SecurityHeaders **:9266** ⇒ 链体 **9246-9266**；
		// ★ Logging 注释 **9300-9307**、maintain 注释 **9253-9259**。
		// ★ 漂移归属（★ 实测、★ 不是推断 ★）：★ 上游 `842f53987` 改 cmd/gateway/main.go
		// ★ ⇒ ★ 我方只改对拍表与文档引用、★ 不动上游代码（★ 与历次同款处置 ★★）。
		// ★★ 2026-11-28 第三十次重钉（P1 轮全量门收口）：★ 上游 16 笔合并链前
		// ★ 净增 ⇒ ★ 逐行实测 Recovery **:9288**、SecurityHeaders **:9307** ⇒
		// ★ 窗口 **9288-9307**（★ 前值 9246-9266）★★。
		// ★★ 2026-11-28 第三十二次重钉（L142 轮）：★ main.go:4514 投影器接线
		// ★（NewProjectionProcessor）注释块链前净增 +8 ＋ 车道合并 +3（部分落在
		// ★ 链体内）⇒ ★ 逐行实测 Recovery **:9306**、SecurityHeaders **:9325** ⇒
		// ★ 窗口 **9306-9325**（★ 前值 9295-9314）★★。
		// ★★ 2026-11-29 第三十三次重钉（A6/L153 部署追平轮全量门收口）：★
		// ★ 上游 A6 并行车 ad77e6fbaf（wantFamily）＋A5 731c207f73（CHECK 扩）
		// ★ 等笔链前净增 ⇒ ★ 逐行实测 Recovery **:9315**、Auth **:9331**、
		// ★ SecurityHeaders **:9334** ⇒ 窗口 **9315-9334**（★ 前值 9306-9325；
		// ★ 与设计页 `docs/subsystems/request-surface.md` §2.1 同笔同步 ★★）。
		// ★★ 2026-11-29 第三十六次重钉（billing 数据面接线收口轮）：★
		// ★ 并行车 a9ceabcc09 落进 main.go 的 cron 句柄声明＋停机钩子
		// ★（无实现体，本轮按「悬空引用」收口删净，净 -5）＋本车道
		// ★ SetBillingEngineGate 接线块（+11）⇒ ★ 链前净增 ⇒ ★ 合并树逐行
		// ★ 实测 Recovery **:9356**、Auth **:9372**、SecurityHeaders **:9375**
		// ★ ⇒ 窗口 **9356-9375**（★ 前值 9360-9379；与设计页
		// ★ `docs/subsystems/request-surface.md` §2.1 同笔同步 ★★）。
		// ★★ 2026-11-30 第三十七次重钉（L176 billing 合流轮）：★ cron 实现
		// ★（cron.go）成库后恢复 main.go cron 接线（链前净增 +14，见 Logging
		// ★ 锚第三十七次注）⇒ ★ 合并树逐行实测 Recovery **:9364**、Auth
		// ★ **:9380**、SecurityHeaders **:9383** ⇒ 窗口 **9364-9383**（★ 前值
		// ★ 9356-9375；与设计页 §2.1 同笔同步 ★★）。
		// ★★ 2026-12-01 第四十一次重钉（L268 轮·**同轮第二次**、★ 上游又推进 ★）：★ 上游
		// ★ `c84b3bd111`（★ session summary 分析链接同款 key 回退 ★）在 `cmd/gateway/main.go`
		// ★ **链前净增 +10 行** ⇒ ★ 再逐锚点实测 Recovery **:9445**、Auth **:9461**、
		// ★ SecurityHeaders **:9464** ⇒ ★ 本门按现状重钉为 [9445,9464]（★ 前值 9435-9454 ★）★★
		// ★ ⇒ ★★ **★ 而这是本轮**第二次**重钉（★ 上游在本轮内连续推进 ⇒ ★ 链体行号锚**两次**平移 ★★）★★
		// ★★ 2026-12-02 第四十二次重钉（12h 修订审计轮 P1-2）：★ 本轮在
		// ★ `cmd/gateway/main.go` 的 `func main()` **链前**（★ PI 分析 key 回退共享
		// ★ provider 注入处：★ 注释订正 ＋ `initPIAgent` 多传一个共享实例 ★）净增
		// ★ **+7 行** ⇒ ★ 逐锚点实测 Recovery **:9452**、Auth **:9468**、
		// ★ SecurityHeaders **:9471** ⇒ ★ 本门按现状重钉为 [9452,9471]（★ 前值
		// ★ 9445-9464 ★）★★
		// ★ 漂移归属：★ **本轮改动**（★ 语义锚与判据不变、★ 只是位置平移 ★★）★★
		// ★ 2026-12-04 第四十四次重钉（SQLite 管理数据等价实现轮）：★ 本轮在
		// ★ `cmd/gateway/main.go` 链前净增 +95（lite 形态 sqliteauth/litecatalog
		// ★ 接线四点）⇒ ★ 逐锚点实测 Recovery **:8685**、Auth **:8701**、
		// ★ SecurityHeaders **:8704** ⇒ ★ 本门按现状重钉为 [8684,8704]（★ 前值
		// ★ 8589-8609 ★）★★
		// ★ 2026-12-05 第四十五次重钉（L345 敏感 env 三件事轮）：★ 随链体再平移 +20
		// ★ ⇒ ★ 逐锚点实测：链体起点 `middleware.NewBuilder()` **:8704**、
		// ★ `Add(middleware.NewRecoveryMiddleware())` **:8705**、
		// ★ `Add(middleware.NewSecurityHeadersMiddleware())` **:8724**
		// ★ ⇒ ★ 本门按现状重钉为 [8704,8724]（★ 前值 8684-8704 ★）
		// ★ 漂移归属：★ **本轮改动**（★ 语义锚与判据不变、★ 只是位置平移 ★★）★★
		// ★ 2026-12-06 第四十六次重钉（L386／第 257 轮·兼容代理遮蔽轮全量门收口）：★ 随链体再平移 ⇒ ★ 逐锚点实测：链体起点 `middleware.NewBuilder()` **:8740**、★ `Add(middleware.NewRecoveryMiddleware())` **:8741**、★ `Add(middleware.NewAuthMiddleware(cfg.APIKey))` **:8757**、★ `Add(middleware.NewSecurityHeadersMiddleware())` **:8760**⇒ ★ 本门按现状重钉（★ 语义锚与判据不变、★ 只是位置平移 ★★）★★
		// ★ 漂移归属：★ **上游带入**（★ 本车道未改 `cmd/gateway/main.go` ★；★ 2026-12-05 审计归档已把这条门记为「红｜远端带入」★）★★
		// ★ 2026-12-07 第四十七次重钉（L417／第 288 轮·全量对齐轮）：★ 随链体再平移 +34 ⇒ ★ 逐锚点实测：链体起点 `middleware.NewBuilder()` **:8774**、★ `Add(middleware.NewRecoveryMiddleware())` **:8775**、★ `Add(middleware.NewAuthMiddleware(cfg.APIKey))` **:8791**、★ `Add(middleware.NewSecurityHeadersMiddleware())` **:8794**⇒ ★ 本门按现状重钉（★ 语义锚与判据不变、★ 只是位置平移 ★★）★★
		// ★ 漂移归属：★ **上游带入**（★ 对侧 `9f2fcf68e6`「feat(v1): add /v1/account and /v1/users/me account-probe endpoints（L410／第 281 轮）」于 2026-12-07 往 `cmd/gateway/main.go` 净增 34 行、★ 本车道本轮未改该文件 ★）★★
		// ★★ 2026-12-08 第四十八次重钉（L419／第 290 轮·对侧新推三笔的收口轮）：★ 随链体再平移 **+9** ⇒ ★ 逐锚点实测：链体起点 `middleware.NewBuilder()` **:8783**、★ `Add(middleware.NewRecoveryMiddleware())` **:8784**、★ `Add(middleware.NewAuthMiddleware(cfg.APIKey))` **:8800**、★ `Add(middleware.NewSecurityHeadersMiddleware())` **:8803**⇒ ★ 本门按现状重钉（★ 语义锚与判据不变、★ 只是位置平移 ★★）★★
		// ★ 漂移归属：★ **本轮改动**（★ 本车道在 `cmd/gateway/main.go` 的 `billing.SetupCronJobs(...)` 调用点补了第 7 参 `nil` ＋ 10 行理由注释、★ 净增 **9 行**、★ 位置在该链体之前 ⇒ ★ 全链体平移 ★★★）★★
		// ★★ 2026-12-08 第四十九次重钉（L419／第 290 轮·对侧再推 21 笔的收口续）：★ 随链体再平移 **+18**（★ 链体起点）/ **+21**（★ 链体终点）⇒ ★ 逐锚点实测：链体起点 `middleware.NewBuilder()` **:8801**、★ `Add(middleware.NewRecoveryMiddleware())` **:8802**、★ `Add(middleware.NewAuthMiddleware(cfg.APIKey))` **:8818**、★ `Add(middleware.NewSecurityHeadersMiddleware())` **:8824**⇒ ★ 本门按现状重钉（★ 语义锚与判据不变、★ 只是位置平移 ★★）★★ ⇒ ★ 漂移归属：★ **上游带入**（★ 对侧本轮 21 笔往 `cmd/gateway/main.go` 净增 18 行（★ 链前 ★）＋ 3 行（★ 链体内 ★）、★ 本车道本轮未改该文件 ★）★★
		file: "cmd/gateway/main.go", from: 8801, to: 8824, // ★★ 2026-12-01 第四十次重钉（L268 轮·本地推理服务自动感知）：★ 本轮在
		// ★ `cmd/gateway/main.go` 的 worker 接线处（★ `bg.NewLocalServiceWorker` ★）净增 **27 行**
		// ★ ⇒ ★ 逐锚点实测 Recovery **:9435**、Auth **:9451**、SecurityHeaders **:9454**
		// ★ ⇒ ★ 本门按现状重钉为 [9435,9454]（★ 前值 9408-9427 ★）★★
		// ★ 漂移归属：★ **本轮改动**（★ 语义锚与判据不变、★ 只是位置平移 ★★）★★
		// ★★ 2026-11-24 第二十四次重钉：★ 原锚 [9144,9163] ⇒ ★ 上游把
		// ★ `cmd/gateway/main.go` 的中间件链整体下移 ⇒ ★ Recovery 落到 **9206**、
		// ★ SecurityHeaders 落到 **9225** ⇒ ★ 本门按现状重钉为 [9205,9225]
		// ★（★ 覆盖链体起点 `middleware.NewBuilder()` 到 SecurityHeaders 那一行）★。
		// ★ 漂移归属（★ 实测、★ 不是推断）：★ ★★ `cmd/gateway/main.go` 与
		// ★ `cmd/gateway/main_pipeline.go` 在**基线 cd288ad0c 的隔离 worktree 上
		// ★ 与我方树逐字相同**（diff 无输出）⇒ ⇒ ⇒ 这段漂移**完全是上游带进来的**
		// ★ ⇒ ★ **上游未同步本对拍表** ⇒ ★ 我方只改对拍表、★ 不动上游代码。
		// ★ 同款自查（★ 逐锚点实测、★ 不按位移量推算）：
		// ★ Recovery 9206 / Logging 注释 9208 / maintain 注释 9161 /
		// ★ main_pipeline 启动日志 1523 ⇒ 四条锚点在两棵树上**完全同位**。
		// ★★★ 【2026-11-24 合并并行车后】：★ 并行车也独立重钉过同一锚点、
		// ★★★ 其区间写作 **[9205,9225]**（★ 把链体起点 `middleware.NewBuilder()`
		// ★★★ 那行也算了进去）★★ ⇒ ★★ **本门保留 [9206,9225]**（★ 逐字实测：
		// ★★ `Add(middleware.NewRecoveryMiddleware())` 在 **9206**、
		// ★★ `Add(middleware.NewSecurityHeadersMiddleware())` 在 **9225**）★★
		// ★★★ ⇒ ★★ 且与设计页 `docs/subsystems/request-surface.md` 引用的
		// ★★★ 「9206-9225」**逐字一致**（★ 两处必须同口径）★★★ ★★★
		mustContain: "middleware.NewRecoveryMiddleware()", kind: evidenceCode,
		certRef: "A1",
		why:     "HTTP 中间件链本体（Recovery 起、SecurityHeaders 止）★ 与认证表 A1 同一语义对象",
	},
	{
		// ★★ 2026-11-24 第二十四次重钉（★ 合并轮二十一）：★ 原锚 [9147,9154]
		// ★ ⇒ ★ 同上 ⇒ ★ 「Logging 必须排在 Auth」自陈注释漂到 **9208** ⇒
		// ★ 本门按现状重钉为 [9208,9215] ★。
		// ★★ 2026-11-24 第二十四次重钉：★ 原锚 [9147,9154] ⇒ ★ 现状 9208-9215
		// ★（★ 仍是那 8 行的自陈注释块 ⇒ 语义对象未变、★ 只是位置漂了）★。
		// ★★ 2026-11-26 第二十六次重钉：★ 原锚 [9208,9215] ⇒ ★ 两笔叠加
		// ★ （上游 +9 ＋ 本车道 +4）⇒ ★ 「Logging 必须排在 Auth」自陈注释漂到
		// ★ **9221-9228** ⇒ ★ 本门按现状重钉为 [9221,9228] ★（★ 仍是那 8 行的
		// ★ 自陈注释块 ⇒ 语义对象未变、★ 只是位置漂了；★ 合并树逐行实测 ★）。
		// ★★ 2026-11-26 合并轮（codex/211-statistics-v2-release 并入）：★
		// ★ 合并树逐行实测 ⇒ ★ 自陈注释块漂到 **9206-9213** ⇒ ★ 重钉 [9206,9213] ★。
		// ★★ 2026-11-26 审计轮重钉：★ 同上一条（★ 音频端点笔 +14 行 ★）⇒ ★
		// ★ 合并树逐行实测 ⇒ ★ 自陈注释块漂到 **9220-9227** ⇒ ★ 重钉 [9220,9227] ★
		// ★（★ 仍是那 8 行的自陈注释块 ⇒ 语义对象未变、★ 只是位置漂了 ★★）。
		// ★★ 2026-11-27 第二十九次重钉：★ 上游 `842f53987`（casdoor 模式闭环 P0）
		// ★ 在链体之前净增 13 行 ⇒ ★ 合并树逐行实测 ⇒ ★ 自陈注释块漂到 **9249-9256**
		// ★ ⇒ ★ 重钉 [9249,9256] ★（★ 仍是那 8 行的自陈注释块 ⇒ 语义对象未变、
		// ★ 只是位置漂了 ★★）。
		// ★★ 2026-11-28 第三十次重钉（P1 轮全量门收口）：★ 上游 16 笔合并
		// ★（plugin-runtime limiter 一族＋非管理员菜单重构）链前净增 ⇒ ★
		// ★ 合并树逐行实测 ⇒ ★ 自陈注释块漂到 **9297-9304** ⇒ ★ 重钉 [9297,9304] ★
		// ★（★ 仍是那 8 行的自陈注释块 ⇒ 语义对象未变、★ 只是位置漂了 ★★）。
		// ★★ 2026-11-28 第三十二次重钉（L142 轮）：★ main.go:4514 投影器接线
		// ★（NewProjectionProcessor）注释块链前净增 +8 ＋ 车道合并 +3 ⇒ ★
		// ★ 合并树逐行实测 ⇒ ★ 自陈注释块漂到 **9308-9315** ⇒ ★ 重钉 [9308,9315] ★
		// ★（★ 仍是那 8 行的自陈注释块 ⇒ 语义对象未变、★ 只是位置漂了 ★★）。
		// ★★ 2026-11-28 第三十三次重钉（A6/L153 部署追平轮全量门收口）：★
		// ★ 上游 A6 并行车 ad77e6fbaf（wantFamily）＋A5 731c207f73（CHECK 扩）
		// ★ 等笔在链前净增 ⇒ ★ 合并树逐行实测 ⇒ ★ 自陈注释块漂到 **9317-9324**
		// ★ ⇒ ★ 重钉 [9317,9324] ★（★ 仍是那 8 行的自陈注释块 ⇒ 语义对象未变、
		// ★ 只是位置漂了 ★★）。
		// ★★ 2026-11-29 第三十四次重钉（billing 接线包轮）：★ 本车道
		// ★ SetBillingAdmin 接线注释（cmd/gateway/main.go）＋ billing import
		// ★ 在链前净增 ⇒ ★ 合并树逐行实测 ⇒ ★ 自陈注释块漂到 **9327-9334** ⇒
		// ★ 重钉 [9327,9334] ★（★ 仍是那 8 行的自陈注释块 ⇒ 语义对象未变、
		// ★ 只是位置漂了 ★★）。
		// ★★ 2026-11-29 第三十五次重钉（billing 接线包第二批）：★ SetupStack
		// ★ 全组件装配块（main.go，+15 行）＋并行车道数据面接线块（+12 行）
		// ★ 在链前净增 ⇒ ★ 合并树逐行实测 ⇒ ★ 自陈注释块漂到 **9362-9369** ⇒
		// ★ 重钉 [9362,9369] ★（★ 仍是那 8 行的自陈注释块 ⇒ 语义对象未变、
		// ★ 只是位置漂了 ★★）。
		// ★★ 2026-11-29 第三十六次重钉（billing 数据面接线收口轮）：★ 同上
		// ★（cron 悬空句柄删净 -5 ＋ SetBillingEngineGate 接线块 +11）⇒
		// ★ 合并树逐行实测 ⇒ ★ 自陈注释块漂到 **9358-9365** ⇒
		// ★ 重钉 [9358,9365] ★（★ 仍是那 8 行的自陈注释块 ⇒ 语义对象未变、
		// ★ 只是位置漂了 ★★）。
		// ★★ 2026-11-30 第三十七次重钉（L176 billing 合流轮）：★ cron 实现
		// ★（cron.go）成库后恢复 main.go cron 接线（句柄声明 +4、SetupCronJobs
		// ★ +6、停机 Stop +4，链前净增 +14）⇒ ★ 合并树逐行实测 ⇒
		// ★ 自陈注释块漂到 **9366-9373** ⇒ ★ 重钉 [9366,9373] ★（★ 仍是那
		// ★ 8 行的自陈注释块 ⇒ 语义对象未变、★ 只是位置漂了 ★★）。
		// ★ 2026-12-01 第四十次重钉（L268 轮）：★ 随链体整体平移 +27 ⇒ ★ 重钉 [9437,9444]
		// ★（★ 仍是那 8 行的自陈注释块、★ 语义对象未变 ★★）。
		// ★ 2026-12-01 第四十一次重钉（L268 轮·同轮第二次）：★ 随链体再平移 +10 ⇒ ★ 重钉 [9447,9454]
		// ★（★ 仍是那 8 行的自陈注释块、★ 语义对象未变 ★★）。
		// ★ 2026-12-02 第四十二次重钉（12h 修订审计轮 P1-2）：★ 随链体再平移 +7 ⇒ ★ 重钉 [9454,9461]
		// ★（★ 仍是那 8 行的自陈注释块、★ 语义对象未变 ★★）。
		// ★ 2026-12-03 第四十三次重钉（L309 审计轮）：★ 窗口内 embedding-dim
		// ★ 等改动使链体再平移 +18 ⇒ ★ 重钉 [9472,9479] ★（★ 仍是那 8 行的
		// ★ 自陈注释块、★ 语义对象未变 ★★）。
		// ★ 2026-12-04 第四十四次重钉（SQLite 管理数据等价实现轮）：★ 随链体整体平移 +95 ⇒ ★ 重钉 [8686,8693]
		// ★（★ 仍是那 8 行的自陈注释块、★ 语义对象未变 ★★）。
		// ★ 2026-12-05 第四十五次重钉（L345 敏感 env 三件事轮）：★ 随链体再平移 +21 ⇒ ★ 重钉 [8707,8714]
		// ★（★ 仍是那 8 行的自陈注释块、★ 语义对象未变 ★★；★ 逐字实测「Logging 必须排在 Auth」在 **:8707** ★）。
		// ★ 2026-12-06 第四十六次重钉（L386／第 257 轮）：★ 随链体再平移 ⇒ ★ 逐字实测「Logging 必须排在 Auth」在 **:8743** ⇒ ★ 重钉 [8743,8750]（★ 仍是那 8 行的自陈注释块、★ 语义对象未变 ★★；★ 前值 8707-8714 ★）★
		// ★ 2026-12-07 第四十七次重钉（L417／第 288 轮）：★ 随链体再平移 +34 ⇒ ★ 逐字实测「Logging 必须排在 Auth」在 **:8777** ⇒ ★ 重钉 [8777,8784]（★ 仍是那 8 行注释块、★ 语义锚与判据不变 ★★；★ 前值 8743-8750 ★）★
		// ★★ 2026-12-08 第四十八次重钉（L419／第 290 轮）：★ 随链体再平移 **+9** ⇒ ★ 逐字实测「Logging 必须排在 Auth」在 **:8786** ⇒ ★ 重钉 [8786,8793]（★ 仍是那 8 行注释块、★ 语义锚与判据不变 ★★；★ 前值 8777-8784 ★）★ ⇒ ★ 漂移归属：★ **本轮改动**（★ 本车道在 `cmd/gateway/main.go` 补 `SetupCronJobs` 第 7 参 ＋ 10 行理由注释、★ 净增 9 行 ★）★★
		// ★★ 2026-12-08 第四十九次重钉（L419／第 290 轮·对侧再推 21 笔的收口续）：★ 随链体再平移 **+18** ⇒ ★ 逐字实测「Logging 必须排在 Auth」在 **:8804** ⇒ ★ 重钉 [8804,8811]（★ 仍是那 8 行注释块、★ 语义锚与判据不变 ★★；★ 前值 8786-8793 ★）★ ⇒ ★ 漂移归属：★ **上游带入**（★ 对侧 21 笔往 main.go 净增 18 行（★ 链前 ★）、★ 本车道本轮未改该文件 ★）★★
		file: "cmd/gateway/main.go", from: 8804, to: 8811,
		mustContain: "Logging 必须排在 Auth", kind: evidenceComment,
		why: "「Logging 必须在 Auth 之外」的**自陈注释**",
	},
	{
		// ★★ 2026-11-23（合并轮六）重钉：★ 原锚 [9086,9091] ⇒ ★ 上游在
		// ★ 「Middleware stack」注释块里插了 2 行（★ SecurityHeadersMiddleware
		// ★ 那段说明变长）⇒ ★ R49-A1 那条自陈注释从 9091 漂到 **9093** ⇒
		// ★ 本门按现状重钉为 [9091,9098]（★ 覆盖注释块 9093-9098 六行）★。
		// ★ 漂移归属：★ 上游 aac6602ab 轮改 cmd/gateway/main.go ⇒ ★ **上游
		// ★ 未同步本对拍表** ⇒ ★ 该红在基线 dd89c6bb6 上就在（★ 上游基线
		// ★ 自带红）⇒ ★ 我方只改对拍表、★ 不动上游代码。
		// ★★ 2026-11-24 第二十三次重钉：★ 原锚 [9091,9098] ⇒ ★ 上游
		// ★ `41d1eca87`（request_metrics 集成轮）在 `func main()` **早期**插了
		// ★ 18 行 ⇒ ★ R49-A1 那条自陈注释从 9091 漂到 **9111** ⇒
		// ★ 本门按现状重钉为 [9109,9116]（★ 覆盖注释块 9111-9116 六行）★。
		// ★ 漂移归属：★ 上游 `41d1eca87` 轮改 cmd/gateway/main.go ⇒ ★ **上游
		// ★ 未同步本对拍表** ⇒ ★ 该红在基线 `41d1eca87` 上就在（★ ★★ 基线
		// ★ 隔离 worktree 上逐字复现、★ 同 4 个子例、★ RC=1）⇒ ★ 我方只改
		// ★ 对拍表、★ 不动上游代码。
		// ★★ 2026-11-24 第二十四次重钉（★ 合并轮二十一）：★ 原锚 [9109,9116]
		// ★ ⇒ ★ 同上 ⇒ ★ R49-A1 那条自陈注释漂到 **9161** ⇒ ★ 本门按现状重钉为
		// ★ [9161,9168]（★ 覆盖注释块 9161-9166 六行）★。
		// ★★ 2026-11-26 第二十六次重钉：★ 原锚 [9161,9168] ⇒ ★ 两笔叠加
		// ★ （上游 +9 ＋ 本车道 +4）⇒ ★ R49-A1 那条自陈注释漂到 **9174-9179**
		// ★ ⇒ ★ 按原口径（注释块 6 行 ＋ 2）重钉为 [9174,9181]，设计页同步
		// ★ （★ 合并树逐行实测 ★）。
		// ★★ 2026-11-26 合并轮（codex/211-statistics-v2-release 并入）：★
		// ★ 合并树逐行实测 ⇒ ★ R49-A1 注释块漂到 **9159-9164** ⇒ ★ 重钉 [9159,9164] ★。
		// ★★ 2026-11-26 审计轮重钉：★ 同上（★ 音频端点笔 +14 行 ★）⇒ ★ 合并树逐行实测
		// ★ ⇒ ★ R49-A1 注释块漂到 **9173-9178** ⇒ ★ 重钉 [9173,9178] ★
		// ★（★ 仍是那 6 行注释块、★ 语义锚与判据不变 ★★）。
		// ★★ 2026-11-27 第二十九次重钉：★ 同上（★ `842f53987` 链前 +13 行 ★）⇒
		// ★ 合并树逐行实测 ⇒ ★ R49-A1 注释块漂到 **9202-9207** ⇒ ★ 重钉 [9202,9207] ★
		// ★（★ 仍是那 6 行注释块、★ 语义锚与判据不变 ★★）。
		// ★★ 2026-11-28 第三十次重钉（P1 轮全量门收口）：★ 同上（上游 16 笔
		// ★ 链前净增）⇒ ★ 合并树逐行实测 ⇒ ★ R49-A1 注释块漂到 **9243-9248** ⇒
		// ★ 重钉 [9243,9248] ★（★ 仍是那 6 行注释块、★ 语义锚与判据不变 ★★）。
		// ★★ 2026-11-28 第三十二次重钉（L142 轮）：★ 同上（接线注释 +8 ＋
		// ★ 车道合并 +3 ⇒ 链前净增 +11）⇒ ★ 合并树逐行实测 ⇒ ★ R49-A1 注释块
		// ★ 漂到 **9261-9266** ⇒ ★ 重钉 [9261,9266] ★（★ 语义锚与判据不变 ★★）。
		// ★★ 2026-11-28 第三十三次重钉（A6/L153 部署追平轮全量门收口）：★ 同上
		// ★（上游 A6/A5 等笔链前净增）⇒ ★ 合并树逐行实测 ⇒ ★ R49-A1 注释块
		// ★ 漂到 **9270-9275** ⇒ ★ 重钉 [9270,9275] ★（★ 仍是那 6 行注释块、
		// ★ 语义锚与判据不变 ★★）。
		// ★★ 2026-11-29 第三十四次重钉（billing 接线包轮）：★ 同上（本车道
		// ★ SetBillingAdmin 接线＋import 链前净增）⇒ ★ 合并树逐行实测 ⇒
		// ★ R49-A1 注释块漂到 **9280-9285** ⇒ ★ 重钉 [9280,9285] ★（★ 仍是那
		// ★ 6 行注释块、★ 语义锚与判据不变 ★★）。
		// ★★ 2026-11-29 第三十五次重钉（billing 接线包第二批）：★ 同上
		// ★（SetupStack 装配块＋数据面接线块链前净增）⇒ ★ 合并树逐行实测 ⇒
		// ★ R49-A1 注释块漂到 **9315-9320** ⇒ ★ 重钉 [9315,9320] ★（★ 仍是那
		// ★ 6 行注释块、★ 语义锚与判据不变 ★★）。
		// ★★ 2026-11-29 第三十六次重钉（billing 数据面接线收口轮）：★ 同上
		// ★（cron 悬空句柄删净 -5 ＋ SetBillingEngineGate 接线块 +11）⇒
		// ★ 合并树逐行实测 ⇒ ★ R49-A1 注释块漂到 **9311-9316** ⇒
		// ★ 重钉 [9311,9316] ★（★ 仍是那 6 行注释块、★ 语义锚与判据不变 ★★）。
		// ★★ 2026-11-30 第三十七次重钉（L176 billing 合流轮）：★ cron 接线
		// ★恢复（链前净增 +14，见 Logging 锚第三十七次注）⇒ ★ 合并树逐行
		// ★ 实测 ⇒ ★ R49-A1 注释块漂到 **9319-9324** ⇒ ★ 重钉 [9319,9324]
		// ★（★ 仍是那 6 行注释块、★ 语义锚与判据不变 ★★）。
		// ★ 2026-12-01 第四十次重钉（L268 轮）：★ 随链体整体平移 +27 ⇒ ★ 重钉 [9390,9395]
		// ★（★ 仍是那 6 行注释块、★ 语义锚与判据不变 ★★）。
		// ★ 2026-12-01 第四十一次重钉（L268 轮·同轮第二次）：★ 随链体再平移 +10 ⇒ ★ 重钉 [9400,9405]
		// ★（★ 仍是那 6 行注释块、★ 语义锚与判据不变 ★★）。
		// ★ 2026-12-02 第四十二次重钉（12h 修订审计轮 P1-2）：★ 随链体再平移 +7 ⇒ ★ 重钉 [9407,9412]
		// ★（★ 仍是那 6 行注释块、★ 语义锚与判据不变 ★★）。
		// ★ 2026-12-03 第四十三次重钉（L309 审计轮）：★ 随链体再平移 +18 ⇒ ★ 重钉 [9425,9430]。
		// ★ 2026-12-04 第四十四次重钉（SQLite 管理数据等价实现轮）：★ 随链体整体平移 +95 ⇒ ★ 重钉 [8639,8644]
		// ★（★ 仍是那 6 行注释块、★ 语义锚与判据不变 ★★）。
		// ★ 2026-12-05 第四十五次重钉（L345 敏感 env 三件事轮）：★ 随链体再平移 +21 ⇒ ★ 重钉 [8660,8665]
		// ★（★ 仍是那 6 行注释块、★ 语义锚与判据不变 ★★；★ 逐字实测「maintain 与 mobile」在 **:8660** ★）。
		// ★ 2026-12-06 第四十六次重钉（L386／第 257 轮）：★ 随链体再平移 ⇒ ★ 逐字实测「maintain 与 mobile」在 **:8696** ⇒ ★ 重钉 [8696,8701]（★ 仍是那 6 行注释块、★ 语义锚与判据不变 ★★；★ 前值 8660-8665 ★）★
		// ★ 2026-12-07 第四十七次重钉（L417／第 288 轮）：★ 随链体再平移 +34 ⇒ ★ 逐字实测「maintain 与 mobile」在 **:8730** ⇒ ★ 重钉 [8730,8735]（★ 仍是那 6 行注释块、★ 语义锚与判据不变 ★★；★ 前值 8696-8701 ★）★
		// ★★ 2026-12-08 第四十八次重钉（L419／第 290 轮）：★ 随链体再平移 **+9** ⇒ ★ 逐字实测「maintain 与 mobile」在 **:8739** ⇒ ★ 重钉 [8739,8744]（★ 仍是那 6 行注释块、★ 语义锚与判据不变 ★★；★ 前值 8730-8735 ★）★ ⇒ ★ 漂移归属：★ **本轮改动**（★ 本车道在 `cmd/gateway/main.go` 补 `SetupCronJobs` 第 7 参 ＋ 10 行理由注释、★ 净增 9 行 ★）★★
		// ★★ 2026-12-08 第四十九次重钉（L419／第 290 轮·对侧再推 21 笔的收口续）：★ 随链体再平移 **+18** ⇒ ★ 逐字实测「maintain 与 mobile」在 **:8757** ⇒ ★ 重钉 [8757,8762]（★ 仍是那 6 行注释块、★ 语义锚与判据不变 ★★；★ 前值 8739-8744 ★）★ ⇒ ★ 漂移归属：★ **上游带入**（★ 对侧 21 笔往 main.go 净增 18 行（★ 链前 ★）、★ 本车道本轮未改该文件 ★）★★
		file: "cmd/gateway/main.go", from: 8757, to: 8762,
		// ★★★ 【2026-11-24 合并并行车后】：★ 并行车也独立重钉过同一锚点、
		// ★★★ 其区间写作 **[9161,9166]**（★ 正好是那 6 行注释块）★★
		// ★★★ ⇒ ★★ **本门保留 [9161,9168]**（★ 与设计页
		// ★★★ `docs/subsystems/request-surface.md` 引用的「9161-9168」**逐字一致**
		// ★★★ ⇒ ★★ 两处必须同口径）★★★ ★★★
		mustContain: "maintain 与 mobile 两个挂载必须组合在链", kind: evidenceComment,
		why: "「maintain/mobile 必须组合在链内」的**自陈注释**",
	},
	{
		file: "domains/hooks/registry.go", from: 36, to: 36,
		mustContain: "func NewHookRegistry", kind: evidenceCode,
		certRef: "A7",
		why:     "HookRegistry 的定义（判死的机制本体）★ 与认证表 A7 同一语义对象",
	},
	{
		file: "domains/hooks/types.go", from: 13, to: 23,
		mustContain: "PhasePostResponse", kind: evidenceCode,
		why: "Hook 的 5 个旧阶段名（别名视图的词表）",
	},
	{
		file: "domains/streaming/executors/executor_chat.go", from: 95, to: 102,
		mustContain: "type ExecuteHooks struct", kind: evidenceCode,
		why: "执行器生命周期钩子的类型定义",
	},
	{
		// ★ 2026-10-29（R180 轮）：★ 上游把这段代码挪了位（★ 179 ⇒ 185）⇒ ⇒ 对拍表的行号区间跟着更新
		// ★ （★ 区间指向的【内容】没变 ⇒ ⇒ 这是【位置漂移】，★ 不是「证据没了」）。
		// ★★ R180 轮实测：★ 上游也独立把区间改到了 185 ⇒ ⇒ ★★ 双方改法【逐字一致】★
		// ★★ ⇒ ⇒ 合并时只冲突在【注释】上（★ 上游没写注释）⇒ ⇒ 这里两边都留。
		file: "domains/hooks/response/types.go", from: 185, to: 185,
		mustContain: "type ResponseInterceptor interface", kind: evidenceCode,
		why: "响应拦截链的接口（挂在 phase 上的那套机制）",
	},
	{
		file: "domains/pipeline/pipeline.go", from: 25, to: 40,
		mustContain: "PhasePreAuthentication", kind: evidenceCode,
		certRef: "A8",
		why:     "骨架的 16 个 phase 词表（唯一事实源）★ 与认证表 A8 同一语义对象",
	},
	{
		file: "cmd/gateway/main_pipeline.go", from: 1, to: 80,
		mustContain: "post-flight (telemetry,", kind: evidenceComment,
		why: "v1 的前飞/后飞「全部 inline」的自陈说明（★ 证据是包注释，不是代码）",
	},
	{
		file: "cmd/gateway/main_pipeline.go", from: 171, to: 180,
		mustContain: "func v2UsePipeline() bool", kind: evidenceCode,
		why: "v2 开关的读取（默认关、启动时读一次）",
	},
	{
		// ★★ 2026-11-24 第二十四次重钉（★ 合并轮二十一）：★ 原锚 [1515,1515]
		// ★ ⇒ ★ 上游在 main_pipeline.go 早期插了 8 行 ⇒ ★ v2 启动日志从 1515
		// ★ 漂到 **1523** ⇒ ★ 本门按现状重钉为 [1523,1523] ★。
		// ★★ 2026-11-24 第二十四次重钉：★ 原锚 [1515,1515] ⇒ ★ 现状 **1523**
		// ★（★ 仍是那一条 slog.Info 调用、★ 语义对象未变）★。
		// ★ 漂移归属同款：★ cmd/gateway/main_pipeline.go 在基线上与我方树逐字相同 ⇒ 上游带进来的。
		file: "cmd/gateway/main_pipeline.go", from: 1523, to: 1523,
		mustContain: "LLM_GATEWAY_USE_V2_PIPELINE=true", kind: evidenceCode,
		why: "v2 打开时的那条启动日志",
	},
	{
		file: "cmd/gateway/main_pipeline.go", from: 1030, to: 1040,
		mustContain: "v2pipe-", kind: evidenceCode,
		why: "D09 的 v2 request-id 合成与写回（★ 存在 ⇒ 那条差异不是「没实现」）",
	},
}

// docRefRe 匹配页面里的一处 `file:line` 引用。
//
// ★ 允许 `a.go:12`、`a.go:12-34`、`a.go:12,34` 三种形态。
var docRefRe = regexp.MustCompile("`([A-Za-z0-9_][A-Za-z0-9_./-]*\\.(go|md|sh)):([0-9]+(?:-[0-9]+)?(?:,[0-9]+)*)`")

// externalMarker 是「这条引用指向外部仓库」必须在页面上出现的标记。
const externalMarker = "magpie 侧"

// readRepoText 读仓内文件（相对仓根）并按行切开。
func readRepoText(t *testing.T, rel string) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", rel))
	if err != nil {
		t.Fatalf("读 %s 失败: %v", rel, err)
	}
	return strings.Split(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n")
}

// isCommentLine 判断一行是不是注释行（★ 整行注释）。
func isCommentLine(line string) bool {
	t := strings.TrimSpace(line)
	return strings.HasPrefix(t, "//") || strings.HasPrefix(t, "*") || strings.HasPrefix(t, "/*")
}

// refRange 解析引用里的行号集合（★ `12` / `12-34` / `12,34` ⇒ 起止区间）。
func refRange(spec string) (int, int) {
	parts := strings.Split(spec, ",")
	min, max := 0, 0
	for _, p := range parts {
		lo, hi := p, p
		if i := strings.Index(p, "-"); i >= 0 {
			lo, hi = p[:i], p[i+1:]
		}
		a, err1 := strconv.Atoi(lo)
		b, err2 := strconv.Atoi(hi)
		if err1 != nil || err2 != nil {
			continue
		}
		if min == 0 || a < min {
			min = a
		}
		if b > max {
			max = b
		}
	}
	return min, max
}

// coveredBy 判断某处引用（file + 行号区间）是否被对拍表某项覆盖。
//
// ★★★ 判据是**精确相等**（file + from + to 全等），★ **不是「区间重叠」**。
// ⇒ ★★ 原因（M38 变异挖出来的）：★ 用「重叠」判覆盖时，
// ★★ 页面把 `7724-7743` 改成 `7717-7738`（**有重叠**）⇒ 仍被判「已覆盖」⇒ 门绿
// ⇒ ⇒ ★★ 而「有重叠」恰恰就是**行号漂了**的形态 ⇒ ⇒ 判据必须精确。
func coveredBy(ev docEvidence, file string, from, to int) bool {
	return ev.file == file && ev.from == from && ev.to == to
}

// TestRequestSurfaceDocEveryReferenceIsCovered 是 C1：★★ **覆盖性**。
//
// ⇒ ★★ 页面里**每一处** `file:line` 引用都必须在对拍表里有对应项。
// ⇒ ⇒ 否则那一处引用就**没有门看管** ⇒ ★ 页面漂了也不会有人知道。
func TestRequestSurfaceDocEveryReferenceIsCovered(t *testing.T) {
	lines := readRepoText(t, requestSurfaceDocRelPath)

	for i, line := range lines {
		for _, m := range docRefRe.FindAllStringSubmatch(line, -1) {
			file, spec := m[1], m[3]
			from, to := refRange(spec)
			if from == 0 {
				continue
			}
			// ★ 指向不存在于本仓的文件 ⇒ 必须是**显式标注的外部引用**（C5 另判）。
			if _, err := os.Stat(filepath.Join("..", "..", file)); err != nil {
				if !strings.Contains(line, externalMarker) {
					t.Errorf("★ 设计页第 %d 行引用了不存在的文件 %s，且**没有**标为外部（%q）\n"+
						"★ ⇒ 这一处引用没有门看管 ⇒ 修法：要么指向仓内真实文件，要么标明是外部系统的路径",
						i+1, file, externalMarker)
				}
				continue
			}
			covered := false
			for _, ev := range requestSurfaceDocEvidence {
				if coveredBy(ev, file, from, to) {
					covered = true
					break
				}
			}
			if !covered {
				t.Errorf("★ 设计页第 %d 行的引用 **没有**被本门覆盖：%s:%s\n"+
					"★ ⇒ 那一处引用**没有门看管** ⇒ 修法：在 request_surface_doc_currency_test.go 的\n"+
					"★   requestSurfaceDocEvidence 里补一条（file/范围/关键字/证据在代码还是注释）",
					i+1, file, spec)
			}
		}
	}
}

// TestRequestSurfaceDocEvidenceStillHolds 是 C2 + C3：★★ **行号与关键字都要对得上**。
func TestRequestSurfaceDocEvidenceStillHolds(t *testing.T) {
	for _, ev := range requestSurfaceDocEvidence {
		t.Run(ev.why, func(t *testing.T) {
			lines := readRepoText(t, ev.file)
			// ── C2：行号范围必须在文件内 ──
			if ev.from < 1 || ev.to > len(lines) || ev.from > ev.to {
				t.Errorf("★ 对拍项 %s 的行号区间 [%d,%d] **越界**（该文件共 %d 行）\n"+
					"★ ⇒ 引用在指一个不存在的位置 ⇒ 修法：按现状改对拍表（并同步页面）",
					ev.file, ev.from, ev.to, len(lines))
				return
			}
			// ── C3：关键字必须在指定的那类行里 ──
			hit := false
			for _, line := range lines[ev.from-1 : ev.to] {
				isComment := isCommentLine(line)
				if (ev.kind == evidenceCode && !isComment) || (ev.kind == evidenceComment && isComment) {
					if strings.Contains(line, ev.mustContain) {
						hit = true
						break
					}
				}
			}
			if !hit {
				kindName := "代码行"
				if ev.kind == evidenceComment {
					kindName = "注释行"
				}
				t.Errorf("★ %s 的区间 [%d,%d] 里**没有**在%s上出现 %q\n"+
					"★ ⇒ 代码挪了位/那个构造没了 ⇒ ★ **设计页已与代码漂移**\n"+
					"★ 修法：按现状改对拍表（并同步页面上的引用）",
					ev.file, ev.from, ev.to, kindName, ev.mustContain)
			}
		})
	}
}

// TestRequestSurfaceDocHasNoStaleSelfClaim 是 C4：★★ **不许有不实自陈**。
//
// ★★ 本页开头曾自陈「本页的每条断言都有 file:line，且有门禁对拍现实
// （`scripts/ursmcheck/magpie_p0_extension_adjudication_test.go`）」
// ★★ 而**那个门并不对拍本页** ⇒ ⇒ 页面在给自己盖一个不存在的章。
func TestRequestSurfaceDocHasNoStaleSelfClaim(t *testing.T) {
	doc := strings.Join(readRepoText(t, requestSurfaceDocRelPath), "\n")

	mentioned := map[string]bool{}
	for _, m := range regexp.MustCompile(`scripts/ursmcheck/[A-Za-z0-9_]+\.go`).FindAllString(doc, -1) {
		mentioned[m] = true
	}
	if len(mentioned) == 0 {
		t.Fatalf("★ 设计页里一个门文件都没提到 ⇒ 它的「有门禁对拍现实」自陈已失效")
	}
	if !strings.Contains(doc, "request_surface_doc_currency_test.go") {
		t.Errorf("★ 设计页的自陈里**没有**点名本门（`request_surface_doc_currency_test.go`）\n" +
			"★ ⇒ 页面在声称「有门禁对拍现实」却没指向真的那道 ⇒ 修法：把自陈指向本门")
	}
	// ★★ 页里点名的**每一个**门文件都必须**真的存在**（防止点名一个不存在的门来充数）。
	for gate := range mentioned {
		if _, err := os.Stat(filepath.Join("..", "..", gate)); err != nil {
			t.Errorf("★ 设计页点名了门 %s，但它**不存在**\n"+
				"★ ⇒ 页面在拿一个不存在的门给自己背书", gate)
		}
	}
}

// TestRequestSurfaceDocDetectorHasTeeth 是 C6：★★ 量具自检。
//
// ⇒ 本门有**三个**判别函数（覆盖 / 关键字 / 注释判别）⇒ ★★ 每个都要有牙。
func TestRequestSurfaceDocDetectorHasTeeth(t *testing.T) {
	// ① refRange 的解析
	cases := []struct {
		spec string
		from int
		to   int
	}{
		{"36", 36, 36},
		{"7724-7743", 7724, 7743},
		{"745,757", 745, 757},
		{"1,5,9", 1, 9},
	}
	for _, tc := range cases {
		from, to := refRange(tc.spec)
		if from != tc.from || to != tc.to {
			t.Errorf("★ refRange(%q) = (%d,%d)，期望 (%d,%d)", tc.spec, from, to, tc.from, tc.to)
		}
	}

	// ② isCommentLine 的判别
	commentCases := map[string]bool{
		"    // 这是注释":         true,
		"\t// 这是注释":           true,
		"// 这是注释":             true,
		"   * 注释续行":           true,
		"x := 1 // 尾随注释":      false,
		`fmt.Sprintf("a//b")`: false,
		"func f() {}":         false,
	}
	for line, want := range commentCases {
		if got := isCommentLine(line); got != want {
			t.Errorf("★ isCommentLine(%q) = %v，期望 %v", line, got, want)
		}
	}

	// ③ coveredBy 的判别（★★ 必须**精确相等**：★ 「区间重叠」会把「行号漂了」误判成已覆盖）
	ev := docEvidence{file: "a.go", from: 10, to: 20}
	if !coveredBy(ev, "a.go", 10, 20) {
		t.Errorf("★ coveredBy 判否了「完全一致」的引用")
	}
	if coveredBy(ev, "a.go", 15, 16) {
		t.Errorf("★ coveredBy 判是了「区间不同」的引用（★ 必须是精确相等）")
	}
	if coveredBy(ev, "a.go", 21, 30) {
		t.Errorf("★ coveredBy 判是了「区间不重叠」的引用")
	}
	if coveredBy(ev, "b.go", 10, 20) {
		t.Errorf("★ coveredBy 判是了「不同文件」的引用")
	}
}

// ─────────────────────────────────────────────────────────────────────────────
// ★★★ C8：设计页与【认证表】的同语义区间必须**精确相等**
//
// ★★★ 这道判据补的是一种**第三方门**才抓得到的矛盾：
//
//	★ 本仓出现过「**同一交付里两份文件写了两组行号**」——
//	★ 审计档 §3.18.3 的 A1 认证说链在 `cmd/gateway/main.go:7725-7743`，
//	★ 而设计页当时写的是 `cmd/gateway/main.go:7724-7743`（差 1 行）。
//	★ ⇒ 两份都是「权威」，却互相矛盾 ⇒ ⇒ 读者拿到哪一份都可能是错的坐标。
//
// ★★ 而**只盯着设计页的门抓不到它**：★ 设计页与对拍表**一起**改 ⇒ 门照样绿。
// ★★ ⇒ 必须引入**第三方**（认证表）来对拍 ⇒ ⇒ 这就是本判据存在的全部理由。
//
// ★ 为什么「逐项登记 `certRef`」而不是「自动配对」：
// ★ ⇒ 认证表的覆盖面比设计页**大**（它认证整个计划书，设计页只讲请求面）
// ★ ⇒ 自动配对会产生**假红**（认证表提到 `main_pipeline.go:46-47`，设计页没引用它）。
// ★ ⇒ ⇒ 改为**显式登记**：只有「同一语义对象」的项才对拍。
const certTableAnchor = "##### 3.18.3"

// certRowRe 匹配认证表的一行（行首形如 `| A1 |`）。
var certRowRe = regexp.MustCompile(`^\|\s*(A\d+)\s*\|`)

// certRangeRe 在认证表读数列里抽第一个 `file:spec`。
//
// ★ 不要求反引号：★ 认证表读数列里的是 `cmd/gateway/main.go:7725-7743` **裸写**的。
var certRangeRe = regexp.MustCompile(`([A-Za-z0-9_][A-Za-z0-9_./-]*\.(?:go|md|sh|tsv|yml|yaml)):([0-9]+(?:-[0-9]+)?)`)

// certTableSection 取审计档 §3.18.3 认证表小节的正文。
func certTableSection(t *testing.T, lines []string) []string {
	t.Helper()
	start := -1
	for i, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), certTableAnchor) {
			start = i
			break
		}
	}
	if start < 0 {
		t.Fatalf("★ 审计档里找不到 %q ⇒ 认证表没了 ⇒ C8 没有对账对象", certTableAnchor)
	}
	end := len(lines)
	for i := start + 1; i < len(lines); i++ {
		if strings.HasPrefix(strings.TrimSpace(lines[i]), "##### ") {
			end = i
			break
		}
	}
	return lines[start:end]
}

// findCertRow 在认证表里取某一行（如 `A1`）。
func findCertRow(section []string, ref string) (string, bool) {
	for _, l := range section {
		if m := certRowRe.FindStringSubmatch(strings.TrimSpace(l)); len(m) == 2 && m[1] == ref {
			return l, true
		}
	}
	return "", false
}

// certRowRange 取认证表某行**读数列**里的文件与区间。
//
// ★ 读数列 = 第 3 个单元格（切分后下标 3：空 / 行号 / 计划书断言 / **当前读数**）。
func certRowRange(row string) (string, int, int, bool) {
	cells := strings.SplitN(row, "|", 5)
	if len(cells) < 4 {
		return "", 0, 0, false
	}
	m := certRangeRe.FindStringSubmatch(cells[3])
	if len(m) < 3 {
		return "", 0, 0, false
	}
	from, to := refRange(m[2])
	if from == 0 {
		return "", 0, 0, false
	}
	return m[1], from, to, true
}

// TestRequestSurfaceDocAgreesWithCertTable 是 C8。
func TestRequestSurfaceDocAgreesWithCertTable(t *testing.T) {
	lines := readRepoText(t, auditDocRelPath)
	section := certTableSection(t, lines)

	checked := 0
	for _, ev := range requestSurfaceDocEvidence {
		if ev.certRef == "" {
			continue
		}
		checked++
		row, ok := findCertRow(section, ev.certRef)
		if !ok {
			t.Errorf("★ 认证表里没有 %s 行（对拍项 %s 指向它）⇒ 对不了账", ev.certRef, ev.why)
			continue
		}
		f, from, to, ok := certRowRange(row)
		if !ok {
			t.Errorf("★ 认证表 %s 的读数列里读不出 file:line 区间 ⇒ 对不了账（对拍项：%s）",
				ev.certRef, ev.why)
			continue
		}
		if f != ev.file {
			t.Errorf("★ 认证表 %s 指向 %s，而对拍项指向 %s ⇒ **不是同一语义对象**\n"+
				"★ ⇒ 修法：要么改 certRef，要么改对拍项指向的文件",
				ev.certRef, f, ev.file)
			continue
		}
		if from != ev.from || to != ev.to {
			t.Errorf("★★ 认证表 %s 说 %s:%d-%d，而设计页/对拍表说 %s:%d-%d ⇒ ★★ **两份权威互相矛盾**\n"+
				"★★ ⇒ 读者拿到哪一份都可能是错的坐标 ⇒ 修法：两处对齐（改任一处都会红）",
				ev.certRef, f, from, to, ev.file, ev.from, ev.to)
		}
	}
	if checked == 0 {
		t.Fatal("★ 没有任何对拍项登记了 certRef ⇒ C8 恒绿（形同虚设）")
	}
	t.Logf("★ C8 对拍了 %d 项（认证表 ↔ 设计页的同语义区间）", checked)
}

// TestCertRowRangeExtractorHasTeeth 是 C9：★★ C8 的量具自检。
//
// ⇒ C8 依赖「从认证表一行里读出 file:line」这个提取器 ⇒ ★★ 若它恒读不出
// ⇒ ⇒ C8 会因为「对不了账」而…… 其实会红，但**红的原因是量具坏了**而不是数据矛盾
// ⇒ ⇒ ⇒ 必须自证它有牙。
func TestCertRowRangeExtractorHasTeeth(t *testing.T) {
	cases := []struct {
		name     string
		row      string
		wantFile string
		wantFrom int
		wantTo   int
		wantOK   bool
	}{
		{
			name:     "读数列里的裸 file:区间 ⇒ 读出",
			row:      "| A1 | 断言 | `cmd/gateway/main.go:7725-7743` **逐项一致** | ✅ |",
			wantFile: "cmd/gateway/main.go", wantFrom: 7725, wantTo: 7743, wantOK: true,
		},
		{
			name:     "单行号 ⇒ 区间退化为 (N,N)",
			row:      "| A7 | 断言 | 定义在 `domains/hooks/registry.go:36`；零调用 | ✅ |",
			wantFile: "domains/hooks/registry.go", wantFrom: 36, wantTo: 36, wantOK: true,
		},
		{
			name:   "读数列里没有 file:line ⇒ 读不出",
			row:    "| A4 | 断言 | 全仓非测试命中**只有一条注释** ⇒ **零生产引用** | ✅ |",
			wantOK: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, from, to, ok := certRowRange(tc.row)
			if ok != tc.wantOK {
				t.Fatalf("★ 提取器判错：ok=%v want=%v（样本 %q）\n"+
					"★ ⇒ C8 的结论不可信", ok, tc.wantOK, tc.row)
			}
			if !ok {
				return
			}
			if f != tc.wantFile || from != tc.wantFrom || to != tc.wantTo {
				t.Errorf("★ 提取器读错：got=(%s,%d-%d) want=(%s,%d-%d)（样本 %q）",
					f, from, to, tc.wantFile, tc.wantFrom, tc.wantTo, tc.row)
			}
		})
	}
}
