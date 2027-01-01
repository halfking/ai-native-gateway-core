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
