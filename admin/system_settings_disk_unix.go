//go:build !windows

package admin

import "syscall"

// getDiskSpace returns disk usage for path via POSIX statfs.
// Semantics preserved verbatim from the pre-split implementation.
func getDiskSpace(path string) DiskSpaceInfo {
	var stat syscall.Statfs_t
	err := syscall.Statfs(path, &stat)
	if err != nil {
		return DiskSpaceInfo{}
	}

	total := stat.Blocks * uint64(stat.Bsize)
	available := stat.Bavail * uint64(stat.Bsize)
	used := total - available
	usedPercent := float64(used) / float64(total) * 100

	return DiskSpaceInfo{
		Total:       total,
		Used:        used,
		Available:   available,
		UsedPercent: usedPercent,
	}
}
