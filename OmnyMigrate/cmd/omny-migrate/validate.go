package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"

	"omny.dev/migrate/internal/omny"
	"omny.dev/migrate/internal/zabbix"
	"omny.dev/pkg/api"
)

func runValidate(args []string) {
	fs := flag.NewFlagSet("validate", flag.ExitOnError)
	connect := clientFlags(fs)
	dsn := fs.String("zabbix-dsn", "", "source PostgreSQL DSN")
	path := fs.String("checkpoint", "", "also compare the immutable history snapshot against Omny")
	mappingPath := fs.String("mapping", "", "config mapping (required with --checkpoint)")
	fs.Parse(args)
	client := connect()
	fatal(validate(context.Background(), client, *dsn, *path, *mappingPath))
}
func validate(ctx context.Context, client *omny.Client, dsn, path, mappingPath string) error {
	if dsn == "" {
		return errors.New("--zabbix-dsn is required")
	}
	db, err := zabbix.NewDB(ctx, dsn)
	if err != nil {
		return err
	}
	defer db.Close()
	var m mapping
	var mh string
	if mappingPath != "" {
		m, mh, err = loadMapping(mappingPath)
		if err != nil {
			return err
		}
	}
	differences, err := compareConfig(ctx, db, client, m)
	if err != nil {
		return err
	}
	if path != "" {
		l, err := lockJob(path)
		if err != nil {
			return err
		}
		defer l.Unlock()
		c, err := readCheckpoint(path)
		if err != nil {
			return err
		}
		dest, err := client.Destination(ctx)
		if err != nil {
			return err
		}
		source, err := db.SourceID(ctx)
		if err != nil {
			return err
		}
		if c.Version != 1 || c.Target != client.Base() || c.Destination != dest || c.MappingHash != mh || c.Source != source {
			return errors.New("checkpoint identity mismatch: check mapping, source and target")
		}
		f, err := snapshot(path, c)
		if err != nil {
			return err
		}
		defer f.Close()
		n, err := compareHistory(ctx, client, m.Items, c, f)
		if err != nil {
			return err
		}
		differences += n
	}
	if differences > 0 {
		return fmt.Errorf("VALIDATION MISMATCH: %d differences", differences)
	}
	fmt.Println("VALIDATION OK")
	return nil
}

func compareConfig(ctx context.Context, db *zabbix.DB, client *omny.Client, m mapping) (int, error) {
	hosts, err := client.ListHosts(ctx)
	if err != nil {
		return 0, err
	}
	items, err := client.ListItems(ctx)
	if err != nil {
		return 0, err
	}
	triggers, err := client.ListTriggers(ctx)
	if err != nil {
		return 0, err
	}
	zh, err := db.ListHosts(ctx)
	if err != nil {
		return 0, err
	}
	zi, err := db.ListItems(ctx)
	if err != nil {
		return 0, err
	}
	zt, err := db.ListTriggers(ctx)
	if err != nil {
		return 0, err
	}
	byName := map[string]omny.Host{}
	for _, h := range hosts {
		byName[h.Name] = h
	}
	differences := 0
	hostIDs := map[uint64]uint64{}
	for _, h := range zh {
		got, ok := byName[h.Host]
		if !ok || got.VisibleName != h.Name || got.Status != h.Status || (m.Hosts != nil && m.Hosts[h.HostID] != got.HostID) {
			differences++
			fmt.Printf("host mismatch source=%d name=%q\n", h.HostID, h.Host)
		}
		hostIDs[h.HostID] = got.HostID
	}
	type itemKey struct {
		host uint64
		key  string
	}
	byKey := map[itemKey]omny.Item{}
	for _, i := range items {
		byKey[itemKey{i.HostID, i.Key}] = i
	}
	for _, i := range zi {
		host := hostIDs[i.HostID]
		got, ok := byKey[itemKey{host, i.Key}]
		want := omny.Item{ItemID: got.ItemID, HostID: host, Name: i.Name, Key: i.Key, Type: i.Type, ValueType: i.ValueType, Delay: i.Delay, History: i.History, Trends: i.Trends, Units: i.Units, Status: i.Status}
		if !ok || got != want || (m.Items != nil && m.Items[i.ItemID] != got.ItemID) {
			differences++
			fmt.Printf("item mismatch source=%d key=%q\n", i.ItemID, i.Key)
		}
	}
	counts := map[omny.Trigger]int{}
	for _, t := range triggers {
		t.TriggerID = 0
		counts[t]++
	}
	for _, t := range zt {
		key := omny.Trigger{Description: t.Description, Expression: t.Expression, Priority: t.Priority, Status: t.Status}
		if counts[key] == 0 {
			differences++
			fmt.Printf("trigger mismatch source=%d\n", t.TriggerID)
		} else {
			counts[key]--
		}
	}
	fmt.Printf("configuration: compared %d hosts, %d items, %d triggers; differences=%d\n", len(zh), len(zi), len(zt), differences)
	return differences, nil
}
func compareHistory(ctx context.Context, client *omny.Client, m map[uint64]uint64, c checkpoint, r io.Reader) (int, error) {
	byItem := make(map[uint64]*api.HistoryDigest, len(m))
	for _, id := range m {
		byItem[id] = api.NewHistoryDigest()
	}
	scanner := bufio.NewScanner(r)
	missing := 0
	for scanner.Scan() {
		var v zabbix.ZHistory
		if err := json.Unmarshal(scanner.Bytes(), &v); err != nil {
			return 0, err
		}
		id, ok := m[v.ItemID]
		if !ok {
			missing++
			continue
		}
		if err := byItem[id].Add(v.ValueType, v.Clock, v.NS, v.Value); err != nil {
			return 0, err
		}
	}
	if err := scanner.Err(); err != nil {
		return 0, err
	}
	differences := missing
	for id, d := range byItem {
		got, err := client.Summary(ctx, id, c.From, c.Till)
		if err != nil {
			return 0, err
		}
		want := d.Summary()
		if got != want {
			differences++
			fmt.Printf("history mismatch item=%d interval=[%d,%d) expected=%d/%s actual=%d/%s\n", id, c.From, c.Till, want.Count, want.SHA256, got.Count, got.SHA256)
		}
	}
	fmt.Printf("history interval=[%d,%d) unmapped=%d differences=%d\n", c.From, c.Till, missing, differences)
	return differences, nil
}
