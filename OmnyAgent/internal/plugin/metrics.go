package plugin

import (
	"context"
	"strconv"
)

// MemoryPlugin реализует ключ vm.memory.size[<mode>].
type MemoryPlugin struct{}

func NewMemoryPlugin() *MemoryPlugin { return &MemoryPlugin{} }

func (p *MemoryPlugin) Keys() []string { return []string{"vm.memory.size"} }

func (p *MemoryPlugin) Execute(ctx context.Context, _ string, params []string) (string, error) {
	mode := "total"
	if len(params) > 0 && params[0] != "" {
		mode = params[0]
	}

	var value uint64
	var err error
	switch mode {
	case "total":
		value, err = sysMemoryTotal()
	case "available", "free":
		value, err = sysMemoryAvailable()
	case "used":
		total, terr := sysMemoryTotal()
		if terr != nil {
			return "", terr
		}
		avail, aerr := sysMemoryAvailable()
		if aerr != nil {
			return "", aerr
		}
		value = total - avail
	case "pused":
		total, terr := sysMemoryTotal()
		if terr != nil {
			return "", terr
		}
		avail, aerr := sysMemoryAvailable()
		if aerr != nil {
			return "", aerr
		}
		if total == 0 {
			return "0", nil
		}
		value = uint64(float64(total-avail) / float64(total) * 100)
	default:
		return "", ErrUnsupported
	}
	if err != nil {
		return "", err
	}
	return strconv.FormatUint(value, 10), nil
}

// VFSPlugin реализует ключ vfs.fs.size[<path>,<mode>].
type VFSPlugin struct{}

func NewVFSPlugin() *VFSPlugin { return &VFSPlugin{} }

func (p *VFSPlugin) Keys() []string { return []string{"vfs.fs.size"} }

func (p *VFSPlugin) Execute(ctx context.Context, _ string, params []string) (string, error) {
	path := "/"
	if len(params) > 0 && params[0] != "" {
		path = params[0]
	}
	mode := "total"
	if len(params) > 1 && params[1] != "" {
		mode = params[1]
	}

	total, free, err := sysFSStats(path)
	if err != nil {
		return "", err
	}

	var value uint64
	switch mode {
	case "total":
		value = total
	case "free":
		value = free
	case "used":
		value = total - free
	case "pfree":
		if total == 0 {
			return "0", nil
		}
		value = uint64(float64(free) / float64(total) * 100)
	default:
		return "", ErrUnsupported
	}
	return strconv.FormatUint(value, 10), nil
}

// ProcPlugin реализует ключ proc.num[<name>].
type ProcPlugin struct{}

func NewProcPlugin() *ProcPlugin { return &ProcPlugin{} }

func (p *ProcPlugin) Keys() []string { return []string{"proc.num"} }

func (p *ProcPlugin) Execute(ctx context.Context, _ string, params []string) (string, error) {
	if len(params) == 0 || params[0] == "" {
		return "", ErrUnsupported
	}
	n, err := sysProcCount(ctx, params[0])
	if err != nil {
		return "", err
	}
	return itoa(int64(n)), nil
}

func itoa(n int64) string {
	return strconv.FormatInt(n, 10)
}
