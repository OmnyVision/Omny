package cache

import (
	"context"
	"sync"

	"omny.dev/server/internal/model"
	"omny.dev/server/internal/store"
)

// Config — оптимизированный для чтения снапшот хостов и элементов данных в памяти.
type Config struct {
	mu sync.RWMutex

	hosts       map[uint64]model.Host
	hostsByName map[string]model.Host
	items       map[uint64]model.Item
	itemsByHost map[uint64][]model.Item
	itemsByKey  map[string]model.Item // ключ: "hostName\x00key"
}

func New() *Config {
	return &Config{
		hosts:       make(map[uint64]model.Host),
		hostsByName: make(map[string]model.Host),
		items:       make(map[uint64]model.Item),
		itemsByHost: make(map[uint64][]model.Item),
		itemsByKey:  make(map[string]model.Item),
	}
}

// Reload пересобирает снапшот из хранилища.
func (c *Config) Reload(ctx context.Context, st store.Store) error {
	hosts, err := st.ListHosts(ctx)
	if err != nil {
		return err
	}
	items, err := st.ListItems(ctx)
	if err != nil {
		return err
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	c.hosts = make(map[uint64]model.Host, len(hosts))
	c.hostsByName = make(map[string]model.Host, len(hosts))
	for _, h := range hosts {
		c.hosts[h.HostID] = h
		c.hostsByName[h.Name] = h
	}

	c.items = make(map[uint64]model.Item, len(items))
	c.itemsByHost = make(map[uint64][]model.Item)
	c.itemsByKey = make(map[string]model.Item)
	for _, it := range items {
		c.items[it.ItemID] = it
		c.itemsByHost[it.HostID] = append(c.itemsByHost[it.HostID], it)
		if h, ok := c.hosts[it.HostID]; ok {
			c.itemsByKey[h.Name+"\x00"+it.Key] = it
		}
	}
	return nil
}

// Hosts возвращает копию всех закешированных хостов.
func (c *Config) Hosts() []model.Host {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]model.Host, 0, len(c.hosts))
	for _, h := range c.hosts {
		out = append(out, h)
	}
	return out
}

// HostByName возвращает хост по его техническому имени.
func (c *Config) HostByName(name string) (model.Host, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	h, ok := c.hostsByName[name]
	return h, ok
}

func (c *Config) Host(id uint64) (model.Host, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	h, ok := c.hosts[id]
	return h, ok
}

// Items возвращает копию всех закешированных элементов.
func (c *Config) Items() []model.Item {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]model.Item, 0, len(c.items))
	for _, it := range c.items {
		out = append(out, it)
	}
	return out
}

// ItemByKey возвращает элемент по имени хоста и ключу.
func (c *Config) ItemByKey(host, key string) (model.Item, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	it, ok := c.itemsByKey[host+"\x00"+key]
	return it, ok
}

// ItemsByHost возвращает элементы, принадлежащие хосту.
func (c *Config) ItemsByHost(hostID uint64) []model.Item {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return append([]model.Item(nil), c.itemsByHost[hostID]...)
}

func (c *Config) Item(id uint64) (model.Item, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	it, ok := c.items[id]
	return it, ok
}

// --- Инкрементальные обновления (для изменений через API без полного Reload) ---

// AddHost добавляет или заменяет хост в кэше.
func (c *Config) AddHost(h model.Host) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if old, ok := c.hosts[h.HostID]; ok {
		if old.Name != h.Name {
			delete(c.hostsByName, old.Name)
		}
	}
	c.hosts[h.HostID] = h
	c.hostsByName[h.Name] = h
}

// RemoveHost удаляет хост и все его элементы из кэша.
func (c *Config) RemoveHost(id uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	h, ok := c.hosts[id]
	if !ok {
		return
	}
	delete(c.hosts, id)
	delete(c.hostsByName, h.Name)
	for _, it := range c.itemsByHost[id] {
		delete(c.items, it.ItemID)
		delete(c.itemsByKey, h.Name+"\x00"+it.Key)
	}
	delete(c.itemsByHost, id)
}

// AddItem добавляет или заменяет элемент в кэше.
func (c *Config) AddItem(it model.Item) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if old, ok := c.items[it.ItemID]; ok {
		c.removeItemLocked(old)
	}
	c.items[it.ItemID] = it
	c.itemsByHost[it.HostID] = append(c.itemsByHost[it.HostID], it)
	if h, ok := c.hosts[it.HostID]; ok {
		c.itemsByKey[h.Name+"\x00"+it.Key] = it
	}
}

// RemoveItem удаляет элемент из кэша.
func (c *Config) RemoveItem(id uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if it, ok := c.items[id]; ok {
		c.removeItemLocked(it)
	}
}

// removeItemLocked удаляет элемент (вызывается под блокировкой).
func (c *Config) removeItemLocked(it model.Item) {
	delete(c.items, it.ItemID)
	if h, ok := c.hosts[it.HostID]; ok {
		delete(c.itemsByKey, h.Name+"\x00"+it.Key)
	}
	// Удаляем из itemsByHost.
	list := c.itemsByHost[it.HostID]
	for i, x := range list {
		if x.ItemID == it.ItemID {
			c.itemsByHost[it.HostID] = append(list[:i], list[i+1:]...)
			break
		}
	}
}

// Чтение назначений хостов и элементов из одной версии кэша.
func (c *Config) Assignments() (hosts []model.Host, items map[uint64][]model.Item) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	items = make(map[uint64][]model.Item, len(c.hosts))
	for id, h := range c.hosts {
		hosts = append(hosts, h)
		items[id] = append([]model.Item(nil), c.itemsByHost[id]...)
	}
	return
}
