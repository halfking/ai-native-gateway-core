package attachments

// storage_cross_replica_local_test.go —— P0-2 的**负控**：
// local 后端在多副本形态下**跨副本不可见**（2026-12-17，本地实证）。
//
// # 为什么需要这条
//
// 多副本（traffic-only 副节点）形态下，每个副本有**自己独立的数据卷**
// （`scripts/deploy-seamless-docker.sh` 给副节点派生的 `data-s` / `logs-s`）。
// 附件若走 local 后端 ⇒ 副本 A 写入的文件落在 A 的卷上 ⇒ 副本 B **读不到**
// ⇒ 同一附件在两个副本上表现不一致（这正是 P0-2 要解决的问题）。
//
// # 这条测试钉的是什么
//
// 它**不测** local 后端本身对不对（那是别的测试的事），它钉的是
// 「**local 后端不具备跨副本可见性**」这个**前提**：只要这条成立，
// 「多副本必须切对象存储」就是有实证支撑的结论，而不是推演。
//
// ★ 判据必须是**行为**的：真起两个后端实例（两个不同 baseDir = 两个副本的卷），
//
//	A 写、B 读 ⇒ **必须读不到**。若哪天读到了，说明这条前提被推翻（例如有人
//	给 local 后端加了共享层），本门立刻红，结论需要重新审视。
//
// ★ 与 `storage_cross_replica_s3_test.go`（`//go:build storage_s3`）配对：
//
//	那条证明「切到对象存储后跨副本可见」，这条证明「不切就不可见」。

import (
	"context"
	"testing"
)

func TestLocalBackendIsNotVisibleAcrossReplicas(t *testing.T) {
	// 两个副本各有一个独立卷（副节点派生的是独立卷，不是共享卷）。
	dirA := t.TempDir()
	dirB := t.TempDir()

	replicaA, err := NewLocalStorageBackend(dirA)
	if err != nil {
		t.Fatalf("构造副本 A: %v", err)
	}
	replicaB, err := NewLocalStorageBackend(dirB)
	if err != nil {
		t.Fatalf("构造副本 B: %v", err)
	}

	ctx := context.Background()
	key := "2026/12/17/cross-replica.bin"
	payload := []byte("written by replica A")

	if err := replicaA.Save(ctx, key, payload); err != nil {
		t.Fatalf("副本 A 写入: %v", err)
	}

	// ★ 正向自证：A 自己必须读得到（否则下面「B 读不到」可能只是因为压根没写进去）。
	if got, err := replicaA.Get(ctx, key); err != nil || string(got) != string(payload) {
		t.Fatalf("副本 A 读回自己写的对象失败（err=%v, got=%q）—— 判据前提不成立", err, got)
	}

	// ★ 判据：B 必须读不到。
	if got, err := replicaB.Get(ctx, key); err == nil {
		t.Fatalf("★ 副本 B 读到了副本 A 写的对象（got=%q）—— "+
			"local 后端竟然跨卷可见 ⇒ 「多副本必须切对象存储」这条前提被推翻，"+
			"请重新审视 P0-2 的必要性（并同步 storage_cross_replica_s3_test.go）", got)
	}
}
