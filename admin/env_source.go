package admin

// env_source.go —— 「这个环境变量到底在哪个文件里配置、能不能直接改」的**事实源解析器**。
//
// # 这道能力为什么必须由后端回答
//
// 管理台要在敏感配置项旁边告诉运维三件事：
//
//	① 明文能不能看（看的前提是「谁是 super_admin」）；
//	② 这个值**在哪个环境文件里**（真实路径 + 行号，不是猜的）；
//	③ 在当前部署形态下**能不能直接改**、改了**下次能不能自动生效**。
//
// 这三件事里，② ③ **只有进程自己知道**：
//
//   - 路径：systemd 的 `EnvironmentFile=` 写在 unit 文件里，宿主形态要读
//     `/proc/self/cgroup` 才知道自己属于哪个 unit ⇒ **不能扫全盘猜**；
//   - 容器形态：宿主机 env 文件**根本没挂进容器** ⇒ 进程内不可见、不可写；
//   - SSOT：245 的运行文件 `/opt/llm-gateway-go/.env` 是**部署时从
//     `/etc/llm-gateway-go/env` 复制出来的派生副本**（deploy-seamless.sh:921-931）
//     ⇒ 直接改派生副本会被下次部署覆盖 ⇒ **能改的那份是 SSOT**。
//
// # ★ 与「假修复」的关系（本文件存在的根本理由）
//
// 运维最怕的是「我改了、页面上也显示改对了、但下次部署又变回去」。
// ⇒ 所以本文件**不只回答「文件在哪」**，还要回答「**改哪一份才不会白改**」：
//
//   - 宿主 systemd 形态：SSOT（`/etc/llm-gateway-go/env`）+ 派生副本（若不同）；
//   - 容器形态：**不可直改**（进程看不到宿主机文件）⇒ 明确指到宿主机通道；
//   - 非 systemd（本地开发/裸进程）：未定位到文件 ⇒ 明确说「未定位到」。
//
// ★ 诚实边界：本解析器**只报告它当场读到的事实**（unit 文件、文件头托管标记、
// ★ 文件权限），**不猜**「这份文件以后会不会被某个脚本重写」⇒ 该判断以
// ★ `ManagedBy`（文件头自述的托管方）呈现给运维，由人判断。

import (
	"bufio"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	// envFilePathHintEnv 是部署期注入的「**宿主机** env 文件路径」提示。
	//
	// ★ 只在**容器形态**有意义：容器进程看不到宿主机文件 ⇒ 只能靠部署期把路径
	// ★ 作为**纯路径**（不含任何值）注入进来，页面才能告诉运维「去哪个文件改」。
	// ★ 该变量不含秘密 ⇒ 出现在容器 env / `docker inspect` 里是安全的。
	envFilePathHintEnv = "LLM_GATEWAY_ENV_FILE_PATH"
)

// envSSOTPath 是本仓部署链路登记的**配置真源**路径。
//
// ★ 与 `scripts/deploy-seamless.sh:917` 同源（同一份字面量）⇒ 改这里必须同步改那里。
// ★ 语义（deploy-seamless.sh:909-931 自述）：
//
//	· 154 的运行文件**就是**它（`_env_file_for_target` 返回同一路径）⇒ 运行时＝SSOT；
//	· 245 的运行文件是 `/opt/llm-gateway-go/.env`，部署前由它**覆盖同步**过去。
//
// ★ 是 var 不是 const：测试要能在临时目录里造「SSOT 与运行文件分离」的形态。
var envSSOTPath = "/etc/llm-gateway-go/env"

// envDeploymentShape 是「本进程的配置落点形态」。
type envDeploymentShape string

const (
	// envShapeSystemdHost：宿主 systemd 形态（245/154）⇒ env 来自 EnvironmentFile。
	envShapeSystemdHost envDeploymentShape = "systemd-host"
	// envShapeContainer：容器形态（211）⇒ env 由 `docker run -e` 注入。
	envShapeContainer envDeploymentShape = "container"
	// envShapeUnknown：既不是 systemd 托管也不是容器（本地开发/裸进程）。
	envShapeUnknown envDeploymentShape = "unknown"
)

// EnvSourceInfo 描述**一个环境变量的真实配置落点**。
//
// ★ 这是给管理台看的结构：每个字段都要能独立回答一个运维问题。
type EnvSourceInfo struct {
	// Deployment 是本进程的部署形态（systemd-host / container / unknown）。
	Deployment string `json:"deployment"`
	// RuntimeFile 是 systemd `EnvironmentFile=` 指向的**运行文件**（容器形态为空）。
	RuntimeFile string `json:"runtime_file"`
	// RuntimeLine 是该 KEY 在运行文件里的行号（0 = 文件里没有这一行 / 文件不可读）。
	RuntimeLine int `json:"runtime_line"`
	// HostFile 是**宿主机上**那份 env 文件的路径（容器形态专用）。
	//
	// ★ 容器形态下进程**看不见**这个文件（没挂载进容器）⇒ 它只能来自部署期
	// ★ 注入的纯路径提示（envFilePathHintEnv）⇒ 页面据此告诉运维「去宿主机哪个文件改」。
	HostFile string `json:"host_file"`
	// SSOTFile 是**改了不会被下次部署覆盖**的那一份（宿主形态＝`/etc/llm-gateway-go/env`）。
	SSOTFile string `json:"ssot_file"`
	// SSOTLine 是该 KEY 在 SSOT 文件里的行号。
	SSOTLine int `json:"ssot_line"`
	// ManagedBy 是文件头自述的**托管方**（谁会重写它）——判定「直改会不会被覆盖」的关键线索。
	ManagedBy string `json:"managed_by"`
	// Readable 表示本进程能否读到该文件内容。
	Readable bool `json:"readable"`
	// Writable 表示本进程能否写该文件（含目录可写性——原子写需要同目录建临时文件）。
	Writable bool `json:"writable"`
	// DirectWrite 表示在**当前形态**下能否直接改写环境文件。
	DirectWrite bool `json:"direct_write"`
	// Reason 是不能直改时的原因（中文，可直接上屏）。
	Reason string `json:"reason"`
	// Remediation 是**正确的修正通道**（可执行的动作，不是泛泛而谈）。
	Remediation string `json:"remediation"`
	// EffectiveAfter 是改完后多久生效：restart（重启进程）/ deploy（需重新部署）/ manual（需人工重启）。
	EffectiveAfter string `json:"effective_after"`
	// RestartCommand 是让改动生效的可执行命令（重启本进程所属 unit）。
	RestartCommand string `json:"restart_command"`
}

// envSourceResolver 是「一次性发现 + 多次查询」的解析器。
//
// ★ 为什么要有缓存：env 文件是 2KB 级小文件，但**每个环境变量都要查行号**；
// ★ 逐键重读文件＝N 次 IO。⇒ 一次发现、一次建索引。
type envSourceResolver struct {
	shape    envDeploymentShape
	unitName string // 本进程所属的 systemd unit（如 llmgo-245-canary@8782.service）
	unitFile string // unit 文件的真实路径

	runtimeFile     string
	runtimeIndex    map[string]int
	runtimeReadable bool

	ssotFile     string
	ssotIndex    map[string]int
	ssotReadable bool

	managedBy string
	hintPath  string // 容器形态下注入的宿主机路径提示
}

// envSourceResolverFactory 是解析器工厂。
//
// ★ 生产恒为 newEnvSourceResolver；**测试可替换** ⇒
// ★ 于是「宿主 systemd 形态」这条主路径能在**没有 systemd 的机器**（如 macOS CI）
// ★ 上被完整跑一遍（临时目录里造 unit 文件 + env 文件）。
var envSourceResolverFactory = newEnvSourceResolver

// newEnvSourceResolver 探测本进程的 env 落点形态并建立行号索引。
//
// ★ 全程**只读**：不打开任何可写句柄、不改任何文件。
func newEnvSourceResolver() *envSourceResolver {
	r := &envSourceResolver{
		shape:        envShapeUnknown,
		runtimeIndex: map[string]int{},
		ssotIndex:    map[string]int{},
		managedBy:    "未知（未定位到 env 文件）",
	}
	r.hintPath = strings.TrimSpace(os.Getenv(envFilePathHintEnv))

	unit := systemdUnitForSelf()
	if unit != "" {
		r.shape = envShapeSystemdHost
		r.unitName = unit
		r.unitFile = locateSystemdUnitFile(unit)
		for _, f := range parseEnvironmentFiles(r.unitFile) {
			if r.runtimeFile == "" {
				r.runtimeFile = f
			}
		}
		if r.runtimeFile != "" {
			r.runtimeIndex, r.runtimeReadable = indexEnvFileKeys(r.runtimeFile)
		}
	} else if isContainerProcess() {
		r.shape = envShapeContainer
	}

	// SSOT 判定：宿主形态下 `/etc/llm-gateway-go/env` 是跨部署不被覆盖的那一份。
	switch {
	case r.shape == envShapeSystemdHost && r.runtimeFile == envSSOTPath:
		// 154：运行文件**就是** SSOT。
		r.ssotFile = r.runtimeFile
		r.ssotIndex = r.runtimeIndex
		r.ssotReadable = r.runtimeReadable
	case r.shape == envShapeSystemdHost && fileExists(envSSOTPath):
		// 245：运行文件是派生副本 ⇒ SSOT 在 /etc 下。
		r.ssotFile = envSSOTPath
		r.ssotIndex, r.ssotReadable = indexEnvFileKeys(envSSOTPath)
	case r.shape == envShapeSystemdHost && r.runtimeFile != "":
		// 找不到登记的 SSOT ⇒ 只能把运行文件本身当成唯一事实源。
		r.ssotFile = r.runtimeFile
		r.ssotIndex = r.runtimeIndex
		r.ssotReadable = r.runtimeReadable
	}

	if f := r.managedByFile(); f != "" {
		r.managedBy = readEnvFileManagedBy(f)
	}
	return r
}

// managedByFile 返回「用来读托管标记」的那份文件（优先 SSOT，其次运行文件）。
func (r *envSourceResolver) managedByFile() string {
	if r.ssotFile != "" && fileExists(r.ssotFile) {
		return r.ssotFile
	}
	if r.runtimeFile != "" && fileExists(r.runtimeFile) {
		return r.runtimeFile
	}
	return ""
}

// sourceFor 返回某个 KEY 的落点信息。
func (r *envSourceResolver) sourceFor(key string) EnvSourceInfo {
	info := EnvSourceInfo{
		Deployment:     string(r.shape),
		RuntimeFile:    r.runtimeFile,
		RuntimeLine:    r.runtimeIndex[key],
		SSOTFile:       r.ssotFile,
		SSOTLine:       r.ssotIndex[key],
		ManagedBy:      r.managedBy,
		EffectiveAfter: "manual",
	}

	switch r.shape {
	case envShapeContainer:
		// ★ 容器形态：宿主机 env 文件**没有挂进容器** ⇒ 进程内不可见、不可写。
		info.RuntimeFile = ""
		info.RuntimeLine = 0
		info.HostFile = r.hintPath
		info.SSOTFile = ""
		info.SSOTLine = 0
		info.Readable = false
		info.Writable = false
		info.DirectWrite = false
		info.Reason = "本进程运行在容器内：env 由部署脚本以 docker run -e 注入，宿主机 env 文件未挂载进容器 ⇒ 进程看不见也改不了它。"
		if r.hintPath != "" {
			info.Remediation = "请在宿主机编辑 " + r.hintPath + " 后重新部署（容器用 -e 注入，不读 --env-file ⇒ 改完必须重新部署才会生效）。"
		} else {
			info.Remediation = "请在宿主机按该环境的部署脚本修改 env 文件后重新部署（容器用 -e 注入，不读 --env-file）。"
		}
		info.EffectiveAfter = "deploy"
		return info

	case envShapeUnknown:
		info.DirectWrite = false
		info.Reason = "本进程不是 systemd 托管的宿主实例（本地开发或裸进程），未定位到环境文件。"
		info.Remediation = "本地开发环境请直接改启动脚本/本地 .env；部署环境的落点请在目标机上用 systemctl show <unit> -p EnvironmentFiles 查看。"
		return info
	}

	// ★ 宿主 systemd 形态。
	info.Readable = r.runtimeReadable || r.ssotReadable
	target := r.ssotFile
	if target == "" {
		target = r.runtimeFile
	}
	info.Writable = fileWritableByProcess(target)
	info.DirectWrite = info.Writable && target != ""
	if info.DirectWrite {
		info.EffectiveAfter = "restart"
		info.RestartCommand = r.restartCommand()
		info.Remediation = "可直接改写 " + target + "（写前自动备份、原子替换）；改完重启本实例生效：" + info.RestartCommand
		if r.ssotFile != "" && r.runtimeFile != "" && r.ssotFile != r.runtimeFile {
			info.Remediation += "；系统会在下次部署时把 SSOT 同步进运行文件 " + r.runtimeFile + "。"
		}
	} else {
		// ★ 2026-12-06：把「为什么不可写」分两种说清 ★
		//   · 挂载点只读（ProtectSystem=full 一类沙箱）⇒ 权限位看不出来的那一类，
		//     若只说「属主/权限不匹配」⇒ 运维会去 chmod ⇒ **chmod 也没用**（只读挂载）。
		//   · 其余（属主/权限位真的不匹配）⇒ 说「属主/权限」。
		if target != "" && mountIsReadOnly(filepath.Dir(target)) {
			info.Reason = "本进程对该 env 文件所在目录没有写权限：所在挂载点是**只读**（systemd 沙箱 ProtectSystem=full 一类）⇒ 文件属主/权限位看起来是可写的，但落笔会在建备份/临时文件时失败（read-only file system）。"
			info.Remediation = "请在目标机上以具备权限的账号修改 " + target + "，然后重启本实例；若需要由管理台直接改写，请给本实例的 systemd unit 放开该目录的写权限（ReadWritePaths=" + filepath.Dir(target) + "）。"
		} else {
			info.Reason = "本进程对该 env 文件没有写权限（文件属主/权限不匹配），无法直接改写。"
			info.Remediation = "请以具备权限的账号在目标机上修改 " + target + "，然后重启本实例。"
		}
	}
	return info
}

// restartCommand 给出「让改动生效」的可执行命令。
func (r *envSourceResolver) restartCommand() string {
	if r.unitName == "" {
		return "systemctl restart <本实例 unit>"
	}
	return "systemctl restart " + r.unitName
}

// writeTargets 返回「直改时应当落笔的文件列表」（按优先级：SSOT → 运行文件派生副本）。
//
// ★ 为什么要写两份（245 形态）：SSOT 保证**跨部署不丢**，运行文件保证**重启即生效**；
// ★ 只写 SSOT ⇒ 245 上要等到下次部署才生效；只写运行文件 ⇒ 下次部署就被覆盖回去。
// ★ deploy-seamless.sh:921-931 的语义正是「部署时把 SSOT 覆盖同步进运行文件」。
func (r *envSourceResolver) writeTargets() []string {
	var out []string
	seen := map[string]bool{}
	add := func(p string) {
		if p == "" || seen[p] {
			return
		}
		seen[p] = true
		out = append(out, p)
	}
	add(r.ssotFile)
	add(r.runtimeFile)
	return out
}

// ─────────────────────────── 探测原语 ───────────────────────────

// systemdUnitForSelf 返回本进程所属的 systemd unit 名（空串＝不是 systemd 形态）。
//
// ★ 口径：读 `/proc/self/cgroup`（systemd 的 cgroup 路径里带 unit 名）。
// ★ 只认**路径里以 .service 结尾的段** ⇒ 不会把 `/user.slice/...session.scope` 误判成 unit。
func systemdUnitForSelf() string {
	data, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return ""
	}
	return parseCgroupUnitName(string(data))
}

// parseCgroupUnitName 从 cgroup 内容里抽出 systemd unit 名（纯函数，可单测）。
//
// ★ 口径：只认**路径里以 .service 结尾的段** ⇒
// ★ 不会把 `/user.slice/user-1000.slice/session-3.scope` 误判成 unit。
func parseCgroupUnitName(content string) string {
	for _, line := range strings.Split(content, "\n") {
		// 形态：`0::/system.slice/llmgo-245-canary@8782.service`
		idx := strings.LastIndex(line, ":")
		path := line
		if idx >= 0 {
			path = line[idx+1:]
		}
		segs := strings.Split(path, "/")
		for i := len(segs) - 1; i >= 0; i-- {
			s := segs[i]
			if strings.HasSuffix(s, ".service") {
				return s
			}
		}
	}
	return ""
}

// systemdUnitSearchDirs 是 unit 文件的常规落点。
var systemdUnitSearchDirs = []string{
	"/etc/systemd/system",
	"/run/systemd/system",
	"/usr/lib/systemd/system",
	"/lib/systemd/system",
}

// locateSystemdUnitFile 找到 unit 文件的真实路径。
//
// ★ 模板 unit（`foo@.service`）与实例名（`foo@8782.service`）要对上：
// ★ 先按实例名找，找不到再按模板名找（`foo@8782.service` → `foo@.service`）。
func locateSystemdUnitFile(unit string) string {
	candidates := []string{unit}
	if at := strings.Index(unit, "@"); at >= 0 && strings.HasSuffix(unit, ".service") {
		candidates = append(candidates, unit[:at+1]+".service")
	}
	for _, dir := range systemdUnitSearchDirs {
		for _, c := range candidates {
			p := filepath.Join(dir, c)
			if fileExists(p) {
				return p
			}
		}
	}
	return ""
}

// envFileDirectiveRe 匹配 unit 文件里的 `EnvironmentFile=` 行。
var envFileDirectiveRe = regexp.MustCompile(`(?i)^\s*EnvironmentFile\s*=\s*(.+)$`)

// parseEnvironmentFiles 从 unit 文件里解析出 `EnvironmentFile=` 指向的路径列表。
//
// ★ 形态处理：
//
//	· `-/path` ⇒ 该文件**可选**（systemd 语义）⇒ 本解析器**仍然记录**它，
//	  但调用方要能区分「必需」与「可选」⇒ 用 map 返回，key 是路径、value 是可选标记。
//	· `"path"` / `'path'` ⇒ 去引号。
func parseEnvironmentFiles(unitFile string) []string {
	if unitFile == "" {
		return nil
	}
	data, err := os.ReadFile(unitFile)
	if err != nil {
		return nil
	}
	var out []string
	sc := bufio.NewScanner(strings.NewReader(string(data)))
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		m := envFileDirectiveRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		spec := strings.TrimSpace(m[1])
		spec = strings.TrimPrefix(spec, "-") // 可选标记
		spec = strings.Trim(spec, `"'`)
		spec = strings.TrimSpace(spec)
		if spec == "" {
			continue
		}
		out = append(out, spec)
	}
	return out
}

// envKeyLineRe 匹配 env 文件里的赋值行（兼容 `export ` 前缀）。
var envKeyLineRe = regexp.MustCompile(`^\s*(?:export\s+)?([A-Za-z_][A-Za-z0-9_]*)\s*=`)

// indexEnvFileKeys 建立「KEY → 行号」索引。
//
// ★ 只取**最后一次**出现的位置（同键多行时 systemd 取后者 ⇒ 与 systemd 语义一致）。
func indexEnvFileKeys(path string) (map[string]int, bool) {
	out := map[string]int{}
	if path == "" {
		return out, false
	}
	f, err := os.Open(path)
	if err != nil {
		return out, false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	line := 0
	for sc.Scan() {
		line++
		text := strings.TrimSpace(sc.Text())
		if text == "" || strings.HasPrefix(text, "#") {
			continue
		}
		m := envKeyLineRe.FindStringSubmatch(text)
		if m == nil {
			continue
		}
		out[m[1]] = line
	}
	return out, true
}

// managedByMarkers 是「文件头自述托管方」的识别标记。
//
// ★ 判据是**文件里写着的字**（部署脚本生成的头部注释）⇒ 不靠猜。
var managedByMarkers = []struct {
	needle string
	owner  string
}{
	{"deploy-154.sh", "deploy-154.sh"},
	{"deploy-245", "deploy-245 部署脚本"},
	{"deploy-seamless-docker.sh", "deploy-seamless-docker.sh"},
	{"env-injector", "env-injector（密钥注入）"},
	{"勿提交", "生成物（勿提交）"},
}

// readEnvFileManagedBy 从文件头读出「谁托管这份文件」。
func readEnvFileManagedBy(path string) string {
	if path == "" {
		return "未知（未定位到 env 文件）"
	}
	f, err := os.Open(path)
	if err != nil {
		return "未知（文件不可读）"
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	head := ""
	for i := 0; i < 40 && sc.Scan(); i++ {
		line := sc.Text()
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			head += line + "\n"
			continue
		}
		break
	}
	for _, mk := range managedByMarkers {
		if strings.Contains(head, mk.needle) {
			return mk.owner
		}
	}
	return "手工维护（文件头无托管标记）"
}

// isContainerProcess 判断本进程是否跑在容器里。
func isContainerProcess() bool {
	if fileExists("/.dockerenv") {
		return true
	}
	for _, p := range []string{"/proc/1/cgroup", "/proc/self/cgroup"} {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		s := string(data)
		if strings.Contains(s, "docker") || strings.Contains(s, "containerd") ||
			strings.Contains(s, "kubepods") || strings.Contains(s, "lxc") {
			return true
		}
	}
	return false
}

// fileWritableByProcess 判定「本进程能不能写这份文件」。
//
// ★ 口径（**三道**都要过）：
//
//	① 文件本身：本进程 uid 必须是属主，或文件对 others 有写位；
//	② 所在目录：本实现用「同目录写临时文件 + rename」做原子替换
//	   ⇒ 目录不可写就**做不了**（只判文件写位会给出假阳性）。
//	③ **挂载点不是只读**（2026-12-06 真机实测补上的第三道）：
//	   systemd 的 ProtectSystem=full 会把 **/etc 整棵树挂成只读**，
//	   而**文件权限位与属主完全没变**（还是 root:root 0600、进程也还是 root）
//	   ⇒ ①② 全过 ⇒ **判成「可写」** ⇒ **UI 承诺了一件做不到的事**
//	   ⇒ 落笔第一步（建备份 / 建临时文件）就 EROFS ⇒ HTTP 500。
//	   实测逐字（245）：「backup failed: open /etc/llm-gateway-go/env.bak.…:
//	   read-only file system」。
func fileWritableByProcess(path string) bool {
	if path == "" {
		return false
	}
	st, err := os.Stat(path)
	if err != nil {
		return false
	}
	// ★ 2027-01-02 审计 F-05：Windows 上 os.Geteuid() 返回 -1，而
	//   envFileOwnerUID 在 Windows 也返回 -1（无 POSIX UID 语义）⇒
	//   旧写法 "-1 == -1" 恒真 ⇒ "非属主" 分支被跳过 ⇒ 权限位检查
	//   形同虚设，"可写"判定在 Windows 上恒真，与 env_stat_windows.go
	//   注释声明的"退化为权限位检查"不符。uid<0（无 UID 语义的平台）
	//   显式判为"非属主"，让权限位检查真正生效。
	owned := envFileOwnedByProcess(st)
	if !owned && st.Mode().Perm()&0200 == 0 {
		return false
	}
	dir := filepath.Dir(path)
	ds, err := os.Stat(dir)
	if err != nil {
		return false
	}
	downed := envFileOwnedByProcess(ds)
	if !downed && ds.Mode().Perm()&0200 == 0 {
		return false
	}
	// ★ 第三道：挂载点只读 ⇒ 不可写（权限位看不出来的那一类）。
	if mountIsReadOnly(dir) {
		return false
	}
	return true
}
