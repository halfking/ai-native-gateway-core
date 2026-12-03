//go:build windows

package admin

import (
	"golang.org/x/sys/windows"
)

// getDiskSpace returns disk usage for path via Win32 GetDiskFreeSpaceExW
// (exposed by x/sys as GetDiskFreeSpaceEx). Mirrors the POSIX
// implementation's semantics: total / free-to-caller / used derived from
// them; zero-value result when the call fails.
func getDiskSpace(path string) DiskSpaceInfo {
	var freeBytes, totalBytes, availFreeBytes uint64
	err := windows.GetDiskFreeSpaceEx(
		windows.StringToUTF16Ptr(path),
		&freeBytes,      // free to the calling user
		&totalBytes,     // total volume size
		&availFreeBytes, // free including admin quota (unused)
	)
	if err != nil {
		return DiskSpaceInfo{}
	}

	total := totalBytes
	available := freeBytes
	used := total - available
	if total == 0 {
		return DiskSpaceInfo{Total: 0, Used: 0, Available: freeBytes, UsedPercent: 0}
	}
	usedPercent := float64(used) / float64(total) * 100

	return DiskSpaceInfo{
		Total:       total,
		Used:        used,
		Available:   available,
		UsedPercent: usedPercent,
	}
}
