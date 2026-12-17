package spool

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"omny.dev/proxy/internal/durable"
	"omny.dev/proxy/internal/model"
)

// Сохранение исходного spool перед первым запуском сегментной очереди.
func archive(path string) error {
	src, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer src.Close()
	backup := path + ".legacy"
	if _, err = os.Stat(backup); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return durable.Replace(backup, func(w io.Writer) error {
		_, err := io.Copy(w, src)
		if err == nil {
			err = w.(*os.File).Chmod(0400)
		}
		return err
	})
}

// Завершение переноса между публикацией сегмента и фиксацией результата.
func (s *Spool) finishImports() error {
	intents, err := filepath.Glob(filepath.Join(s.dir, "import-*.intent"))
	if err != nil {
		return err
	}
	for _, p := range intents {
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		number, _, _ := strings.Cut(string(b), " ")
		id, err := strconv.ParseUint(number, 10, 64)
		if err != nil {
			return err
		}
		if _, err = os.Stat(s.path(id, "seg")); err == nil {
			err = os.Rename(p, strings.TrimSuffix(p, ".intent")+".done")
		} else if errors.Is(err, os.ErrNotExist) {
			err = os.Remove(p)
		}
		if err != nil {
			return err
		}
	}
	return durable.SyncDir(s.dir)
}

func (s *Spool) Import(e model.Entry) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sum := sha256.Sum256([]byte(e.Value.SampleID))
	base := filepath.Join(s.dir, "import-"+hex.EncodeToString(sum[:]))
	source, err := json.Marshal(e)
	if err != nil {
		return false, err
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(source))
	if mark, err := os.ReadFile(base + ".done"); err == nil {
		_, recorded, _ := strings.Cut(string(mark), " ")
		if recorded != digest {
			return false, errors.New("imported address or payload changed")
		}
		return false, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	e.Enqueued = time.Now().Unix()
	frame, err := encode(e)
	if err != nil {
		return false, err
	}
	if int64(len(frame))+128 > s.admissionLimit()-s.used-s.logACKReserve {
		return false, errors.New("spool quota exceeded")
	}
	s.seq = max(s.seq+1, uint64(time.Now().UnixNano()))
	id := s.seq
	mark := fmt.Sprintf("%d %s", id, digest)
	err = durable.Replace(base+".intent", func(w io.Writer) error { _, err := io.WriteString(w, mark); return err })
	if err != nil {
		return false, err
	}
	err = durable.Replace(s.path(id, "seg"), func(w io.Writer) error { _, err := w.Write(frame); return err })
	if err != nil {
		return false, err
	}
	if err = os.Rename(base+".intent", base+".done"); err != nil {
		return false, err
	}
	if err = durable.SyncDir(s.dir); err != nil {
		return false, err
	}
	s.closed[id] = segment{id: id, count: 1, bytes: int64(len(frame)), oldest: e.Enqueued}
	s.used += int64(len(frame) + len(mark))
	return true, nil
}
