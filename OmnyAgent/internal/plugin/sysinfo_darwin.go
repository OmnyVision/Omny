//go:build darwin

package plugin

import (
	"encoding/binary"
	"errors"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

func sysUptime() (int64, error) {
	boot, err := unix.SysctlRaw("kern.boottime")
	if err != nil {
		return 0, err
	}
	if len(boot) < 8 {
		return 0, errors.New("kern.boottime too short")
	}
	sec := int64(binary.LittleEndian.Uint64(boot[:8]))
	return time.Now().Unix() - sec, nil
}

func sysMemoryTotal() (uint64, error) {
	return unix.SysctlUint64("hw.memsize")
}

func sysMemoryAvailable() (uint64, error) {
	// Суммируем free, inactive и speculative страницы (память, доступная для освобождения).
	// Эти счётчики на macOS 32-битные.
	pageSize, err := unix.SysctlUint64("hw.pagesize")
	if err != nil {
		return 0, err
	}
	var total uint64
	for _, key := range []string{"vm.page_free_count", "vm.page_inactive_count", "vm.page_speculative_count"} {
		v, err := unix.SysctlUint32(key)
		if err != nil {
			continue // пропускаем недоступные счётчики
		}
		total += uint64(v)
	}
	if total == 0 {
		return 0, errors.New("no memory counters available")
	}
	return total * pageSize, nil
}

func sysFSStats(path string) (uint64, uint64, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return 0, 0, err
	}
	total := st.Blocks * uint64(st.Bsize)
	free := st.Bavail * uint64(st.Bsize)
	return total, free, nil
}

// sysMounts возвращает смонтированные файловые системы через `mount` (darwin).
func sysMounts() ([]mount, error) {
	out, err := exec.Command("mount").Output()
	if err != nil {
		return nil, err
	}
	var mounts []mount
	for _, line := range strings.Split(string(out), "\n") {
		// Формат: "device on /mountpoint (fstype, ...)"
		fields := strings.Fields(line)
		if len(fields) < 3 || fields[1] != "on" {
			continue
		}
		mp := fields[2]
		if !strings.HasPrefix(mp, "/") {
			continue
		}
		mounts = append(mounts, mount{Mount: mp, FSType: "local"})
	}
	return mounts, nil
}

func sysProcCount(name string) (int, error) {
	out, err := exec.Command("ps", "-axo", "comm=").Output()
	if err != nil {
		return 0, err
	}
	count := 0
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if strings.TrimSpace(line) == name {
			count++
		}
	}
	return count, nil
}

// sysCPUUtil возвращает приблизительную загрузку CPU в процентах (0-100) на macOS.
// Использует среднюю нагрузку за 1 минуту как приближение (kern.cp_time
// недоступен на Apple Silicon). Это нужно только для локальной разработки;
// в production агенты работают на Linux с точной реализацией через /proc/stat.
func sysCPUUtil() (float64, error) {
	data, err := unix.SysctlRaw("vm.loadavg")
	if err != nil {
		return 0, err
	}
	if len(data) < 4 {
		return 0, errors.New("vm.loadavg too short")
	}
	// loadavg[0] — это fixpt_t (фиксированная точка 8.8, fscale = 256).
	load := float64(binary.LittleEndian.Uint32(data[0:4])) / 256.0
	nproc := float64(runtime.NumCPU())
	if nproc == 0 {
		return 0, nil
	}
	util := load / nproc * 100
	if util > 100 {
		util = 100
	}
	return util, nil
}
