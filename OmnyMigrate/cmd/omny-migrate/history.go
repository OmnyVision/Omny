package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/gofrs/flock"
	"omny.dev/migrate/internal/omny"
	"omny.dev/migrate/internal/zabbix"
	"omny.dev/pkg/protocol"
)

type mapping struct{ Hosts, Items map[uint64]uint64 }

func loadMapping(path string) (mapping, string, error) {
	var m mapping
	b, err := os.ReadFile(path)
	if err != nil {
		return m, "", err
	}
	if err = json.Unmarshal(b, &m); err != nil {
		return m, "", err
	}
	if m.Items == nil {
		return m, "", errors.New("mapping has no items")
	}
	seen := map[uint64]bool{}
	for _, id := range m.Items {
		if id == 0 || seen[id] {
			return m, "", errors.New("mapping contains zero or duplicate destination item")
		}
		seen[id] = true
	}
	return m, fmt.Sprintf("%x", sha256.Sum256(b)), nil
}

type checkpoint struct {
	Version                                                           int
	Operation, Source, Target, Destination, MappingHash, SnapshotHash string
	From, Till                                                        int64
	Row, Offset, ReportOffset, Stored, Skipped, Rejected              int64
	Last                                                              *zabbix.ZHistory
	Done                                                              bool
}

func atomicFile(path string, write func(*os.File) error) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".omny-migrate-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = write(f); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	parent, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer parent.Close()
	return parent.Sync()
}
func save(path string, c *checkpoint) error {
	return atomicFile(path, func(f *os.File) error { return json.NewEncoder(f).Encode(c) })
}
func readCheckpoint(path string) (checkpoint, error) {
	var c checkpoint
	b, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(b, &c)
	}
	return c, err
}
func lockJob(path string) (*flock.Flock, error) {
	l := flock.New(path + ".lock")
	ok, err := l.TryLock()
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errors.New("checkpoint is in use")
	}
	return l, nil
}
func snapshotPath(path string, c checkpoint) string { return path + "." + c.Operation + ".jsonl" }
func snapshot(path string, c checkpoint) (*os.File, error) {
	f, err := os.Open(snapshotPath(path, c))
	if err != nil {
		return nil, err
	}
	err = verifySnapshot(f, c)
	if err == nil {
		_, err = f.Seek(0, io.SeekStart)
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// Bind the byte offset and row number to the same confirmed position in the hashed export.
func verifySnapshot(f *os.File, c checkpoint) error {
	if c.Offset < 0 || c.Row < 0 || c.Row != c.Stored+c.Skipped+c.Rejected {
		return errors.New("invalid checkpoint counters")
	}
	h := sha256.New()
	prefix := io.LimitReader(f, c.Offset)
	reader := bufio.NewReader(io.TeeReader(prefix, h))
	var rows, offset int64
	var last []byte
	for {
		line, err := reader.ReadBytes('\n')
		if err == io.EOF && len(line) == 0 {
			break
		}
		if err != nil {
			return errors.New("invalid checkpoint offset")
		}
		offset += int64(len(line))
		rows++
		last = line
	}
	if rows != c.Row || offset != c.Offset || (c.Last == nil) != (rows == 0) {
		return errors.New("checkpoint position does not match snapshot")
	}
	if rows > 0 {
		var v zabbix.ZHistory
		if err := json.Unmarshal(last, &v); err != nil || v != *c.Last {
			return errors.New("checkpoint last row does not match snapshot")
		}
	}
	remaining, err := io.Copy(h, f)
	if err != nil {
		return err
	}
	if c.Done && remaining != 0 {
		return errors.New("incomplete snapshot marked done")
	}
	if hex.EncodeToString(h.Sum(nil)) != c.SnapshotHash {
		return errors.New("snapshot checksum mismatch")
	}
	return nil
}

type options struct {
	path, dsn, mapping string
	from, till         int64
	size               int
}

func runHistory(args []string) {
	fs := flag.NewFlagSet("history", flag.ExitOnError)
	connect := clientFlags(fs)
	var o options
	fs.StringVar(&o.dsn, "zabbix-dsn", "", "source PostgreSQL DSN")
	fs.StringVar(&o.mapping, "mapping", "mapping.json", "config mapping")
	fs.StringVar(&o.path, "checkpoint", "", "job state path (default MAPPING.checkpoint)")
	fs.Int64Var(&o.from, "from", 0, "inclusive epoch second")
	fs.Int64Var(&o.till, "till", 0, "exclusive epoch second; defaults to job start")
	fs.IntVar(&o.size, "batch-size", 1000, "rows per acknowledged batch (1..1000)")
	fs.Parse(args)
	client := connect()
	if o.path == "" {
		o.path = o.mapping + ".checkpoint"
	}
	fatal(transfer(context.Background(), o, client))
}
func transfer(ctx context.Context, o options, client *omny.Client) error {
	if o.dsn == "" || o.from < 0 || o.till < 0 || (o.till != 0 && o.till <= o.from) || o.size < 1 || o.size > 1000 {
		return errors.New("invalid history source, range or batch size")
	}
	l, err := lockJob(o.path)
	if err != nil {
		return err
	}
	defer l.Unlock()
	m, mh, err := loadMapping(o.mapping)
	if err != nil {
		return err
	}
	destination, err := client.Destination(ctx)
	if err != nil {
		return err
	}
	// An empty acknowledged batch verifies write access before snapshot creation, including all-skip jobs.
	if _, err = client.ImportHistory(ctx, destination, "probe", []omny.HistoryValue{}); err != nil {
		return err
	}
	db, err := zabbix.NewDB(ctx, o.dsn)
	if err != nil {
		return err
	}
	defer db.Close()
	source, err := db.SourceID(ctx)
	if err != nil {
		return err
	}
	c, err := openJob(ctx, o, db, source, mh, client.Base(), destination)
	if err != nil {
		return err
	}
	f, err := snapshot(o.path, c)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err = f.Seek(c.Offset, io.SeekStart); err != nil {
		return err
	}
	report, err := os.OpenFile(o.path+".report.jsonl", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer report.Close()
	st, err := report.Stat()
	if err != nil {
		return err
	}
	if st.Size() < c.ReportOffset {
		return errors.New("checkpoint report is incomplete")
	}
	if err = report.Truncate(c.ReportOffset); err != nil {
		return err
	}
	if _, err = report.Seek(c.ReportOffset, io.SeekStart); err != nil {
		return err
	}
	reader := bufio.NewReader(f)
	for !c.Done {
		var page []sourceRow
		for len(page) < o.size {
			line, e := reader.ReadBytes('\n')
			if e == io.EOF && len(line) == 0 {
				break
			}
			if e != nil {
				return e
			}
			var row sourceRow
			if err = json.Unmarshal(line, &row.value); err != nil {
				return err
			}
			row.bytes = int64(len(line))
			page = append(page, row)
		}
		if len(page) == 0 {
			c.Done = true
			if err = save(o.path, &c); err != nil {
				return err
			}
			break
		}
		if err = deliver(ctx, client, o.path, &c, m.Items, page, report); err != nil {
			return fmt.Errorf("interval [%d,%d), confirmed through row %d: %w", c.From, c.Till, c.Row, err)
		}
	}
	fmt.Printf("rows=%d stored=%d skipped=%d rejected=%d interval=[%d,%d)\n", c.Row, c.Stored, c.Skipped, c.Rejected, c.From, c.Till)
	if c.Rejected != 0 {
		return errors.New("import completed with rejected records; see checkpoint report")
	}
	return nil
}

func openJob(ctx context.Context, o options, db *zabbix.DB, source, mh, target, destination string) (checkpoint, error) {
	c, err := readCheckpoint(o.path)
	if errors.Is(err, os.ErrNotExist) {
		till := o.till
		if till == 0 {
			till = time.Now().Unix()
		}
		if till <= o.from {
			return c, errors.New("empty history interval")
		}
		c = checkpoint{Version: 1, Operation: rand.Text(), Source: source, MappingHash: mh, Target: target, Destination: destination, From: o.from, Till: till}
		err = atomicFile(snapshotPath(o.path, c), func(f *os.File) error {
			h := sha256.New()
			w := bufio.NewWriter(io.MultiWriter(f, h))
			if err := db.Export(ctx, c.From, c.Till, w); err != nil {
				return err
			}
			if err := w.Flush(); err != nil {
				return err
			}
			c.SnapshotHash = hex.EncodeToString(h.Sum(nil))
			return nil
		})
		if err != nil {
			return c, err
		}
		if err = save(o.path, &c); err != nil {
			return c, err
		}
	} else if err != nil {
		return c, err
	}
	if c.Version != 1 || c.Source != source || c.Target != target || c.Destination != destination || c.MappingHash != mh || c.From != o.from || (o.till != 0 && c.Till != o.till) {
		return c, errors.New("checkpoint version, source, destination, mapping or interval changed")
	}
	return c, nil
}

type sourceRow struct {
	value zabbix.ZHistory
	bytes int64
}

func deliver(ctx context.Context, client *omny.Client, path string, c *checkpoint, m map[uint64]uint64, page []sourceRow, report *os.File) error {
	var batch []omny.HistoryValue
	var sent []int
	outcomes := make([]protocol.SampleResult, len(page))
	for i, row := range page {
		v := row.value
		id, ok := m[v.ItemID]
		switch {
		case !ok:
			outcomes[i] = protocol.SampleResult{Status: "skipped", Reason: "missing_mapping"}
		case v.Clock <= 0:
			outcomes[i] = protocol.SampleResult{Status: "rejected", Reason: "invalid_clock"}
		default:
			batch = append(batch, omny.HistoryValue{SampleID: fmt.Sprintf("%s-%d", c.Operation, c.Row+int64(i)+1), ItemID: id, Clock: v.Clock, NS: v.NS, ValueType: v.ValueType, Value: v.Value})
			sent = append(sent, i)
		}
	}
	if len(batch) > 0 {
		results, err := client.ImportHistory(ctx, c.Destination, batch[0].SampleID, batch)
		if err != nil {
			return err
		}
		for i, r := range results {
			outcomes[sent[i]] = r
		}
	}
	var pending error
	next := *c
	for i, r := range page {
		v := r.value
		result := outcomes[i]
		reason := ""
		switch result.Status {
		case "stored":
			next.Stored++
		case "skipped":
			reason = result.Reason
			next.Skipped++
		case "rejected":
			reason = "rejected:" + result.Reason
			next.Rejected++
		default:
			pending = fmt.Errorf("unconfirmed sample %s (%s)", result.SampleID, result.Status)
		}
		if pending != nil {
			break
		}
		next.Row++
		next.Offset += r.bytes
		next.Last = &v
		if reason != "" {
			if err := json.NewEncoder(report).Encode(map[string]any{"row": next.Row, "itemid": v.ItemID, "clock": v.Clock, "ns": v.NS, "value_type": v.ValueType, "reason": reason}); err != nil {
				return err
			}
		}
	}
	if next.Row != c.Row {
		pos, err := report.Seek(0, io.SeekCurrent)
		if err != nil {
			return err
		}
		if pos != c.ReportOffset {
			if err = report.Sync(); err != nil {
				return err
			}
		}
		next.ReportOffset = pos
		if err = save(path, &next); err != nil {
			return err
		}
		*c = next
	}
	return pending
}
