package autoupdate

// buildseq_release_test.go — 「构建元数据版本」的版本新旧判定（2026-12-06 自更新审计轮）。
//
// 真机读数（本轮缺陷的由来）：
//
//	154 跑 build_seq 3244（版本串 "2.6.20-3d8fcb9f-20261205-3244"），
//	发布源最新只有 2.6.20 / build_seq 3220
//	⇒ 旧口径（纯 semver 比较）把 "2.6.20" 判成比 "2.6.20-3d8fcb9f-..." 更新
//	⇒ 检索面每小时报一次「有新版」⇒ 点安装就是**降级**。
//
// 本文件钉住三件事：
//  1. 构建元数据后缀的**识别形态**（末段纯数字 ⇒ 构建序号；否则是预发布标签）；
//  2. 判定尺子（版本线优先、同线比 build_seq）；
//  3. 两道防线：检索面（Checker）不再把「不更新的候选」当更新、安装面（Executor）拒绝降级。

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestVersionCoreAndExtractBuildSeq(t *testing.T) {
	cases := []struct {
		version string
		core    string
		seq     int
	}{
		// 部署产物的真实形态：<semver>-<git>-<YYYYMMDD>-<seq>
		{"2.6.20-3d8fcb9f-20261205-3244", "2.6.20", 3244},
		{"2.6.20-c353d1df-20261206-3416", "2.6.20", 3416},
		// 少了 git 段的形态
		{"2.6.20-20261205-3244", "2.6.20", 3244},
		// <semver>-<seq> 形态
		{"1.13.0-770", "1.13.0", 770},
		// 纯 semver：没有构建元数据
		{"2.6.20", "2.6.20", 0},
		{"v2.6.20", "2.6.20", 0},
		// 预发布标签**不是**构建元数据 ⇒ 必须保留其语义
		{"2.6.20-rc.1", "2.6.20-rc.1", 0},
		{"2.6.20-alpha", "2.6.20-alpha", 0},
		// git-describe 兜底形态
		{"247-gaa92c0a0", "247-gaa92c0a0", 0},
		// 空串
		{"", "", 0},
	}
	for _, c := range cases {
		if got := VersionCore(c.version); got != c.core {
			t.Errorf("VersionCore(%q) = %q, want %q", c.version, got, c.core)
		}
		if got := ExtractBuildSeq(c.version); got != c.seq {
			t.Errorf("ExtractBuildSeq(%q) = %d, want %d", c.version, got, c.seq)
		}
	}
}

// TestCompareReleaseYardstick 钉住判定尺子本身。
func TestCompareReleaseYardstick(t *testing.T) {
	const (
		currentVersion = "2.6.20-3d8fcb9f-20261205-3244"
		currentSeq     = 3244
	)
	cases := []struct {
		name       string
		relVersion string
		relSeq     int
		want       int // -1 候选是更新 ／ 0 无法区分 ／ 1 候选是降级
	}{
		// ★ 本轮缺陷本体：同一条版本线的**更早**构建 ⇒ 降级（不是更新）。
		{"same line older build", "2.6.20", 3220, 1},
		// 同一条版本线、同一个构建 ⇒ 无法区分（不是更新）。
		{"same line same build", "2.6.20", 3244, 0},
		// 同一条版本线、**更新**的构建 ⇒ 更新。
		{"same line newer build", "2.6.20", 3250, -1},
		// 更高的版本线 ⇒ 更新（哪怕 build_seq 更小：版本线优先）。
		{"newer line smaller seq", "2.6.21", 1, -1},
		// 更低的版本线 ⇒ 降级（哪怕 build_seq 更大：版本线优先）。
		{"older line bigger seq", "2.6.19", 99999, 1},
		// 远端不知道 build_seq ⇒ 版本线相同就判「无法区分」，不猜。
		{"same line unknown seq", "2.6.20", 0, 0},
	}
	for _, c := range cases {
		got := CompareRelease(currentVersion, currentSeq, c.relVersion, c.relSeq)
		if got != c.want {
			t.Errorf("%s: CompareRelease(%q,%d, %q,%d) = %d, want %d",
				c.name, currentVersion, currentSeq, c.relVersion, c.relSeq, got, c.want)
		}
	}
}

// TestCheckerRejectsRemoteCandidateThatIsNotNewer — 检索面第一道防线。
//
// 远端（维护面）把「同一条版本线的更早构建」报成新版时，网关必须自己复核并否掉：
// 结论是「已是最新」，且**不落库、不提醒、不告警、不作为安装目标**。
func TestCheckerRejectsRemoteCandidateThatIsNotNewer(t *testing.T) {
	ctx := context.Background()
	store := newStubStore()
	src := &stubSource{release: &RemoteRelease{
		Version:  "2.6.20",
		BuildSeq: 3220,
		Channel:  ChannelStable,
	}}
	checker := NewChecker(store, src, func() (string, int) {
		return "2.6.20-3d8fcb9f-20261205-3244", 3244
	}, ChannelStable)

	result := checker.CheckOnce(ctx)
	if result.Error != "" {
		t.Fatalf("unexpected error: %s", result.Error)
	}
	if !result.UpToDate {
		t.Fatalf("a stale remote candidate must not be reported as an update: %+v", result)
	}
	if result.Latest != nil {
		t.Fatalf("a stale remote candidate must not become an install target: %+v", result.Latest)
	}
	if result.Warning == "" {
		t.Fatal("the rejected candidate must be recorded as a warning, not silently dropped")
	}
	// 不落库：本地 releases 表是检索器的产物 ⇒ 不写它，客户面也就不会读出「有更新」。
	if _, err := store.GetRelease(ctx, "2.6.20"); err == nil {
		t.Fatal("the rejected candidate must not be persisted into the local releases table")
	}
	// 不提醒：提醒行就是「待处理的升级任务」⇒ 不该为一次降级候选生成。
	store.mu.Lock()
	logs := len(store.logs)
	store.mu.Unlock()
	if logs != 0 {
		t.Fatalf("the rejected candidate must not create a reminder row, got %d", logs)
	}
}

// TestCheckerAcceptsGenuineNewerRelease — 反向：真的更新照旧被认领。
func TestCheckerAcceptsGenuineNewerRelease(t *testing.T) {
	ctx := context.Background()
	store := newStubStore()
	src := &stubSource{release: &RemoteRelease{
		Version:  "2.6.21",
		BuildSeq: 3300,
		Channel:  ChannelStable,
	}}
	checker := NewChecker(store, src, func() (string, int) {
		return "2.6.20-3d8fcb9f-20261205-3244", 3244
	}, ChannelStable)

	result := checker.CheckOnce(ctx)
	if result.Error != "" {
		t.Fatalf("unexpected error: %s", result.Error)
	}
	if result.UpToDate || result.Latest == nil {
		t.Fatalf("a genuine newer release must be offered: %+v", result)
	}
	if result.Latest.Version != "2.6.21" || result.Latest.BuildSeq != 3300 {
		t.Fatalf("unexpected latest: %+v", result.Latest)
	}
	if _, err := store.GetRelease(ctx, "2.6.21"); err != nil {
		t.Fatalf("a genuine newer release must be persisted: %v", err)
	}
}

// TestExecutorRefusesDowngradeInstall — 安装面第二道防线。
//
// 安装入口是独立的 HTTP 面（不经过检索面）⇒ 必须自己挡一次降级。
func TestExecutorRefusesDowngradeInstall(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	binPath := filepath.Join(root, "llm-gateway-go")
	if err := os.WriteFile(binPath, []byte("old-binary"), 0o755); err != nil {
		t.Fatalf("write: %v", err)
	}

	artifact := filepath.Join(root, "artifact.bin")
	sum := writeFakeBinary(t, artifact, 1<<20)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, artifact)
	}))
	defer srv.Close()

	store := newStubStore()
	if err := store.CreateRelease(ctx, &Release{
		Version: "2.6.20", BuildSeq: 3220, Channel: ChannelStable,
		ImageDigest: sum, ImageTag: "2.6.20", Title: "2.6.20", CreatedBy: "test",
	}); err != nil {
		t.Fatalf("seed release: %v", err)
	}

	installer := NewInstaller(binPath, filepath.Join(root, "backups"), filepath.Join(root, "data"))
	installer.SetMinBinarySize(1024)
	exec := NewExecutor(store, NewDownloader(filepath.Join(root, "dl")), installer,
		func() (string, int) { return "2.6.20-3d8fcb9f-20261205-3244", 3244 },
		WithArtifactURLTemplate(srv.URL+"/{version}"),
		WithExecutorInstanceID("gw-test"))

	if _, err := exec.Start(ctx, InstallRequest{Version: "2.6.20"}); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		cur := exec.Current()
		if cur != nil && isTerminalStatus(cur.Status) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	cur := exec.Current()
	if cur == nil {
		t.Fatal("no job snapshot")
	}
	if cur.Status != StatusFailed {
		t.Fatalf("a downgrade install must fail, got status=%q error=%q", cur.Status, cur.Error)
	}
	if !strings.Contains(cur.Error, "降级") {
		t.Fatalf("the failure must name the downgrade reason, got %q", cur.Error)
	}
	if sha256Hex(binPath) == sum {
		t.Fatal("the binary must not be replaced by a downgrade artifact")
	}
}
