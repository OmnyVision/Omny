//go:build darwin

package plugin

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"sync"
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
func sysMounts(ctx context.Context) ([]mount, error) {
	out, err := exec.CommandContext(ctx, "mount").Output()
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

func sysProcCount(ctx context.Context, name string) (int, error) {
	out, err := exec.CommandContext(ctx, "ps", "-axo", "comm=").Output()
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

// iostat publishes a boot average immediately, then one CPU interval per second.
// Keep one process per system plugin, tied to the agent lifetime.
func newCPUUtil(lifetime context.Context) func(context.Context) (float64, error) {
	var mu sync.RWMutex
	var value float64
	var lastErr error
	ready := make(chan struct{})
	var first sync.Once
	publish := func(v float64, err error) {
		mu.Lock()
		value, lastErr = v, err
		mu.Unlock()
		first.Do(func() { close(ready) })
	}
	go func() {
		for lifetime.Err() == nil {
			err := sampleDarwinCPU(lifetime, func(v float64) { publish(v, nil) })
			publish(0, err)
			select {
			case <-lifetime.Done():
				return
			case <-time.After(time.Second):
			}
		}
	}()
	return func(ctx context.Context) (float64, error) {
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-lifetime.Done():
			return 0, lifetime.Err()
		case <-ready:
		}
		mu.RLock()
		defer mu.RUnlock()
		return value, lastErr
	}
}

func sampleDarwinCPU(ctx context.Context, publish func(float64)) error {
	cmd := exec.CommandContext(ctx, "/usr/sbin/iostat", "-w", "1", "-n", "0")
	cmd.Env = append(cmd.Environ(), "LC_ALL=C")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	scanner := bufio.NewScanner(stdout)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) != 6 {
			continue
		}
		idle, err := strconv.Atoi(fields[2])
		if err == nil && idle >= 0 && idle <= 100 {
			publish(float64(100 - idle))
		}
	}
	if err := scanner.Err(); err != nil {
		cmd.Process.Kill()
		cmd.Wait()
		return err
	}
	return fmt.Errorf("iostat stopped: %v", cmd.Wait())
}
