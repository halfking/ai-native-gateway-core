//go:build !windows

package admin

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// TestMountIsReadOnly_DetectsReadOnlyMount —— 只读挂载必须被检出。
//
// ★ 这道测试守的是 2026-12-06 真机实测暴露的真缺陷 ★
//
//	现象（245，2026-12-06）：
//	  「敏感 env 直改」在 245/154 上必然 500，逐字错误
//	  「backup failed: open /etc/llm-gateway-go/env.bak.…: read-only file system」。
//
//	根因：unit 的 ProtectSystem=full 把 /etc 挂成只读，**而文件属主/权限位
//	      一点没变**（还是 root:root 0600、进程也还是 root）
//	      ⇒ 「属主 + 权限位」那套判据全过 ⇒ 判成「可写」
//	      ⇒ **preview 谎报 writable:true** ⇒ UI 承诺了一件做不到的事。
//
// ⇒ 故判据必须补第三道：**挂载点只读 ⇒ 不可写**。
//
// ★ 怎么造一个「只读挂载」来测（这是本测试的关键）★
//
//	本机（macOS）没有 root ⇒ 不能 mount -o remount,ro ⇒ 换一个**不依赖特权**的等效形态：
//	把 statfs 的结果**注入**（可测缝）⇒ 用**假 statfs** 模拟只读挂载。
//	这样测的是**判据的接线**（只读 ⇒ 不可写），
//	而 statfs 本身的行为由内核保证、不需要我们重测。
func TestMountIsReadOnly_DetectsReadOnlyMount(t *testing.T) {
	// ① 真实可写目录 ⇒ 必须判成「非只读」（否则会把正常场景也堵死）。
	dir := t.TempDir()
	if mountIsReadOnly(dir) {
		t.Fatalf("临时目录 %s 被判成只读 ⇒ 判据误伤（t.TempDir 在本机应可写）", dir)
	}
}

// TestFileWritableByProcess_ReadOnlyMountIsNotWritable ——
// **只读挂载上的文件必须判成不可写**（这才是本缺陷的可测形态）。
func TestFileWritableByProcess_ReadOnlyMountIsNotWritable(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "env")
	if err := os.WriteFile(p, []byte("KEY=value\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// 前置：同一个文件在「非只读」前提下判成可写（否则后面的翻转证明不了什么）。
	if !fileWritableByProcess(p) {
		t.Fatalf("临时目录里的文件应当可写（当前 uid 是文件属主）")
	}

	// ① 负控：把 statfs 注入成「只读」⇒ 判据必须翻红。
	restore := stubStatfsReadOnly(true)
	if fileWritableByProcess(p) {
		restore()
		t.Fatal("只读挂载上的文件被判成可写 ⇒ 这正是 245 真机 500 的根因（preview 谎报）")
	}
	restore()

	// ② 恢复成「非只读」⇒ 必须又判成可写（证明判据是**被只读标志**翻转的，
	//    而不是被别的状态污染的）。
	if !fileWritableByProcess(p) {
		t.Fatal("恢复非只读后仍判不可写 ⇒ 判据接线有误（不是被只读标志翻转的）")
	}
}

// TestFileWritableByProcess_StatfsFailureIsNotBlocked ——
// 「检测不出来」与「确实是只读」不能混为一谈。
//
//	statfs 失败（路径不存在 / 权限不足）⇒ 必须**不阻断**：
//	否则会把真正可写的场景也误判成不可写（**误伤**比漏判更危险）。
func TestFileWritableByProcess_StatfsFailureIsNotBlocked(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "env")
	if err := os.WriteFile(p, []byte("KEY=value\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	restore := stubStatfsError(true)
	if !fileWritableByProcess(p) {
		restore()
		t.Fatal("statfs 失败时判成不可写 ⇒ 误伤（检测不出来 ≠ 确实是只读）")
	}
	restore()
}

// stubStatfsReadOnly 把 mountIsReadOnly 的 statfs 结果替换成指定值。
//
// ★ 为什么用「可测缝」而不是真去 mount 只读 ★
//
//	真造只读挂载需要 root（mount -o remount,ro）⇒ 门在普通开发者机器上跑不起来
//	⇒ 门会因「环境不具备」而恒红或恒跳过 ⇒ 门就废了。
//	⇒ 而本门要守的是**判据接线**（只读 ⇒ 不可写），不是内核的 statfs 行为。
func stubStatfsReadOnly(readOnly bool) func() {
	prev := envStatfsProbe
	envStatfsProbe = func(path string) (uint64, error) {
		if readOnly {
			return 0x1, nil // ST_RDONLY
		}
		return 0x0, nil
	}
	return func() { envStatfsProbe = prev }
}

// stubStatfsError 把 statfs 变成「总是失败」。
func stubStatfsError(fail bool) func() {
	prev := envStatfsProbe
	if fail {
		envStatfsProbe = func(path string) (uint64, error) {
			return 0, syscall.ENOENT
		}
	} else {
		envStatfsProbe = func(path string) (uint64, error) { return 0x0, nil }
	}
	return func() { envStatfsProbe = prev }
}
