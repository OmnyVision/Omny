//go:build darwin || linux

package logtail

import (
	"fmt"
	"os"
	"syscall"
)

// inodeOf возвращает inode открытого файла (для детекта ротации).
func inodeOf(f *os.File) uint64 {
	fi, err := f.Stat()
	if err != nil {
		return 0
	}
	return inodeOfFileInfo(fi)
}

// inodeOfFileInfo извлекает inode из FileInfo (unix).
func inodeOfFileInfo(fi os.FileInfo) uint64 {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return uint64(st.Ino)
	}
	return 0
}

// Keep the device/inode prefix stable so existing persisted cursors remain readable.
func fileID(info os.FileInfo) (string, error) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st == nil {
		return "", fmt.Errorf("missing file identity for %q", info.Name())
	}
	return fmt.Sprintf("%d/%d/", st.Dev, st.Ino), nil
}

func unlinked(info os.FileInfo) (bool, error) {
	if info == nil || !info.Mode().IsRegular() {
		return false, fmt.Errorf("missing regular file information")
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st == nil {
		return false, fmt.Errorf("missing link count for %q", info.Name())
	}
	return st.Nlink == 0, nil
}
