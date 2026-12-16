package bg

// partition_manager_ensure_lock_gate_test.go —— 建分区跨实例互斥的门
// （2026-12-16 P0-3）。
//
// ★ 这道门钉的是**多副本形态**下的正确性：两个副本**同时**启动时，
//   ensure_xxx_partition() 家族会在同一批父表上抢 ACCESS EXCLUSIVE 锁
//   ⇒ 锁等待被放大、并抬高 statement_timeout 的风险
//   ⇒ ⇒ 必须有跨实例互斥，且抢不到的那一方**跳过**（而不是阻塞）。
//
// ★ 门有三条腿，缺一条就可能被"看起来对"的实现骗过：
//   ① **键的确定性**：两台实例必须算出同一个键（否则互斥形同虚设），
//      且与 promote / analyze 的键空间**分离**（否则三个作业互相饿死）。
//   ② **行为**：抢不到锁的一方**不得**执行建分区调用（接线门）。
//   ③ **非阻塞**：必须用 try 锁（阻塞锁会把输家一路等到超时）。

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/pashagolub/pgxmock/v4"
)

// ── 腿 1：键的确定性与命名空间分离 ───────────────────────────────────

func TestEnsurePartitionLockKeyIsStableAndDistinct(t *testing.T) {
	want := ensurePartitionLockKey("request_wal")
	if got := ensurePartitionLockKey("request_wal"); got != want {
		t.Fatalf("ensurePartitionLockKey 不稳定：%d → %d", want, got)
	}
	// 与 promote / analyze 的键空间必须分离：三个是独立作业，
	// 共用键会让一个作业的锁把另一个作业饿死。
	if ensurePartitionLockKey("request_wal") == promoteLockKey("request_wal") {
		t.Fatal("ensurePartitionLockKey 与 promoteLockKey 撞键了 —— 两个独立作业会互相跳过")
	}
	if ensurePartitionLockKey("request_wal") == analyzeLockKey() {
		t.Fatal("ensurePartitionLockKey 与 analyzeLockKey 撞键了 —— 两个独立作业会互相跳过")
	}
	// 不同 label 必须不同键（否则建一张表的锁会把另一张表的建分区挡掉）。
	if ensurePartitionLockKey("request_wal") == ensurePartitionLockKey("usage_ledger") {
		t.Fatal("ensurePartitionLockKey 对不同 label 撞键了")
	}
}

// ── 腿 2（行为）：抢不到锁 ⇒ 不得调用建分区函数 ──────────────────────
//
// ★ 这是最关键的一条：**只测键算得对，测不到「到底有没有去抢锁」**。
//
//	若有人只提交 ensurePartitionLockKey 而忘了在调用点抢锁，
//	腿 1 仍全绿，而生产行为一点没变。
func TestEnsureOnePartition_SkipsWhenLockHeldByPeer(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.New: %v", err)
	}
	defer mock.Close()

	// 对端持锁 ⇒ try 锁返回 false。
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT pg_try_advisory_xact_lock\(\$1\)`).
		WithArgs(ensurePartitionLockKey("request_wal")).
		WillReturnRows(pgxmock.NewRows([]string{"pg_try_advisory_xact_lock"}).AddRow(false))
	mock.ExpectRollback()

	// ★关键：**不**给 ensure 函数注册任何 expectation ⇒ 若代码仍然调用它，
	//   pgxmock 会因「未预期的调用」而报错 ⇒ 于是「没调用」被钉住。
	//
	//   （pgxmock 的语义是「注册了就期望被调用」，所以「不应被调用」只能
	//     用**不注册**来断言，不能反过来注册再查 unmet。）
	pm := &PartitionManager{db: mock}
	pm.ensureOnePartition(context.Background(),
		archiveSpec{fnName: "ensure_request_wal_partition", label: "request_wal"},
		"$1", "2026-01-01", "month", "2026-01")

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("★ 抢不到锁时不应调用建分区函数（★ 若这里报「未预期的调用」⇒ 说明建分区被无条件执行了）：%v", err)
	}
}

// ── 腿 2b（行为）：拿到锁 ⇒ 必须调用建分区函数并提交 ──────────────────
func TestEnsureOnePartition_RunsWhenLockAcquired(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.New: %v", err)
	}
	defer mock.Close()

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT pg_try_advisory_xact_lock\(\$1\)`).
		WithArgs(ensurePartitionLockKey("request_wal")).
		WillReturnRows(pgxmock.NewRows([]string{"pg_try_advisory_xact_lock"}).AddRow(true))
	mock.ExpectExec(`SELECT ensure_request_wal_partition\(\$1\)`).
		WithArgs("2026-01-01").
		WillReturnResult(pgxmock.NewResult("SELECT", 0))
	mock.ExpectCommit()

	pm := &PartitionManager{db: mock}
	pm.ensureOnePartition(context.Background(),
		archiveSpec{fnName: "ensure_request_wal_partition", label: "request_wal"},
		"$1", "2026-01-01", "month", "2026-01")

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("★ 拿到锁时必须调用建分区函数并提交：%v", err)
	}
}

// ── 腿 3（接线）：必须用 try 锁，且必须处理 !locked 分支 ─────────────
func TestEnsurePartitionPathUsesTryLock(t *testing.T) {
	src, err := os.ReadFile("partition_manager.go")
	if err != nil {
		t.Fatalf("read partition_manager.go: %v", err)
	}
	s := string(src)

	start := strings.Index(s, "func (pm *PartitionManager) ensureOnePartition(")
	if start < 0 {
		t.Fatal("未找到 ensureOnePartition —— 建分区路径没有互斥包装")
	}
	end := strings.Index(s[start:], "\nfunc ")
	if end < 0 {
		end = len(s) - start
	}
	body := s[start : start+end]

	if !strings.Contains(body, "pg_try_advisory_xact_lock") {
		t.Error("ensureOnePartition 内没有 pg_try_advisory_xact_lock —— " +
			"必须用 try 锁：阻塞锁会让输家一路等到 statement_timeout")
	}
	if !strings.Contains(body, "ensurePartitionLockKey(s.label)") {
		t.Error("ensureOnePartition 内没有调用 ensurePartitionLockKey —— 取到的锁不是本表族的锁")
	}
	if !strings.Contains(body, "else if !gotLock") {
		t.Error("未处理「抢不到锁」分支 —— 抢不到锁时若仍继续建分区，互斥等于没有")
	}
	// 取锁必须在真正调用 ensure 函数之前。
	// ★ 用**最后一次**出现的调用点：ensureOnePartition 里有一个「Begin 失败
	//   ⇒ 退回无锁路径」的 fallback，它在函数体**前面**也会出现一次调用点 ⇒
	//   用 strings.LastIndex 才能定位到「持锁路径」上那一次。
	lockAt := strings.Index(body, "pg_try_advisory_xact_lock")
	callAt := strings.LastIndex(body, "\"SELECT \"+s.fnName")
	if !(lockAt >= 0 && callAt > lockAt) {
		t.Errorf("语句顺序不对：取锁@%d 调用建分区@%d，应为 取锁 → 调用", lockAt, callAt)
	}
}

// ── 腿 4：ensureNextMonthPartitions 必须走带锁的那条路 ──────────────
func TestEnsureNextMonthPartitionsGoesThroughLockedPath(t *testing.T) {
	src, err := os.ReadFile("partition_manager.go")
	if err != nil {
		t.Fatalf("read partition_manager.go: %v", err)
	}
	s := string(src)

	start := strings.Index(s, "func (pm *PartitionManager) ensureNextMonthPartitions(")
	if start < 0 {
		t.Fatal("未找到 ensureNextMonthPartitions")
	}
	end := strings.Index(s[start:], "\nfunc ")
	if end < 0 {
		end = len(s) - start
	}
	body := s[start : start+end]

	if !strings.Contains(body, "pm.ensureOnePartition(") {
		t.Error("ensureNextMonthPartitions 内没有走 ensureOnePartition —— " +
			"建分区调用绕过了互斥包装（多副本下会同时抢 ACCESS EXCLUSIVE 锁）")
	}
	// ★ 反向断言：旧的裸 Exec 调用必须已经不在这个函数里。
	if strings.Contains(body, "pm.db.Exec(timeoutCtx,") {
		t.Error("ensureNextMonthPartitions 内仍有裸 pm.db.Exec 调用 —— " +
			"建分区必须经由 ensureOnePartition（带互斥锁）")
	}
}

// ── 腿 5：归档路径也要有跨实例互斥（★ 与 ensure 同族问题）────────────
//
// ★ 为什么归档也需要：archive_xxx() 在 PG 侧做「迁数据 → 删分区」⇒ 内部取
//
//	父表/分区的 ACCESS EXCLUSIVE 锁 ⇒ 两个副本**同时**跑到同一族归档时，
//	一个在迁、另一个在等（或两人都认为该自己做）。
//
// ★ 键空间必须与 ensure 分离：四个作业（promote/analyze/ensure/archive）
//
//	各占一个前缀 ⇒ 共用键会让一个作业的锁把另一个作业饿死。
func TestArchivePartitionLockKeyIsDistinctFromEnsureAndPromote(t *testing.T) {
	if archivePartitionLockKey("credential_model_index") == ensurePartitionLockKey("credential_model_index") {
		t.Fatal("archivePartitionLockKey 与 ensurePartitionLockKey 撞键了 —— 两个独立作业会互相跳过")
	}
	if archivePartitionLockKey("credential_model_index") == promoteLockKey("credential_model_index") {
		t.Fatal("archivePartitionLockKey 与 promoteLockKey 撞键了")
	}
	if archivePartitionLockKey("a") == archivePartitionLockKey("b") {
		t.Fatal("archivePartitionLockKey 对不同 label 撞键了")
	}
}

// ── 腿 6（行为）：归档抢不到锁 ⇒ 不得调用归档函数 ────────────────────
func TestRunArchive_SkipsWhenLockHeldByPeer(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	defer mock.Close()

	// 对端持锁 ⇒ try 锁返回 false。
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT pg_try_advisory_xact_lock\(\$1\)`).
		WithArgs(archivePartitionLockKey("credential_model_index")).
		WillReturnRows(pgxmock.NewRows([]string{"pg_try_advisory_xact_lock"}).AddRow(false))
	mock.ExpectRollback()

	// ★关键：**不**给 archive 函数注册任何 expectation ⇒ 若代码仍然调用它，
	//   pgxmock 会因「未预期的调用」而报错 ⇒ 于是「没调用」被钉住。
	pm := &PartitionManager{db: mock}
	pm.runArchive(context.Background(),
		archiveSpec{fnName: "archive_credential_model_index", label: "credential_model_index"},
		time.Now())

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("★ 抢不到锁时不应调用归档函数（★ 若报「未预期的调用」⇒ 说明归档被无条件执行了）：%v", err)
	}
}

// ── 腿 6b（★ 关键：锁必须**覆盖真正的归档调用** ★）────────────────────
//
// ★ 这条门钉的是 advisor 指出的那个真实缺陷：
//
//	若在调用归档函数**之前**就 commit 释放了锁 ⇒ 两个副本仍然可能
//	**先后**（相隔一秒）各跑一次同一族归档 ⇒ 互斥形同虚设。
//
// ⇒ 正确形态：**同一个事务**里 取锁 → 执行归档 → commit。
//
//	⇒ 断言：取锁之后的那一次 Commit **必须晚于**归档函数的调用。
func TestRunArchive_HoldsLockAcrossTheArchiveCall(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	defer mock.Close()

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT pg_try_advisory_xact_lock\(\$1\)`).
		WithArgs(archivePartitionLockKey("credential_model_index")).
		WillReturnRows(pgxmock.NewRows([]string{"pg_try_advisory_xact_lock"}).AddRow(true))
	// ★ 归档函数在**持锁的事务**里执行。
	mock.ExpectQuery(`SELECT \* FROM archive_credential_model_index`).
		WillReturnRows(pgxmock.NewRows([]string{"status", "rows_migrated", "partition_dropped"}).
			AddRow("success", int64(3), false)).
		WithArgs(pgxmock.AnyArg())
	// ★事务在归档**之后**才提交 ⇒ 锁覆盖了整个归档过程。
	mock.ExpectCommit()

	pm := &PartitionManager{db: mock}
	pm.runArchive(context.Background(),
		archiveSpec{fnName: "archive_credential_model_index", label: "credential_model_index"},
		time.Now())

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("★ 归档必须在持锁的事务里执行、且事务在归档之后才提交：%v", err)
	}
}

// ── 腿 7（接线）：归档路径必须走带锁的那条路 ─────────────────────────
func TestArchivePathTakesTheLock(t *testing.T) {
	src, err := os.ReadFile("partition_manager.go")
	if err != nil {
		t.Fatalf("read partition_manager.go: %v", err)
	}
	s := string(src)

	start := strings.Index(s, "func (pm *PartitionManager) runArchive(")
	if start < 0 {
		t.Fatal("未找到 runArchive")
	}
	end := strings.Index(s[start:], "\nfunc ")
	if end < 0 {
		end = len(s) - start
	}
	body := s[start : start+end]

	if !strings.Contains(body, "pg_try_advisory_xact_lock") {
		t.Error("runArchive 内没有取归档锁 —— 多副本下两台会同时归档同一族")
	}
	// 抢不到锁必须跳过，不能继续跑归档调用。
	if !strings.Contains(body, "another instance holds the archive lock") {
		t.Error("缺少「因对端持锁而跳过归档」的显式日志")
	}
	// ★ 归档必须在**持锁的事务**里执行（锁覆盖工作本身）。
	if !strings.Contains(body, "execArchiveInTx(") {
		t.Error("runArchive 没有在持锁的事务里执行归档 —— " +
			"若在调用前就提交释放锁 ⇒ 两个副本仍可能先后各跑一次 ⇒ 互斥形同虚设")
	}
	// ★ 取锁必须在归档调用之前、commit 必须在归档调用之后。
	lockAt := strings.Index(body, "pg_try_advisory_xact_lock")
	callAt := strings.Index(body, "execArchiveInTx(")
	commitAt := strings.LastIndex(body, "tx.Commit(")
	if !(lockAt >= 0 && callAt > lockAt && commitAt > callAt) {
		t.Errorf("语句顺序不对：取锁@%d 执行归档@%d 提交@%d，应为 取锁 → 归档 → 提交",
			lockAt, callAt, commitAt)
	}
}
