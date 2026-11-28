package main

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"omny.dev/proxy/internal/durable"
	"omny.dev/proxy/internal/model"
	"omny.dev/proxy/internal/spool"
)

type decision struct {
	Offset                           int64
	Index                            int
	Host, Key, ConfigID, Disposition string
	HostID, ItemID                   uint64
}

type operation struct{ SHA256, OperationID string }
type manifest struct {
	operation
	Decisions []decision
}

type summary struct{ Values, DamagedLines, MissingTime, Unresolved, AlreadyStored, Eligible, Imported, PreviouslyImported int }

// Привязка переноса к архиву и постоянному номеру операции на томе.
func loadOperation(path, digest string) (operation, error) {
	var op operation
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		op = operation{digest, model.NewID()}
		err = durable.Replace(path, func(w io.Writer) error { return json.NewEncoder(w).Encode(op) })
		return op, err
	}
	if err != nil {
		return op, err
	}
	if err = json.Unmarshal(b, &op); err != nil {
		return op, err
	}
	if op.SHA256 != digest || len(op.OperationID) != 36 {
		return op, errors.New("legacy operation does not match archived source")
	}
	return op, nil
}

func run(path, mapping string, apply bool, limit int64, out io.Writer) error {
	s, err := spool.Open(path, limit)
	if err != nil {
		return err
	}
	defer s.Close()
	src, err := os.Open(path + ".legacy")
	if err != nil {
		return err
	}
	defer src.Close()
	h := sha256.New()
	if _, err = io.Copy(h, src); err != nil {
		return err
	}
	digest := hex.EncodeToString(h.Sum(nil))
	if _, err = src.Seek(0, io.SeekStart); err != nil {
		return err
	}
	op, err := loadOperation(path+".legacy.operation", digest)
	if err != nil {
		return err
	}
	decisions := make(map[[2]int64]decision)
	if mapping != "" {
		b, err := os.ReadFile(mapping)
		if err != nil {
			return err
		}
		var m manifest
		if err = json.Unmarshal(b, &m); err != nil {
			return err
		}
		if m.operation != op {
			return errors.New("manifest digest mismatch")
		}
		for _, d := range m.Decisions {
			k := [2]int64{d.Offset, int64(d.Index)}
			if _, ok := decisions[k]; ok {
				return errors.New("duplicate mapping")
			}
			decisions[k] = d
		}
	} else if apply {
		return errors.New("apply requires a reviewed manifest")
	}
	writer := json.NewEncoder(out)
	if err := writer.Encode(op); err != nil {
		return err
	}
	var counts summary
	var offset int64
	reader := bufio.NewReaderSize(src, 4<<20)
	for {
		line, err := reader.ReadSlice('\n')
		if err != nil && err != io.EOF && err != bufio.ErrBufferFull {
			return err
		}
		if len(line) == 0 {
			break
		}
		start := offset
		offset += int64(len(line))
		var row struct {
			Host   string
			Values []model.Value
		}
		damaged := err == bufio.ErrBufferFull
		for err == bufio.ErrBufferFull {
			line, err = reader.ReadSlice('\n')
			offset += int64(len(line))
		}
		if err != nil && err != io.EOF {
			return err
		}
		if damaged || json.Unmarshal(line, &row) != nil || row.Host == "" || row.Values == nil {
			counts.DamagedLines++
			if err := writer.Encode(map[string]any{"offset": start, "status": "damaged_line"}); err != nil {
				return err
			}
			continue
		}
		for i, v := range row.Values {
			counts.Values++
			k := [2]int64{start, int64(i)}
			d, ok := decisions[k]
			delete(decisions, k)
			status := "unresolved"
			hash := sha256.Sum256([]byte(fmt.Sprintf("omny-legacy/%s/%d/%d", op.OperationID, start, i)))
			var uuid [16]byte
			copy(uuid[:], hash[:])
			uuid[6] = uuid[6]&15 | 128
			uuid[8] = uuid[8]&63 | 128
			v.SampleID = model.UUID(uuid)
			switch {
			case v.Clock <= 0 || v.NS < 0 || v.NS >= 1e9:
				counts.MissingTime++
				status = "missing_time"
			case !ok || d.Host != row.Host || d.Key != v.Key || v.Key == "":
				counts.Unresolved++
			case d.Disposition == "stored":
				counts.AlreadyStored++
				status = "already_stored"
			case d.Disposition == "import" && d.ConfigID != "" && d.HostID != 0 && d.ItemID != 0:
				counts.Eligible++
				status = "eligible"
				if apply {
					v.ItemID = d.ItemID
					fresh, err := s.Import(model.Entry{Host: d.Host, HostID: d.HostID, ConfigID: d.ConfigID, Value: v})
					if err != nil {
						return err
					}
					if fresh {
						counts.Imported++
						status = "imported"
					} else {
						counts.PreviouslyImported++
						status = "previously_imported"
					}
				}
			default:
				counts.Unresolved++
			}
			if err := writer.Encode(map[string]any{"offset": start, "index": i, "host": row.Host, "key": v.Key, "clock": v.Clock, "sample_id": v.SampleID, "status": status}); err != nil {
				return err
			}
		}
	}
	if len(decisions) > 0 {
		return errors.New("manifest contains positions absent from archive")
	}
	return writer.Encode(counts)
}

func main() {
	path := flag.String("spool", "spool.dat", "path to original spool")
	mapping := flag.String("manifest", "", "reviewed JSON mapping")
	apply := flag.Bool("apply", false, "enqueue reviewed values")
	mb := flag.Int64("max-size-mb", 1024, "configured spool quota")
	flag.Parse()
	if err := run(*path, *mapping, *apply, *mb<<20, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
