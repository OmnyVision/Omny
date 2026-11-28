package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"omny.dev/migrate/internal/omny"
	"omny.dev/migrate/internal/zabbix"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}

	switch os.Args[1] {
	case "templates":
		runTemplates(os.Args[2:])
	case "config":
		runConfig(os.Args[2:])
	case "history":
		runHistory(os.Args[2:])
	case "validate":
		runValidate(os.Args[2:])
	default:
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: omny-migrate <command> [flags]")
	fmt.Fprintln(os.Stderr, "commands: templates, config, history, validate")
}

func runTemplates(args []string) {
	fs := flag.NewFlagSet("templates", flag.ExitOnError)
	file := fs.String("file", "", "path to Zabbix XML export")
	output := fs.String("output", "", "write mapped JSON to a file (default: stdout)")
	_ = fs.Parse(args)

	if *file == "" {
		fmt.Fprintln(os.Stderr, "usage: omny-migrate templates -file <export.xml> [-output out.json]")
		os.Exit(2)
	}

	exp, err := zabbix.ParseFile(*file)
	if err != nil {
		fmt.Fprintf(os.Stderr, "parse: %v\n", err)
		os.Exit(1)
	}

	mapped := zabbix.Map(exp)

	itemCount := 0
	drCount := 0
	for _, t := range exp.Templates {
		itemCount += len(t.Items)
		drCount += len(t.DiscoveryRules)
	}
	fmt.Fprintf(os.Stderr,
		"version=%s templates=%d items=%d discovery_rules=%d triggers=%d graphs=%d\n",
		exp.Version, len(exp.Templates), itemCount, drCount, len(exp.Triggers), len(exp.Graphs))

	data, err := json.MarshalIndent(mapped, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "marshal: %v\n", err)
		os.Exit(1)
	}

	if *output != "" {
		if err := os.WriteFile(*output, data, 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "write: %v\n", err)
			os.Exit(1)
		}
		fmt.Fprintf(os.Stderr, "written to %s\n", *output)
		return
	}
	fmt.Println(string(data))
}

func runConfig(args []string) {
	fs := flag.NewFlagSet("config", flag.ExitOnError)
	zabbixDSN := fs.String("zabbix-dsn", "", "Zabbix PostgreSQL DSN")
	omnyURL := fs.String("omny-url", "http://localhost:8080", "Omny API base URL")
	mapping := fs.String("mapping", "mapping.json", "output file for itemid mapping")
	dryRun := fs.Bool("dry-run", false, "не создавать объекты, только показать план")
	_ = fs.Parse(args)

	if *zabbixDSN == "" {
		fmt.Fprintln(os.Stderr, "usage: omny-migrate config -zabbix-dsn <dsn> [-omny-url <url>] [-mapping <file>] [-dry-run]")
		os.Exit(2)
	}

	ctx := context.Background()

	zdb, err := zabbix.NewDB(ctx, *zabbixDSN)
	if err != nil {
		fmt.Fprintf(os.Stderr, "connect zabbix: %v\n", err)
		os.Exit(1)
	}
	defer zdb.Close()

	client := omny.New(*omnyURL)

	// Загружаем существующие хосты для идемпотентного переноса.
	existingHosts, err := client.ListHosts(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "list omny hosts: %v\n", err)
		os.Exit(1)
	}
	hostByName := make(map[string]uint64, len(existingHosts))
	for _, h := range existingHosts {
		hostByName[h.Name] = h.HostID
	}

	zhosts, err := zdb.ListHosts(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "list hosts: %v\n", err)
		os.Exit(1)
	}
	hostMap := make(map[uint64]uint64) // старый ID -> новый ID
	createdHosts, reusedHosts := 0, 0
	for _, zh := range zhosts {
		if id, ok := hostByName[zh.Host]; ok {
			// Хост уже существует — переиспользуем его ID.
			hostMap[zh.HostID] = id
			reusedHosts++
			continue
		}
		if *dryRun {
			fmt.Printf("would create host %s\n", zh.Host)
			continue
		}
		h, err := client.CreateHost(ctx, omny.Host{Name: zh.Host, VisibleName: zh.Name, Status: zh.Status})
		if err != nil {
			fmt.Fprintf(os.Stderr, "create host %s: %v\n", zh.Host, err)
			os.Exit(1)
		}
		hostMap[zh.HostID] = h.HostID
		createdHosts++
	}
	fmt.Fprintf(os.Stderr, "hosts: всего %d, создано %d, переиспользовано %d\n", len(zhosts), createdHosts, reusedHosts)

	// Загружаем существующие элементы для идемпотентного переноса.
	existingItems, err := client.ListItems(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "list omny items: %v\n", err)
		os.Exit(1)
	}
	itemByKey := make(map[string]uint64, len(existingItems))
	for _, it := range existingItems {
		itemByKey[fmt.Sprintf("%d\x00%s", it.HostID, it.Key)] = it.ItemID
	}

	zitems, err := zdb.ListItems(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "list items: %v\n", err)
		os.Exit(1)
	}
	itemMap := make(map[uint64]uint64) // старый ID -> новый ID
	createdItems, reusedItems := 0, 0
	for _, zi := range zitems {
		newHostID, ok := hostMap[zi.HostID]
		if !ok {
			continue
		}
		lk := fmt.Sprintf("%d\x00%s", newHostID, zi.Key)
		if id, ok := itemByKey[lk]; ok {
			itemMap[zi.ItemID] = id
			reusedItems++
			continue
		}
		if *dryRun {
			fmt.Printf("would create item %s\n", zi.Key)
			continue
		}
		it, err := client.CreateItem(ctx, omny.Item{
			HostID:    newHostID,
			Name:      zi.Name,
			Key:       zi.Key,
			Type:      zi.Type,
			ValueType: zi.ValueType,
			Delay:     zi.Delay,
			History:   zi.History,
			Trends:    zi.Trends,
			Units:     zi.Units,
			Status:    zi.Status,
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "create item %s: %v\n", zi.Key, err)
			os.Exit(1)
		}
		itemMap[zi.ItemID] = it.ItemID
		createdItems++
	}
	fmt.Fprintf(os.Stderr, "items: всего %d, создано %d, переиспользовано %d\n", len(itemMap), createdItems, reusedItems)

	// Загружаем существующие триггеры для идемпотентного переноса.
	existingTriggers, err := client.ListTriggers(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "list omny triggers: %v\n", err)
		os.Exit(1)
	}
	triggerByKey := make(map[string]bool, len(existingTriggers))
	for _, t := range existingTriggers {
		triggerByKey[t.Description+"\x00"+t.Expression] = true
	}

	ztriggers, err := zdb.ListTriggers(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "list triggers: %v\n", err)
		os.Exit(1)
	}
	createdTriggers, reusedTriggers := 0, 0
	for _, zt := range ztriggers {
		tk := zt.Description + "\x00" + zt.Expression
		if triggerByKey[tk] {
			reusedTriggers++
			continue
		}
		if *dryRun {
			fmt.Printf("would create trigger %s\n", zt.Description)
			continue
		}
		if _, err := client.CreateTrigger(ctx, omny.Trigger{
			Description: zt.Description,
			Expression:  zt.Expression,
			Priority:    zt.Priority,
			Status:      zt.Status,
		}); err != nil {
			fmt.Fprintf(os.Stderr, "create trigger %s: %v\n", zt.Description, err)
			os.Exit(1)
		}
		createdTriggers++
	}
	fmt.Fprintf(os.Stderr, "triggers: всего %d, создано %d, переиспользовано %d\n", len(ztriggers), createdTriggers, reusedTriggers)

	mappingData, err := json.MarshalIndent(map[string]any{
		"hosts": hostMap,
		"items": itemMap,
	}, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "marshal mapping: %v\n", err)
		os.Exit(1)
	}
	if err := os.WriteFile(*mapping, mappingData, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "write mapping: %v\n", err)
		os.Exit(1)
	}
	fmt.Fprintf(os.Stderr, "mapping written to %s\n", *mapping)
}

func runHistory(args []string) {
	fs := flag.NewFlagSet("history", flag.ExitOnError)
	zabbixDSN := fs.String("zabbix-dsn", "", "Zabbix PostgreSQL DSN")
	omnyURL := fs.String("omny-url", "http://localhost:8080", "Omny API base URL")
	mapping := fs.String("mapping", "mapping.json", "itemid mapping file (from config)")
	from := fs.Int64("from", 0, "start time (epoch seconds)")
	till := fs.Int64("till", 0, "end time (epoch seconds, 0 = now)")
	_ = fs.Parse(args)

	if *zabbixDSN == "" {
		fmt.Fprintln(os.Stderr, "usage: omny-migrate history -zabbix-dsn <dsn> -mapping <file> [-from <t>] [-till <t>]")
		os.Exit(2)
	}

	ctx := context.Background()

	zdb, err := zabbix.NewDB(ctx, *zabbixDSN)
	if err != nil {
		fmt.Fprintf(os.Stderr, "connect zabbix: %v\n", err)
		os.Exit(1)
	}
	defer zdb.Close()

	mappingData, err := os.ReadFile(*mapping)
	if err != nil {
		fmt.Fprintf(os.Stderr, "read mapping: %v\n", err)
		os.Exit(1)
	}
	var m struct {
		Items map[string]uint64 `json:"items"`
	}
	if err := json.Unmarshal(mappingData, &m); err != nil {
		fmt.Fprintf(os.Stderr, "parse mapping: %v\n", err)
		os.Exit(1)
	}

	if *till == 0 {
		*till = int64(^uint64(0) >> 1)
	}

	values, err := zdb.QueryHistory(ctx, *from, *till)
	if err != nil {
		fmt.Fprintf(os.Stderr, "query history: %v\n", err)
		os.Exit(1)
	}

	client := omny.New(*omnyURL)
	const batchSize = 1000
	imported := 0
	for i := 0; i < len(values); i += batchSize {
		end := i + batchSize
		if end > len(values) {
			end = len(values)
		}
		batch := make([]omny.HistoryValue, 0, end-i)
		for _, v := range values[i:end] {
			newID, ok := m.Items[fmt.Sprintf("%d", v.ItemID)]
			if !ok {
				continue
			}
			batch = append(batch, omny.HistoryValue{
				ItemID:    newID,
				Clock:     v.Clock,
				NS:        v.NS,
				ValueType: v.ValueType,
				Value:     v.Value,
			})
		}
		if len(batch) == 0 {
			continue
		}
		if err := client.ImportHistory(ctx, batch); err != nil {
			fmt.Fprintf(os.Stderr, "import history: %v\n", err)
			os.Exit(1)
		}
		imported += len(batch)
	}
	fmt.Fprintf(os.Stderr, "imported %d history values\n", imported)
}

func runValidate(args []string) {
	fs := flag.NewFlagSet("validate", flag.ExitOnError)
	zabbixDSN := fs.String("zabbix-dsn", "", "Zabbix PostgreSQL DSN")
	omnyURL := fs.String("omny-url", "http://localhost:8080", "Omny API base URL")
	_ = fs.Parse(args)

	if *zabbixDSN == "" {
		fmt.Fprintln(os.Stderr, "usage: omny-migrate validate -zabbix-dsn <dsn> [-omny-url <url>]")
		os.Exit(2)
	}

	ctx := context.Background()

	zdb, err := zabbix.NewDB(ctx, *zabbixDSN)
	if err != nil {
		fmt.Fprintf(os.Stderr, "connect zabbix: %v\n", err)
		os.Exit(1)
	}
	defer zdb.Close()

	zhosts, err := zdb.ListHosts(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "zabbix list hosts: %v\n", err)
		os.Exit(1)
	}
	zitems, err := zdb.ListItems(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "zabbix list items: %v\n", err)
		os.Exit(1)
	}
	ztriggers, err := zdb.ListTriggers(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "zabbix list triggers: %v\n", err)
		os.Exit(1)
	}

	client := omny.New(*omnyURL)
	ohosts, err := client.ListHosts(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "omny list hosts: %v\n", err)
		os.Exit(1)
	}
	oitems, err := client.ListItems(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "omny list items: %v\n", err)
		os.Exit(1)
	}
	otriggers, err := client.ListTriggers(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "omny list triggers: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("hosts:    zabbix=%d omny=%d\n", len(zhosts), len(ohosts))
	fmt.Printf("items:    zabbix=%d omny=%d\n", len(zitems), len(oitems))
	fmt.Printf("triggers: zabbix=%d omny=%d\n", len(ztriggers), len(otriggers))

	ok := len(zhosts) == len(ohosts) && len(zitems) == len(oitems) && len(ztriggers) == len(otriggers)
	if ok {
		fmt.Println("VALIDATION OK")
	} else {
		fmt.Println("VALIDATION MISMATCH")
		os.Exit(1)
	}
}
