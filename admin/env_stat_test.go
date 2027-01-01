package admin

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestEnvFileOwnerUIDGID(t *testing.T) {
	if got := envFileOwnerUID(nil); got != -1 {
		t.Fatalf("nil FileInfo UID = %d, want -1", got)
	}
	if got := envFileOwnerGID(nil); got != -1 {
		t.Fatalf("nil FileInfo GID = %d, want -1", got)
	}

	p := filepath.Join(t.TempDir(), "probe.env")
	if err := os.WriteFile(p, []byte("K=V\n"), 0o600); err != nil {
		t.Fatalf("write temp file: %v", err)
	}
	st, err := os.Stat(p)
	if err != nil {
		t.Fatalf("stat temp file: %v", err)
	}
	uid := envFileOwnerUID(st)
	gid := envFileOwnerGID(st)
	if runtime.GOOS == "windows" {
		if uid != -1 || gid != -1 {
			t.Fatalf("windows uid/gid = %d/%d, want -1/-1", uid, gid)
		}
		return
	}
	if uid != os.Geteuid() {
		t.Fatalf("unix UID = %d, want %d", uid, os.Geteuid())
	}
	if gid < 0 {
		t.Fatalf("unix GID = %d, want >= 0", gid)
	}
}

// ★ 2027-01-02 审计 F-05：Windows 上 os.Geteuid() 与 envFileOwnerUID 都返回
// -1 ⇒ 旧写法把 "-1 == -1" 当成"同属主" ⇒ 属主判定恒真、权限位检查被跳过。
// 无 UID 语义的平台必须判为"非属主"，让权限位检查真正生效。
func TestEnvFileOwnedByProcess(t *testing.T) {
	p := filepath.Join(t.TempDir(), "owned.env")
	if err := os.WriteFile(p, []byte("K=V\n"), 0o600); err != nil {
		t.Fatalf("write temp file: %v", err)
	}
	st, err := os.Stat(p)
	if err != nil {
		t.Fatalf("stat temp file: %v", err)
	}
	if got := envFileOwnedByProcess(nil); got {
		t.Fatal("nil FileInfo must not be reported as owned")
	}
	if runtime.GOOS == "windows" {
		if envFileOwnedByProcess(st) {
			t.Fatal("windows has no POSIX UID semantics ⇒ must not be reported as owned")
		}
		return
	}
	if !envFileOwnedByProcess(st) {
		t.Fatal("a file created by this process must be reported as owned on unix")
	}
}

// ★ 2027-01-02 审计 F-05：F-05 的缺陷形态只在 Windows 显形（Unix 的 uid
// 恒 ≥ 0），★ 若把判定写死在平台文件里 ⇒ 回归门在 macOS/Linux 上恒绿、
//
//	等于没有牙 ★ ⇒ ★ 这里用平台无关的内核做"形态级"断言 ★
//	（Windows 形态：属主 -1 ＋ 进程 -1 ⇒ 必须判为非属主）。
func TestEnvFileOwnedByUIDWindowsForm(t *testing.T) {
	if envFileOwnedByUID(-1, -1) {
		t.Fatal("no-UID platform (-1/-1) must be reported as NOT owned")
	}
	if envFileOwnedByUID(-1, 1000) {
		t.Fatal("unknown owner UID must be reported as NOT owned")
	}
	if envFileOwnedByUID(1000, -1) {
		t.Fatal("unknown process UID must be reported as NOT owned")
	}
	if !envFileOwnedByUID(1000, 1000) {
		t.Fatal("same uid must be reported as owned")
	}
	if envFileOwnedByUID(1000, 1001) {
		t.Fatal("different uid must be reported as NOT owned")
	}
}
