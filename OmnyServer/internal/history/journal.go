package history

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"

	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"omny.dev/server/internal/model"
	"omny.dev/server/internal/store"
)

// Дисковый журнал пассивного poller. Имя файла сохраняет ID до подтверждения партии.
type Journal struct {
	dir     string
	writer  *Writer
	pending atomic.Uint64
	wake    chan struct{}
}

func OpenJournal(dir string, w *Writer) (*Journal, error) {
	if err := os.MkdirAll(filepath.Join(dir, "rejected"), 0700); err != nil {
		return nil, err
	}
	return &Journal{dir: dir, writer: w, wake: make(chan struct{}, 1)}, nil
}

func syncDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

// Добавление результата опроса через fsync и атомарное переименование.
func (j *Journal) Append(v model.HistoryValue) error {
	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		return err
	}
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(b) > MaxBytes {
		return errors.New("poll result exceeds size limit")
	}
	tmp, err := os.CreateTemp(j.dir, ".pending-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(b)
	if err == nil {
		err = tmp.Sync()
	}
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err = os.Rename(tmp.Name(), filepath.Join(j.dir, hex.EncodeToString(id)+".json")); err != nil {
		return err
	}
	if err = syncDir(j.dir); err != nil {
		return err
	}
	if j.pending.Add(1) >= MaxSamples {
		select {
		case j.wake <- struct{}{}:
		default:
		}
	}
	return nil
}

// Повторное чтение журнала после запуска и сброс по интервалу или размеру партии.
func (j *Journal) Run(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		j.pending.Swap(0)
		if err := j.replay(ctx); err != nil && ctx.Err() == nil {
			j.writer.log.Error().Err(err).Msg("poll journal replay")
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-j.wake:
		}
	}
}

func (j *Journal) replay(ctx context.Context) error {
	if !j.writer.Acquire() {
		return nil
	}
	defer j.writer.Release()
	dir, err := os.Open(j.dir)
	if err != nil {
		return err
	}
	defer dir.Close()
	var samples []store.Sample
	size := 0
	flush := func() error {
		if len(samples) == 0 {
			return nil
		}
		report, err := j.writer.Write(ctx, samples[0].ID, samples)
		if err != nil {
			return err
		}
		unavailable := false
		quarantined := false
		for _, r := range report.Results {
			path := filepath.Join(j.dir, r.SampleID+".json")
			switch r.Status {
			case "stored":
				err = os.Remove(path)
			case "rejected":
				quarantined = true
				err = os.Rename(path, filepath.Join(j.dir, "rejected", filepath.Base(path)))
				j.writer.log.Warn().Str("sample_id", r.SampleID).Str("reason", r.Reason).Msg("poll sample rejected")
			default:
				unavailable = unavailable || r.Reason == "storage_unavailable"
			}
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		if quarantined {
			if err := syncDir(filepath.Join(j.dir, "rejected")); err != nil {
				return err
			}
		}
		if err := syncDir(j.dir); err != nil {
			return err
		}
		if unavailable {
			return errors.New("poll samples pending retry")
		}
		samples = nil
		size = 0
		return nil
	}
	for ctx.Err() == nil {
		entries, err := dir.ReadDir(64)
		if err == io.EOF {
			return flush()
		}
		if err != nil {
			return err
		}
		for _, e := range entries {
			if !e.Type().IsRegular() || !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			path := filepath.Join(j.dir, e.Name())
			info, err := e.Info()
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return err
			}
			if info.Size() > MaxBytes {
				if err := j.quarantine(e.Name(), errors.New("oversized journal file")); err != nil {
					return err
				}
				continue
			}
			b, err := os.ReadFile(path)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return err
			}
			var v model.HistoryValue
			if err = json.Unmarshal(b, &v); err != nil {
				if err := j.quarantine(e.Name(), err); err != nil {
					return err
				}
				continue
			}
			if size+len(b) > MaxBytes || len(samples) >= MaxSamples {
				if err := flush(); err != nil {
					return err
				}
			}
			samples = append(samples, LocalSample("poll", strings.TrimSuffix(e.Name(), ".json"), v))
			size += len(b)
		}
	}
	return ctx.Err()
}

// Сохранение повреждённого файла для разбора с продолжением чтения журнала.
func (j *Journal) quarantine(name string, cause error) error {
	dest := filepath.Join(j.dir, "rejected")
	if err := os.Rename(filepath.Join(j.dir, name), filepath.Join(dest, name)); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	j.writer.log.Error().Err(cause).Str("file", name).Msg("poll journal record quarantined")
	if err := syncDir(dest); err != nil {
		return err
	}
	return syncDir(j.dir)
}
