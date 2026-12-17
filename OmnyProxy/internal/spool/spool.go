package spool

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	pb "omny.dev/proto/proxy/v1"
	"omny.dev/proto/proxyack"
	"omny.dev/proxy/internal/durable"
	"omny.dev/proxy/internal/model"
)

type segment struct {
	id            uint64
	count         int
	bytes, oldest int64
}

type Stats struct {
	Queue        int   `json:"queue"`
	Files        int   `json:"spool_files"`
	Bytes        int64 `json:"spool_bytes"`
	PendingBytes int64 `json:"unconfirmed_bytes"`
	ServiceBytes int64 `json:"service_bytes"`
	Rejected     int   `json:"rejected"`
	Oldest       int64 `json:"oldest_age_sec"`
}

// Файл текущего сегмента с поадресной записью и откатом незавершённого фрейма.
type segmentFile interface {
	io.WriterAt
	Sync() error
	Truncate(int64) error
	Close() error
}

type Spool struct {
	mu             sync.Mutex
	dir            string
	limit, used    int64
	seq, last      uint64
	active         segmentFile
	open           segment
	closed         map[uint64]segment
	lock           *os.File
	fault          error
	applyFault     error
	blockedSegment uint64
	rejected       int
}

type checkpoint struct {
	Digest  string
	Offsets json.RawMessage
}

type Batch struct {
	Segment uint64
	ID      string
	Entries []model.Entry
	records []record
}

func Open(path string, limit int64) (*Spool, error) {
	dir := path + ".segments"
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	if err := durable.SyncDir(filepath.Dir(dir)); err != nil {
		return nil, err
	}
	lock, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		lock.Close()
		return nil, err
	}
	s := &Spool{dir: dir, limit: limit, closed: make(map[uint64]segment), lock: lock}
	if err = archive(path); err != nil {
		s.Close()
		return nil, err
	}
	if err = s.finishImports(); err != nil {
		s.Close()
		return nil, err
	}
	if err = s.recover(); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

// Привязка тома к постоянному имени прокси и адресу его сервера.
func (s *Spool) Bind(name, server string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	path := filepath.Join(s.dir, "owner")
	type owner struct{ Name, Server string }
	want := owner{name, server}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		if err = durable.Replace(path, func(w io.Writer) error { return json.NewEncoder(w).Encode(want) }); err != nil {
			return err
		}
		return s.measure()
	}
	if err != nil {
		return err
	}
	var actual owner
	if json.Unmarshal(raw, &actual) != nil || actual != want {
		return errors.New("spool belongs to another proxy or server")
	}
	return nil
}

func (s *Spool) path(id uint64, ext string) string {
	return filepath.Join(s.dir, fmt.Sprintf("%020d.%s", id, ext))
}

func (s *Spool) recover() error {
	names, err := os.ReadDir(s.dir)
	if err != nil {
		return err
	}
	for _, n := range names {
		name := n.Name()
		p := filepath.Join(s.dir, name)
		if strings.HasPrefix(name, ".write-") {
			if err = os.Remove(p); err != nil {
				return err
			}
			continue
		}
		if strings.HasSuffix(name, ".open") {
			if err = os.Rename(p, strings.TrimSuffix(p, ".open")+".seg"); err != nil {
				return err
			}
		}
	}
	if err = durable.SyncDir(s.dir); err != nil {
		return err
	}
	names, err = os.ReadDir(s.dir)
	if err != nil {
		return err
	}
	for _, n := range names {
		name := n.Name()
		idText, ext, _ := strings.Cut(name, ".")
		id, _ := strconv.ParseUint(idText, 10, 64)
		if id > s.seq {
			s.seq = id
		}
		if ext == "seg" {
			if _, err = s.load(id); err != nil {
				return err
			}
		}
		if ext == "ack" {
			if _, err = os.Stat(s.path(id, "seg")); errors.Is(err, os.ErrNotExist) {
				if err = os.Remove(s.path(id, "ack")); err != nil {
					return err
				}
			}
		}
	}
	return s.measure()
}

func (s *Spool) measure() error {
	files, err := os.ReadDir(s.dir)
	if err != nil {
		return err
	}
	var used int64
	rejected := 0
	for _, f := range files {
		info, err := f.Info()
		if err != nil {
			return err
		}
		used += info.Size()
		if strings.HasSuffix(f.Name(), ".reject") || strings.HasSuffix(f.Name(), ".damage") {
			rejected++
		}
	}
	s.used = used
	s.rejected = rejected
	return nil
}

func (s *Spool) rotate() error {
	if s.active == nil {
		return nil
	}
	if err := s.active.Sync(); err != nil {
		return err
	}
	if err := s.active.Close(); err != nil {
		return err
	}
	s.active = nil
	id := s.open.id
	if err := os.Rename(s.path(id, "open"), s.path(id, "seg")); err != nil {
		return err
	}
	if err := durable.SyncDir(s.dir); err != nil {
		return err
	}
	s.closed[id] = s.open
	s.open = segment{}
	return nil
}

func (s *Spool) Append(e model.Entry) error {
	if e.Enqueued == 0 {
		e.Enqueued = time.Now().Unix()
	}
	frame, err := encode(e)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fault != nil {
		return s.fault
	}
	if s.applyFault != nil {
		return s.applyFault
	}
	limit := s.admissionLimit()
	if e.Log != nil {
		// Leave a quarter of the admission budget for metrics. Use physical
		// usage, as partially acknowledged segments still occupy disk.
		limit -= (limit + 3) / 4
	}
	if int64(len(frame)) > limit-s.used {
		return errors.New("spool quota exceeded")
	}
	if s.open.bytes+int64(len(frame)) > maxSegment || s.open.count >= maxCount {
		if err = s.rotate(); err != nil {
			s.fault = err
			return err
		}
	}
	if s.active == nil {
		s.seq = max(s.seq+1, uint64(time.Now().UnixNano()))
		s.open = segment{id: s.seq, oldest: e.Enqueued}
		s.active, err = os.OpenFile(s.path(s.seq, "open"), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
		if err != nil {
			return err
		}
		if err = durable.SyncDir(s.dir); err != nil {
			s.fault = err
			return err
		}
	}
	n, err := s.active.WriteAt(frame, s.open.bytes)
	if err == nil && n != len(frame) {
		err = io.ErrShortWrite
	}
	if err == nil {
		err = s.active.Sync()
	}
	if err != nil {
		if rollback := s.active.Truncate(s.open.bytes); rollback != nil {
			s.fault = rollback
		} else if rollback = s.active.Sync(); rollback != nil {
			s.fault = rollback
		}
		return err
	}
	s.open.bytes += int64(n)
	s.open.count++
	s.used += int64(n)
	return nil
}

func (s *Spool) ack(id uint64) (map[int64]string, error) {
	m := make(map[int64]string)
	b, err := os.ReadFile(s.path(id, "ack"))
	if errors.Is(err, os.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return nil, err
	}
	var saved checkpoint
	if json.Unmarshal(b, &saved) == nil && saved.Digest == fmt.Sprintf("%x", sha256.Sum256(saved.Offsets)) && json.Unmarshal(saved.Offsets, &m) == nil && m != nil {
		return m, nil
	}
	quarantine := s.path(id, fmt.Sprintf("ack-%x.damage", sha256.Sum256(b)))
	if err = os.Rename(s.path(id, "ack"), quarantine); err != nil {
		return nil, err
	}
	return make(map[int64]string), durable.SyncDir(s.dir)
}

func (s *Spool) load(id uint64) ([]record, error) {
	f, err := os.Open(s.path(id, "seg"))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	ack, err := s.ack(id)
	if err != nil {
		return nil, err
	}
	records, broken, err := scan(f, info.Size())
	if err != nil {
		return nil, err
	}
	for _, d := range broken {
		path := s.path(id, fmt.Sprintf("%d-%d.%s.damage", d.start, d.end, d.reason))
		if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
			if err = durable.Replace(path, func(w io.Writer) error {
				_, err := io.CopyN(w, io.NewSectionReader(f, d.start, d.end-d.start), d.end-d.start)
				return err
			}); err != nil {
				return nil, err
			}
			s.rejected++
		} else if err != nil {
			return nil, err
		}
	}
	meta := segment{id: id}
	pending := records[:0]
	for _, r := range records {
		if ack[r.Offset] == r.Entry.Value.SampleID {
			continue
		}
		meta.count++
		meta.bytes += int64(len(r.Raw) + headerSize)
		if meta.oldest == 0 || r.Entry.Enqueued < meta.oldest {
			meta.oldest = r.Entry.Enqueued
		}
		pending = append(pending, r)
	}
	if len(pending) == 0 {
		if err = os.Remove(s.path(id, "seg")); err != nil {
			return nil, err
		}
		delete(s.closed, id)
		return nil, s.finishRemoval(id)
	}
	s.closed[id] = meta
	return pending, nil
}

// Persist the segment unlink before removing its acknowledgment journal.
func (s *Spool) finishRemoval(id uint64) error {
	if err := durable.SyncDir(s.dir); err != nil {
		return err
	}
	if err := os.Remove(s.path(id, "ack")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return durable.SyncDir(s.dir)
}

func (s *Spool) Next() (*Batch, error) {
	return s.NextUnseen(nil)
}

// NextUnseen advances the round-robin cursor only for a segment the caller can process.
func (s *Spool) NextUnseen(seen map[uint64]bool) (*Batch, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fault != nil {
		return nil, s.fault
	}
	if err := s.rotate(); err != nil {
		s.fault = err
		return nil, err
	}
	if _, exists := s.closed[s.blockedSegment]; s.applyFault != nil && !exists {
		if err := s.finishRemoval(s.blockedSegment); err != nil {
			return nil, err
		}
		if err := s.measure(); err != nil {
			return nil, err
		}
		s.applyFault = nil
	}
	var ids []uint64
	for id := range s.closed {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	start := sort.Search(len(ids), func(i int) bool { return ids[i] > s.last })
	if s.applyFault != nil {
		start = sort.Search(len(ids), func(i int) bool { return ids[i] >= s.blockedSegment })
	}
	for i := range ids {
		id := ids[(start+i)%len(ids)]
		if seen[id] {
			continue
		}
		rs, err := s.load(id)
		if err != nil {
			s.applyFault = err
			s.blockedSegment = id
			return nil, err
		}
		if len(rs) == 0 {
			if err := s.measure(); err != nil {
				s.blockedSegment = id
				s.applyFault = err
				return nil, err
			}
			if id == s.blockedSegment {
				s.applyFault = nil
			}
			continue
		}
		b := &Batch{Segment: id}
		seen := make(map[string]bool)
		h := sha256.New()
		fmt.Fprintf(h, "%d/", id)
		for _, r := range rs {
			if seen[r.Entry.Value.SampleID] {
				continue
			}
			seen[r.Entry.Value.SampleID] = true
			b.records = append(b.records, r)
			fmt.Fprintf(h, "%d/", r.Offset)
			b.Entries = append(b.Entries, r.Entry)
		}
		b.ID = fmt.Sprintf("%x", h.Sum(nil))
		s.last = id
		return b, nil
	}
	return nil, nil
}

func (s *Spool) Apply(b *Batch, response *pb.SendDataResponse) (failure error) {
	ids := make([]string, 0, len(b.records))
	for _, r := range b.records {
		ids = append(ids, r.Entry.Value.SampleID)
	}
	results, err := proxyack.Validate(b.ID, ids, response)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.closed[b.Segment]; !ok {
		return nil
	}
	defer func() {
		if failure != nil {
			s.blockedSegment = b.Segment
			s.applyFault = failure
		} else if s.blockedSegment == b.Segment {
			s.applyFault = nil
		}
	}()
	ack, err := s.ack(b.Segment)
	if err != nil {
		return err
	}
	changed := false
	for _, r := range b.records {
		result := results[r.Entry.Value.SampleID]
		if ack[r.Offset] == r.Entry.Value.SampleID || result == nil {
			continue
		}
		switch result.Status {
		case pb.SampleResult_stored:
		case pb.SampleResult_rejected:
			path := s.path(b.Segment, fmt.Sprintf("%d.reject", r.Offset))
			if _, err = os.Stat(path); errors.Is(err, os.ErrNotExist) {
				payload, err := json.Marshal(struct {
					Reason string
					Raw    []byte
				}{result.Reason, r.Raw})
				if err != nil {
					return err
				}
				if s.used+int64(len(payload))+8192 > s.limit {
					return errors.New("rejection exceeds spool quota")
				}
				err = durable.Replace(path, func(w io.Writer) error { _, err := w.Write(payload); return err })
				if err == nil {
					s.used += int64(len(payload))
				}
				if err != nil {
					return err
				}
				s.rejected++
			} else if err != nil {
				return err
			}
		default:
			continue
		}
		ack[r.Offset] = r.Entry.Value.SampleID
		changed = true
	}
	if !changed {
		return nil
	}
	if err = s.saveAck(b.Segment, ack); err != nil {
		return err
	}
	if _, err = s.load(b.Segment); err != nil {
		return err
	}
	return s.measure()
}

func (s *Spool) Stats() Stats {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := Stats{Bytes: s.used, Rejected: s.rejected}
	var oldest int64
	add := func(v segment) {
		if v.count == 0 {
			return
		}
		st.Files++
		st.Queue += v.count
		st.PendingBytes += v.bytes
		if oldest == 0 || v.oldest < oldest {
			oldest = v.oldest
		}
	}
	add(s.open)
	for _, v := range s.closed {
		add(v)
	}
	if oldest != 0 {
		st.Oldest = max(0, time.Now().Unix()-oldest)
	}
	st.ServiceBytes = st.Bytes - st.PendingBytes
	return st
}

// Incoming records may occupy one third of the quota. The remaining space
// allows ACK journals and rejected records to be written during delivery.
func (s *Spool) admissionLimit() int64 {
	return s.limit / 3
}

func (s *Spool) Writable() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fault != nil {
		return s.fault
	}
	if s.applyFault != nil {
		return s.applyFault
	}
	if s.used >= s.admissionLimit() {
		return errors.New("spool quota exceeded")
	}
	return durable.SyncDir(s.dir)
}

func (s *Spool) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var err error
	if s.active != nil {
		err = s.active.Close()
	}
	if s.lock != nil {
		err = errors.Join(err, s.lock.Close())
		s.lock = nil
	}
	s.fault = os.ErrClosed
	return err
}

// Публикация контрольной суммы и подтверждённых смещений одним переименованием.
func (s *Spool) saveAck(id uint64, ack map[int64]string) error {
	raw, err := json.Marshal(ack)
	if err != nil {
		return err
	}
	return durable.Replace(s.path(id, "ack"), func(w io.Writer) error {
		return json.NewEncoder(w).Encode(checkpoint{fmt.Sprintf("%x", sha256.Sum256(raw)), raw})
	})
}

// Routes splits a sealed segment by destination and historical log assignment.
// Each subset keeps its exact disk offsets for independent acknowledgement.
func (b *Batch) Routes() []*Batch {
	type group struct {
		host   string
		id     uint64
		config string
		log    bool
	}
	groups := make(map[group]*Batch)
	var parts []*Batch
	for _, r := range b.records {
		e := r.Entry
		k := group{}
		if e.Log != nil {
			k = group{e.Host, e.HostID, e.ConfigID, true}
		}
		part := groups[k]
		if part == nil {
			part = &Batch{Segment: b.Segment}
			groups[k] = part
			if k.log {
				parts = append(parts, part)
			} else {
				parts = append([]*Batch{part}, parts...)
			}
		}
		part.records = append(part.records, r)
		part.Entries = append(part.Entries, e)
	}
	for _, part := range parts {
		h := sha256.New()
		fmt.Fprintf(h, "%d/", b.Segment)
		for _, r := range part.records {
			fmt.Fprintf(h, "%d/", r.Offset)
		}
		part.ID = fmt.Sprintf("%x", h.Sum(nil))
	}
	return parts
}
