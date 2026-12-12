//go:build windows

package system

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

// diskUsage reports the total and used bytes of the volume holding path.
func diskUsage(path string) (uint64, uint64, error) {
	if path == "" {
		return 0, 0, os.ErrInvalid
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, 0, err
	}
	var freeToCaller, total, free uint64
	if err := windows.GetDiskFreeSpaceEx(name, &freeToCaller, &total, &free); err != nil {
		return 0, 0, err
	}
	if total == 0 || free > total {
		return 0, 0, os.ErrInvalid
	}
	return total, total - free, nil
}

// defaultDiskPath reports on the volume that holds the working directory, so
// the dashboard shows the disk the panel actually writes to.
func defaultDiskPath() string {
	if cwd, err := os.Getwd(); err == nil {
		if volume := filepath.VolumeName(cwd); volume != "" {
			return volume + `\`
		}
	}
	if drive := os.Getenv("SystemDrive"); drive != "" {
		return drive + `\`
	}
	return `C:\`
}
