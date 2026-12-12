//go:build !windows

package system

import (
	"os"
	"syscall"
)

// diskUsage reports the total and used bytes of the filesystem holding path.
func diskUsage(path string) (uint64, uint64, error) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(path, &stat); err != nil {
		return 0, 0, err
	}
	blockSize := uint64(stat.Bsize)
	if blockSize == 0 {
		return 0, 0, os.ErrInvalid
	}
	total := uint64(stat.Blocks) * blockSize
	free := uint64(stat.Bavail) * blockSize
	if total == 0 || free > total {
		return 0, 0, os.ErrInvalid
	}
	return total, total - free, nil
}

// defaultDiskPath is the filesystem the dashboard reports on.
func defaultDiskPath() string {
	return "/"
}
