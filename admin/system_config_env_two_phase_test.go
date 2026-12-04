package admin

import (
	"os"
	"strings"
	"testing"
)

// ★ 2026-12-05（12h 修订审计轮 · P2-2）：多文件落笔的**两段式**语义。
//
// 旧形态：逐个文件「写一个、落一个」⇒ 第一个文件已改、第二个失败
// ⇒ 响应 500、**状态半改**（运维看到的与实际生效的不一致）。
// 现在：第一段把全部目标文件的内容写到各自的同目录临时文件（失败 ⇒ 零落地）；
// 第二段才逐个 rename；中途失败 ⇒ 用落笔前的备份逐个回退。

// TestApplyEnvWrites_AllOrNothing —— 多文件落笔的**全有或全无**语义。
//
// ★ 这就是 P2-2「状态半改」的最小复现与守卫：
//
//	旧形态逐个文件「写一个、落一个」⇒ 第二个失败 ⇒ 第一个已改 ⇒ 半改。
//	现在两段式 ⇒ 第二个失败 ⇒ **第一个原样不动**。
func TestApplyEnvWrites_AllOrNothing(t *testing.T) {
	orig := "LLM_GATEWAY_ADMIN_PASSWORD=old-secret\n"
	good := writeTempEnvFile(t, "good.env", orig)
	// 第二个目标：路径是个目录 ⇒ 预备失败。
	bad := t.TempDir()

	if _, err := applyEnvWrites([]string{good, bad}, "LLM_GATEWAY_ADMIN_PASSWORD", "new-secret"); err == nil {
		t.Fatal("★ 第二个目标不可写时本该失败，却成功了")
	}
	raw, rErr := os.ReadFile(good)
	if rErr != nil {
		t.Fatalf("read back: %v", rErr)
	}
	if string(raw) != orig {
		t.Fatalf("★ 半改：失败后先前目标文件被改了：\n%s", string(raw))
	}
}

// TestApplyEnvWrites_AllSucceed —— 全部成功时每个文件都落到位。
func TestApplyEnvWrites_AllSucceed(t *testing.T) {
	a := writeTempEnvFile(t, "a.env", "LLM_GATEWAY_ADMIN_PASSWORD=old-a\n")
	b := writeTempEnvFile(t, "b.env", "LLM_GATEWAY_ADMIN_PASSWORD=old-b\n")

	preps, err := applyEnvWrites([]string{a, b}, "LLM_GATEWAY_ADMIN_PASSWORD", "new-secret")
	if err != nil {
		t.Fatalf("applyEnvWrites: %v", err)
	}
	if len(preps) != 2 {
		t.Fatalf("preps = %d, want 2", len(preps))
	}
	for _, p := range []string{a, b} {
		raw, rErr := os.ReadFile(p)
		if rErr != nil {
			t.Fatalf("read back %s: %v", p, rErr)
		}
		if !strings.Contains(string(raw), "new-secret") {
			t.Fatalf("★ %s 没写进去：\n%s", p, string(raw))
		}
	}
}

// TestPrepareEnvValueWrite_DoesNotTouchTarget —— 「预备」段不得改目标文件。
func TestPrepareEnvValueWrite_DoesNotTouchTarget(t *testing.T) {
	orig := "LLM_GATEWAY_ADMIN_PASSWORD=old-secret\n"
	p := writeTempEnvFile(t, "gateway.env", orig)

	prep, err := prepareEnvValueWrite(p, "LLM_GATEWAY_ADMIN_PASSWORD", "new-secret")
	if err != nil {
		t.Fatalf("prepareEnvValueWrite: %v", err)
	}
	defer os.Remove(prep.tmpName)

	raw, rErr := os.ReadFile(p)
	if rErr != nil {
		t.Fatalf("read back: %v", rErr)
	}
	if string(raw) != orig {
		t.Fatalf("★ 预备段就改了目标文件：\n%s", string(raw))
	}
	if prep.tmpName == "" {
		t.Fatal("预备段应当产出临时文件")
	}
	if prep.backup == "" || !fileExists(prep.backup) {
		t.Fatalf("备份文件缺失（backup=%q）", prep.backup)
	}
}

// TestPrepareEnvValueWrite_FailureLeavesEarlierTargetsUntouched ——
// 多文件里【后一个】预备失败 ⇒ 【前一个】目标文件一个字节都不能变。
// 这正是旧形态「状态半改」的最小复现。
func TestPrepareEnvValueWrite_FailureLeavesEarlierTargetsUntouched(t *testing.T) {
	orig := "LLM_GATEWAY_ADMIN_PASSWORD=old-secret\n"
	good := writeTempEnvFile(t, "good.env", orig)

	prep, err := prepareEnvValueWrite(good, "LLM_GATEWAY_ADMIN_PASSWORD", "new-secret")
	if err != nil {
		t.Fatalf("prepareEnvValueWrite(good): %v", err)
	}
	defer os.Remove(prep.tmpName)

	// 第二个目标：路径是个目录 ⇒ Stat 成功但 ReadFile 失败 ⇒ 预备失败。
	bad := t.TempDir()
	if _, sErr := prepareEnvValueWrite(bad, "LLM_GATEWAY_ADMIN_PASSWORD", "new-secret"); sErr == nil {
		t.Fatal("★ 对一个目录做预备本该失败，却成功了")
	}

	// ★ 关键断言：前一个文件仍然是原样（没有半改）。
	raw, rErr := os.ReadFile(good)
	if rErr != nil {
		t.Fatalf("read back: %v", rErr)
	}
	if string(raw) != orig {
		t.Fatalf("★ 预备失败后，先前目标文件被改了（半改）：\n%s", string(raw))
	}
}

// TestRollbackEnvValueWrite_RestoresOriginal —— 回退必须把文件还原成落笔前的内容。
func TestRollbackEnvValueWrite_RestoresOriginal(t *testing.T) {
	orig := "LLM_GATEWAY_ADMIN_PASSWORD=old-secret\n"
	p := writeTempEnvFile(t, "gateway.env", orig)

	prep, err := prepareEnvValueWrite(p, "LLM_GATEWAY_ADMIN_PASSWORD", "new-secret")
	if err != nil {
		t.Fatalf("prepareEnvValueWrite: %v", err)
	}
	if cErr := commitEnvValueWrite(&prep); cErr != nil {
		t.Fatalf("commitEnvValueWrite: %v", cErr)
	}
	raw, _ := os.ReadFile(p)
	if !strings.Contains(string(raw), "new-secret") {
		t.Fatalf("★ 提交后没写进去：\n%s", string(raw))
	}

	if rErr := rollbackEnvValueWrite(&prep); rErr != nil {
		t.Fatalf("rollbackEnvValueWrite: %v", rErr)
	}
	raw2, r2Err := os.ReadFile(p)
	if r2Err != nil {
		t.Fatalf("read back: %v", r2Err)
	}
	if string(raw2) != orig {
		t.Fatalf("★ 回退后内容与落笔前不一致：\n%s", string(raw2))
	}
}
