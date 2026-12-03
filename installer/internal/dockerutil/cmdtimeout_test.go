package dockerutil

// docker 命令**超时收口**的门（2026-11-23）
//
// ★★★ **这道门钉的是什么（★ 真实事故）**：★★★
//
//　★ 2026-11-23 本机 **Docker 守护进程僵死**（★ `docker ps` / `info` / `version`
//　★ 三个客户端**全部挂住不返回** ★）⇒ ★★ 而安装链上原有的 6 处 docker 调用
//　★ （★ `WaitForPG` / `VerifySchema` / 健康检查四处 ★）**全是 `exec.Command`
//　★ （★ 没有任何上限 ★）** ⇒ ★★ **安装链在 Docker 无响应时【无限挂住】**
//　★ ⇒ ★★ 连「PostgreSQL 启动超时 (Ns)」这句话**都打不出来** ★★。
//
// ★★★ **怎么测（★ 关键：★ 不依赖真 Docker）**：★★★
//
//　★ 用一只**假 `docker` 脚本**放在 PATH 前面（★ 与仓内既有做法同款
//　★ ——★ `emergency_cleanup_l3_truncate_guard_test.go` 等门都这么干 ★）：
//　★ ① **挂死形态**：★ `exec sleep 30` ⇒ ★ 模拟「客户端永不返回」★
//　★ ② **失败形态**：★ `exit 1` ⇒ ★ 模拟「命令本身失败」★
//　★ ③ **正常形态**：★ `echo ...` ⇒ ★ 模拟「命令成功」★
//
// ★ ⇒ ★★ **因此这道门在 Docker 完全不可用时也能跑、也能证** ★★
// ★ （★ 而 2026-11-23 那台机器上真 Docker 就是完全停着的 ★）。
//
// ★★★ **2026-12-04 修复 4 红 PATHEXT 事故（★ fixture 跨平台形态 ★）**：★★★
//
//　★ 旧 fixture 写无扩展名 `docker` ＋ `#!/bin/sh`：POSIX 下 LookPath 直接执行；
//　★ Windows 下 CreateProcess 对无扩展名文件**静默假成功**（★ 本机 Go 1.27
//　★ 实测：err=nil、stdout 空、连脚本里的 `exit 3` 都被吞成 exit 0 ★）⇒
//　★ RunDocker 恒判成功 ⇒ 「挂死」「stdout」两测必红、「真失败」测必假绿。
//　★ 现按 GOOS 分形态：windows ⇒ `docker.bat`（PATHEXT 原生、cmd 方言）；
//　★ 其它 ⇒ `docker` ＋ shebang（POSIX 原生、sh 方言）。★ 各调用点给两套 body。

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// fakeDocker 造一只假 `docker`（★ 放进 PATH 最前 ★）⇒ ★ 返回该目录。
//
// ★ shBody 是 POSIX sh 方言的脚本体；batBody 是 Windows cmd 方言的批处理体。
// ★ 只传一个形态的 body 时另一个传空串即可（当前平台不消费它）。
func fakeDocker(t *testing.T, shBody, batBody string) string {
	t.Helper()
	dir := t.TempDir()
	var p, content string
	if runtime.GOOS == "windows" {
		p = filepath.Join(dir, "docker.bat")
		content = "@echo off\r\n" + batBody + "\r\n"
	} else {
		p = filepath.Join(dir, "docker")
		content = "#!/bin/sh\n" + shBody + "\n"
	}
	if err := os.WriteFile(p, []byte(content), 0o755); err != nil {
		t.Fatalf("写假 docker 失败: %v", err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return dir
}

// hangDocker 造「挂死」形态。
//
// ★ 真睡眠 ⇒ 挂死时睡眠进程是假 docker 的直接子进程 ⇒ 超时 kill 不留孤儿
// ★ （POSIX 用 `exec sleep 30` 换掉 shell 进程本身）★。
//
// ★★ **Windows 形态为什么是「多条 1s ping 串行」（★ 2026-12-04 实测三轮
// ★★ 探针钉出来的）**：★★
//
//	★ ✗ `ping -n 31`（★ 单条 30s）——cmd 没有 exec 替换，ping 是 cmd 的
//	★   **子进程**；CommandContext kill 的是 cmd.exe，**ping 孤儿继续持有
//	★   stdout 管道写端** ⇒ `Output()` 等不到 EOF，**拖满 ping 全长 30s**
//	★   （★ 2s 上限形同虚设，实测 30.2s ★）。
//	★ ✗ `>nul 2>nul <nul` 三路重定向——救不了：Windows 句柄继承把管道写端
//	★   **复制进 ping 的句柄表**，重定向只改 std 句柄、不撤继承（实测仍 15.2s）。
//	★ ✗ `:loop / goto loop` 忙等——能精确收口（实测 2.0s），但满速空转
//	★   单核 CPU，健康检查最坏 45s 全程烧 CPU，不体面。
//	★ ✓ **多条 `ping -n 2`（≈1s）串行**——kill 后只有**当前那条** ping 孤儿
//	★   （★ ≤1s 自然结束、随即放掉管道 EOF ★），批处理其余行随 cmd 死亡
//	★   （★ 实测 5×1s 体在 2s 预算下 2.1s 返回，尾延迟 +0.1s ★）
//	★   ⇒ ★★ 收口精确且不满速空转 ★★。
func hangDocker(t *testing.T) {
	t.Helper()
	fakeDocker(t,
		"exec sleep 30",
		strings.Repeat("ping -n 2 127.0.0.1 >nul\r\n", 16))
}

// TestRunDockerTimesOutOnHungDaemon —— ★★ 挂死的 docker ⇒ ★ 到点必须返回 ★★。
func TestRunDockerTimesOutOnHungDaemon(t *testing.T) {
	hangDocker(t)
	start := time.Now()
	_, err := RunDocker(2*time.Second, "ps")
	elapsed := time.Since(start)
	if err == nil {
		t.Fatalf("★ 挂死的 docker 不该返回成功")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("★ 错误应为 context.DeadlineExceeded（★ 供调用方区分「超时」与「真失败」），★ 实际: %v", err)
	}
	if !strings.Contains(err.Error(), "超时") {
		t.Fatalf("★ 错误信息应含「超时」（★ 让运维一眼看出根因 ★），★ 实际: %v", err)
	}
	// ★ 到点收口：★ 2s 上限 ＋ 余量 ⇒ ★ 绝不能拖到 30s（★ 那就是没封顶 ★）
	if elapsed > 10*time.Second {
		t.Fatalf("★ 挂死 docker 下耗时 %v（★ 远超 2s 上限）⇒ ★ 没封顶", elapsed)
	}
}

// TestRunDockerReportsRealFailure —— ★ 命令本身失败 ⇒ ★ 错误里是「失败」而不是「超时」。
func TestRunDockerReportsRealFailure(t *testing.T) {
	fakeDocker(t,
		"echo 'boom' >&2\nexit 1",
		"echo boom 1>&2\r\nexit /b 1\r\n")
	_, err := RunDocker(5*time.Second, "ps")
	if err == nil {
		t.Fatalf("★ 非零退出不该返回成功")
	}
	if errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("★ 非零退出不该被当成超时: %v", err)
	}
	if !strings.Contains(err.Error(), "失败") {
		t.Fatalf("★ 错误信息应含「失败」，★ 实际: %v", err)
	}
	// ★★ 护栏盲区收口（2026-12-04）：★ 旧断言只查 err≠nil ⇒ 「docker 不存在」
	// ★（LookPath 失败）也会顺带绿——fixture 坏了测不出（★ 正是本轮 4 红事故
	// ★ 里「真失败」测假绿的形态 ★）。★ 现在必须证明错误里裹着**真的
	// ★ exec.ExitError（exit code 1）**：假 docker 被找到、被执行、以非零码
	// ★ 退出，三件事全部发生 ★★。
	var ee *exec.ExitError
	if !errors.As(err, &ee) {
		t.Fatalf("★ 错误必须包裹 exec.ExitError（证明假 docker 真被执行、以非零码退出），★ 实际类型: %T: %v", err, err)
	}
	if code := ee.ExitCode(); code != 1 {
		t.Fatalf("★ 退出码应为 1（fixture 语义），★ 实际: %d", code)
	}
	// ★★ stderr 的口径（★ 2026-12-04 实测钉过）：★★ `Output()` 的文档契约是
	// ★ 「stderr 进 ExitError.Stderr、不进 err.Error()」——**ExitError 的
	// ★ 错误文本只有 `exit status 1`**，**永远不含** stderr 内容（★ 本机
	// ★ 实测 ee.Stderr == "boom \r\n" ★）⇒ ★ 断言必须查 `ee.Stderr` 字段
	// ★ 而不是 `err.Error()` 文本 ★★。
	if !strings.Contains(string(ee.Stderr), "boom") {
		t.Fatalf("★ ExitError.Stderr 应含 fixture 的 boom 标记（★ 证明 stderr 真被采集），★ 实际: %q", string(ee.Stderr))
	}
}

// TestRunDockerReturnsStdout —— 成功路径仍要把 stdout 交给调用方。
func TestRunDockerReturnsStdout(t *testing.T) {
	fakeDocker(t,
		"echo kx-citus",
		"echo kx-citus")
	out, err := RunDocker(5*time.Second, "ps")
	if err != nil {
		t.Fatalf("不该失败: %v", err)
	}
	if !strings.Contains(string(out), "kx-citus") {
		t.Fatalf("stdout 应含容器名，★ 实际: %q", string(out))
	}
}

// TestHealthCheckerSurvivesHungDocker —— ★★★ 承重断言：★★
//
// ★★ 健康检查在 Docker 无响应时**必须到点返回**（★ 而不是把安装链卡死 ★）★★。
func TestHealthCheckerSurvivesHungDocker(t *testing.T) {
	hangDocker(t)
	hc := NewHealthChecker(18781, "kx-citus", "kx-redis", "pw", "kxuser", "llm_gateway")
	start := time.Now()
	report, _ := hc.RunAll(func(string) {})
	elapsed := time.Since(start)
	// ★ 四个 docker 检查各 10s 上限 ⇒ ★ 最坏 ~40s ⇒ ★ 断言它**没有无限挂**
	// ★ （★ 用一个明显更宽但仍有限的上界 ★）。
	if elapsed > 90*time.Second {
		t.Fatalf("★ 健康检查在挂死 docker 下耗时 %v ⇒ ★ 没收口", elapsed)
	}
	if report.ContainersOK || report.PGReadyOK || report.RedisOK || report.SchemaOK {
		t.Fatalf("★ 挂死 docker 下不该有任何一项判为 OK（★ 否则是「假绿」★）: %+v", report)
	}
}
