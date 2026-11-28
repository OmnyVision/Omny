package plugin

import (
	"context"
	"encoding/json"
)

// DiscoveryPlugin реализует ключи low-level discovery (*.*.discovery),
// возвращающие JSON-массив объектов с макросами {#...}.
type DiscoveryPlugin struct{}

func NewDiscoveryPlugin() *DiscoveryPlugin { return &DiscoveryPlugin{} }

func (p *DiscoveryPlugin) Keys() []string { return []string{"vfs.fs.discovery"} }

func (p *DiscoveryPlugin) Execute(ctx context.Context, key string, _ []string) (string, error) {
	switch key {
	case "vfs.fs.discovery":
		return fsDiscovery(ctx)
	}
	return "", ErrUnsupported
}

// fsDiscovery возвращает JSON-массив смонтированных файловых систем.
func fsDiscovery(ctx context.Context) (string, error) {
	mounts, err := sysMounts(ctx)
	if err != nil {
		return "", err
	}
	type fsEntry struct {
		FSName string `json:"{#FSNAME}"`
		FSType string `json:"{#FSTYPE}"`
	}
	entries := make([]fsEntry, 0, len(mounts))
	for _, m := range mounts {
		entries = append(entries, fsEntry{FSName: m.Mount, FSType: m.FSType})
	}
	b, err := json.Marshal(entries)
	if err != nil {
		return "", err
	}
	return string(b), nil
}
