//go:build linux

package plugin

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

func sysUptime() (int64, error) {
	data, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return 0, err
	}
	fields := strings.Fields(string(data))
	if len(fields) == 0 {
		return 0, errors.New("bad /proc/uptime")
	}
	f, err := strconv.ParseFloat(fields[0], 64)
	if err != nil {
		return 0, err
	}
	return int64(f), nil
}

func sysMemoryTotal() (uint64, error)     { return meminfo("MemTotal") }
func sysMemoryAvailable() (uint64, error) { return meminfo("MemAvailable") }

func meminfo(key string) (uint64, error) {
	data, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, err
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, key+":") {
			fields := strings.Fields(line)
			if len(fields) < 2 {
				break
			}
			kb, err := strconv.ParseUint(fields[1], 10, 64)
			if err != nil {
				return 0, err
			}
			return kb * 1024, nil
		}
	}
	return 0, errors.New(key + " not found")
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

// cpuTimes хранит суммарные счётчики CPU из /proc/stat.
type cpuTimes struct {
	user, nice, system, idle, iowait, irq, softirq, steal uint64
}

func (c cpuTimes) total() uint64 {
	return c.user + c.nice + c.system + c.idle + c.iowait + c.irq + c.softirq + c.steal
}

func (c cpuTimes) idleTotal() uint64 {
	return c.idle + c.iowait
}

func readCPUTimes() (cpuTimes, error) {
	data, err := os.ReadFile("/proc/stat")
	if err != nil {
		return cpuTimes{}, err
	}
	line := strings.SplitN(string(data), "\n", 2)[0]
	fields := strings.Fields(line)
	if len(fields) < 9 || fields[0] != "cpu" {
		return cpuTimes{}, errors.New("bad /proc/stat")
	}
	var t cpuTimes
	vals := make([]uint64, 8)
	for i := 0; i < 8; i++ {
		vals[i], err = strconv.ParseUint(fields[i+1], 10, 64)
		if err != nil {
			return cpuTimes{}, err
		}
	}
	t.user, t.nice, t.system, t.idle, t.iowait, t.irq, t.softirq, t.steal =
		vals[0], vals[1], vals[2], vals[3], vals[4], vals[5], vals[6], vals[7]
	return t, nil
}

func newCPUUtil(context.Context) func(context.Context) (float64, error) { return sysCPUUtil }

// sysCPUUtil возвращает общую загрузку CPU в процентах (0-100).
func sysCPUUtil(ctx context.Context) (float64, error) {
	t1, err := readCPUTimes()
	if err != nil {
		return 0, err
	}
	select {
	case <-ctx.Done():
		return 0, ctx.Err()
	case <-time.After(100 * time.Millisecond):
	}
	t2, err := readCPUTimes()
	if err != nil {
		return 0, err
	}
	totalDelta := t2.total() - t1.total()
	idleDelta := t2.idleTotal() - t1.idleTotal()
	if totalDelta == 0 {
		return 0, nil
	}
	return float64(totalDelta-idleDelta) / float64(totalDelta) * 100, nil
}

// sysMounts возвращает реальные (не псевдо) смонтированные файловые системы.
func sysMounts(ctx context.Context) ([]mount, error) {
	data, err := os.ReadFile("/proc/mounts")
	if err != nil {
		return nil, err
	}
	pseudo := map[string]bool{
		"proc": true, "sysfs": true, "devtmpfs": true, "devpts": true,
		"tmpfs": true, "cgroup": true, "cgroup2": true, "securityfs": true,
		"pstore": true, "efivarfs": true, "bpf": true, "autofs": true,
		"mqueue": true, "hugetlbfs": true, "debugfs": true, "tracefs": true,
		"fusectl": true, "configfs": true, "ramfs": true, "squashfs": true,
		"binfmt_misc": true, "rpc_pipefs": true, "nsfs": true,
	}
	var out []mount
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		fstype := fields[2]
		if pseudo[fstype] || strings.HasPrefix(fstype, "fuse.") {
			continue
		}
		out = append(out, mount{Mount: fields[1], FSType: fstype})
	}
	return out, nil
}

func sysProcCount(ctx context.Context, name string) (int, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return 0, err
	}
	count := 0
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		if !e.IsDir() {
			continue
		}
		if _, err := strconv.Atoi(e.Name()); err != nil {
			continue
		}
		comm, err := os.ReadFile("/proc/" + e.Name() + "/comm")
		if err != nil {
			continue
		}
		if strings.TrimSpace(string(comm)) == name {
			count++
		}
	}
	return count, nil
}
