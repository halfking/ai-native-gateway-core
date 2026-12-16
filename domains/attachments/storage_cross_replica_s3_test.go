//go:build storage_s3

package attachments

// storage_cross_replica_s3_test.go —— P0-2 的**正控**：
// 切到对象存储（S3 / MinIO）后**跨副本可见**（2026-12-17，本地实证）。
//
// # 为什么需要这条
//
// 多副本形态下 local 后端**跨副本不可见**（见 `storage_cross_replica_local_test.go`）。
// P0-2 的做法是把附件切到对象存储（`LLM_GATEWAY_STORAGE_TYPE=s3|minio|oss`），
// 让**所有副本指向同一个 bucket**。这条测试钉的就是「切过去之后，A 写的对象 B 读得到」。
//
// # 判据（正负两侧，缺一不可）
//
//	正控：两个**独立构造**的后端实例（= 两个副本进程各自构造自己的 client），
//	      只共享同一个 endpoint+bucket ⇒ A 写、B 读**必须成功**。
//	负控：第三个实例指向**另一个 endpoint**（另一个 bucket）⇒ **必须读不到**。
//	      ★ 没有这一侧，「正控通过」可能只是因为进程内全局状态/缓存，判据会假绿。
//
// # ★ 为什么必须带 `storage_s3` 标签
//
// S3 后端实现本身在 `//go:build storage_s3` 后（不带 tag 时是 stub，
// `storage_backend_s3_stub.go`）；部署脚本默认带 `storage_s3,storage_oss` 构建
// （`scripts/deploy-seamless.sh:1290`），而**默认 `go test` 与部署测试闸门都不带 tag**
// ⇒ 这条测试在默认门禁里**不会跑**。这是已知缺口，登记在此（不代改闸门口径）。

import (
	"context"
	"testing"
)

func TestS3BackendIsVisibleAcrossReplicas(t *testing.T) {
	fixture, replicaA := newS3Fixture(t)

	// 副本 B：**独立构造**，只共享 endpoint + bucket（= 共享对象存储）。
	replicaB, err := NewS3StorageBackend(&S3Config{
		Region:          "us-east-1",
		BucketName:      "test-bucket",
		AccessKeyID:     "fake",
		SecretAccessKey: "fake",
		Endpoint:        fixture.server.URL,
		UsePathStyle:    true,
	})
	if err != nil {
		t.Fatalf("构造副本 B: %v", err)
	}

	// 负控用的第三个实例：**另一个 endpoint**（另一个 bucket）。
	otherFixture, _ := newS3Fixture(t)
	replicaC, err := NewS3StorageBackend(&S3Config{
		Region:          "us-east-1",
		BucketName:      "test-bucket",
		AccessKeyID:     "fake",
		SecretAccessKey: "fake",
		Endpoint:        otherFixture.server.URL,
		UsePathStyle:    true,
	})
	if err != nil {
		t.Fatalf("构造对照副本 C: %v", err)
	}

	ctx := context.Background()
	key := "2026/12/17/cross-replica.bin"
	payload := []byte("written by replica A")

	if err := replicaA.Save(ctx, key, payload); err != nil {
		t.Fatalf("副本 A 写入: %v", err)
	}

	// ── 正控：共享同一 bucket 的副本 B 必须读得到 ──────────────────────
	got, err := replicaB.Get(ctx, key)
	if err != nil {
		t.Fatalf("★ 副本 B 读不到副本 A 写的对象 —— 切到对象存储后跨副本仍不可见：%v", err)
	}
	if string(got) != string(payload) {
		t.Errorf("副本 B 读到 %q，期望 %q", got, payload)
	}

	// ── 负控：指向另一个 endpoint 的副本 C 必须读不到 ───────────────────
	// ★ 这一侧保证正控不是被进程内全局状态/缓存骗绿的。
	if got, err := replicaC.Get(ctx, key); err == nil {
		t.Fatalf("★ 对照副本 C（另一个 endpoint）竟然读到了（got=%q）—— "+
			"可见性不是来自共享 bucket，而是来自进程内状态 ⇒ 正控是假绿", got)
	}
}
