//go:build windows

package admin

import (
	"testing"
)

// TestGetDiskSpaceWindowsPositive: positive control — a real existing path
// must return a nonzero total size and a used-percent within (0,100].
func TestGetDiskSpaceWindowsPositive(t *testing.T) {
	info := getDiskSpace(`C:\`)
	if info.Total == 0 {
		t.Fatalf("getDiskSpace(`C:\\`) returned zero Total: %+v", info)
	}
	if info.UsedPercent <= 0 || info.UsedPercent > 100 {
		t.Fatalf("UsedPercent out of range (0,100]: %v (info=%+v)", info.UsedPercent, info)
	}
	if info.Available > info.Total {
		t.Fatalf("Available %d exceeds Total %d", info.Available, info.Total)
	}
}

// TestGetDiskSpaceWindowsNegative: negative control — a nonexistent path
// must hit the error branch and return the zero-value struct (same
// semantics as the POSIX implementation's error path).
func TestGetDiskSpaceWindowsNegative(t *testing.T) {
	info := getDiskSpace(`\\.\nonexistent-volume-probe-8f3a\path`)
	if info != (DiskSpaceInfo{}) {
		t.Fatalf("nonexistent path should return zero-value DiskSpaceInfo, got %+v", info)
	}
}
