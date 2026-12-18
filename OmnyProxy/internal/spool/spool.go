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
	logACKReserve int64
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

type segmentWriter struct {
	active segmentFile
	open   segment
}

type Spool struct {
	mu             sync.Mutex
	dir            string
	limit, used    int64
	logACKReserve  int64
	seq, last      uint64
	metrics, logs  segmentWriter
	closed         map[uint64]segment
	lock           *os.File
	fault          error
	applyFault     error
	blockedSegment uint64
	readFault      bool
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

func (s *Spool) rotate(w *segmentWriter) error {
	if w.active == nil {
		return nil
	}
	if err := w.active.Sync(); err != nil {
		return err
	}
	if err := w.active.Close(); err != nil {
		return err
	}
	w.active = nil
	id := w.open.id
	if err := os.Rename(s.path(id, "open"), s.path(id, "seg")); err != nil {
		return err
	}
	if err := durable.SyncDir(s.dir); err != nil {
		return err
	}
	s.closed[id] = w.open
	w.open = segment{}
	return nil
}

// A new journal needs the checkpoint wrapper, a 64-digit SHA-256 digest,
// the offsets object and the newline written by json.Encoder.
const firstACKOverhead = len(`{"Digest":"","Offsets":{}}`) + sha256.Size*2 + 1

// Reserve only future growth. Existing journal bytes are already in s.used.
func logACKGrowth(offset int64, sampleID string, first bool) int64 {
	encoded, _ := json.Marshal(sampleID)
	size := len(strconv.FormatInt(offset, 10)) + len(`"":`) + len(encoded)
	if first {
		return int64(size + firstACKOverhead)
	}
	return int64(size + 1) // comma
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
	// Separate writers let a completed metric segment release both its
	// frames and its ACK journal even when logs remain queued indefinitely.
	w := &s.metrics
	if e.Log != nil {
		w = &s.logs
	}
	size := int64(len(frame))
	rotate := w.open.bytes+size > maxSegment || w.open.count >= maxCount
	limit := s.admissionLimit()
	var growth int64
	if e.Log != nil {
		limit -= (limit + 3) / 4
		offset := w.open.bytes
		if rotate {
			offset = 0
		}
		growth = logACKGrowth(offset, e.Value.SampleID, offset == 0)
	}
	if size+growth > limit-s.used-s.logACKReserve {
		return errors.New("spool quota exceeded")
	}
	if rotate {
		if err = s.rotate(w); err != nil {
			s.fault = err
			return err
		}
	}
	if w.active == nil {
		s.seq = max(s.seq+1, uint64(time.Now().UnixNano()))
		w.open = segment{id: s.seq, oldest: e.Enqueued}
		w.active, err = os.OpenFile(s.path(s.seq, "open"), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
		if err != nil {
			return err
		}
		if err = durable.SyncDir(s.dir); err != nil {
			s.fault = err
			return err
		}
	}
	n, err := w.active.WriteAt(frame, w.open.bytes)
	if err == nil && n != len(frame) {
		err = io.ErrShortWrite
	}
	if err == nil {
		err = w.active.Sync()
	}
	if err != nil {
		if rollback := w.active.Truncate(w.open.bytes); rollback != nil {
			s.fault = rollback
		} else if rollback = w.active.Sync(); rollback != nil {
			s.fault = rollback
		}
		return err
	}
	w.open.bytes += int64(n)
	w.open.count++
	w.open.logACKReserve += growth
	s.logACKReserve += growth
	s.used += int64(n)
	return nil
}

// readFailure marks an error before any filesystem recovery or ACK mutation.
type readFailure struct{ error }

func (e readFailure) Unwrap() error { return e.error }

func (s *Spool) ack(id uint64) (map[int64]string, error) {
	m := make(map[int64]string)
	b, err := os.ReadFile(s.path(id, "ack"))
	if errors.Is(err, os.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return nil, readFailure{err}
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
		return nil, readFailure{err}
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, readFailure{err}
	}
	ack, err := s.ack(id)
	if err != nil {
		return nil, err
	}
	records, broken, err := scan(f, info.Size())
	if err != nil {
		return nil, readFailure{err}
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
		if r.Entry.Log != nil {
			meta.logACKReserve += logACKGrowth(r.Offset, r.Entry.Value.SampleID, len(ack) == 0 && meta.logACKReserve == 0)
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
		s.logACKReserve -= s.closed[id].logACKReserve
		delete(s.closed, id)
		return nil, s.finishRemoval(id)
	}
	s.logACKReserve += meta.logACKReserve - s.closed[id].logACKReserve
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

// NextUnseen advances the round-robin cursor only for a segment the caller can process.
func (s *Spool) NextUnseen(seen map[uint64]bool) (*Batch, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, err := s.nextAfter(s.last, seen)
	if b != nil {
		s.last = b.Segment
	}
	return b, err
}

// NextAfter walks the same spool with a separate cursor for log delivery.
func (s *Spool) NextAfter(after uint64, seen map[uint64]bool) (*Batch, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.nextAfter(after, seen)
}

func (s *Spool) nextAfter(after uint64, seen map[uint64]bool) (*Batch, error) {
	if s.fault != nil {
		return nil, s.fault
	}
	for _, w := range []*segmentWriter{&s.metrics, &s.logs} {
		if err := s.rotate(w); err != nil {
			s.fault = err
			return nil, err
		}
	}
	if _, exists := s.closed[s.blockedSegment]; s.applyFault != nil && !exists {
		if err := s.finishRemoval(s.blockedSegment); err != nil {
			return nil, err
		}
		if err := s.measure(); err != nil {
			return nil, err
		}
		s.applyFault, s.readFault = nil, false
	}
	var ids []uint64
	for id := range s.closed {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	start := sort.Search(len(ids), func(i int) bool { return ids[i] > after })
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
			if s.applyFault == nil || s.readFault {
				s.applyFault, s.blockedSegment = err, id
				var read readFailure
				s.readFault = errors.As(err, &read)
			}
			return nil, err
		}
		recoveredRead := s.applyFault != nil && s.readFault && id == s.blockedSegment
		if len(rs) == 0 || recoveredRead {
			if err := s.measure(); err != nil {
				if s.applyFault == nil || s.readFault {
					s.blockedSegment, s.applyFault, s.readFault = id, err, recoveredRead
				}
				return nil, err
			}
			if id == s.blockedSegment {
				s.applyFault, s.readFault = nil, false
			}
		}
		if len(rs) == 0 {
			continue
		}
		b := &Batch{Segment: id}
		// Legacy segments may contain both receivers' records with the same ID.
		type deliveryKey struct {
			id   string
			logs bool
		}
		seen := make(map[deliveryKey]bool)
		for _, r := range rs {
			key := deliveryKey{r.Entry.Value.SampleID, r.Entry.Log != nil}
			if seen[key] {
				continue
			}
			seen[key] = true
			b.add(r)
		}
		b.seal()
		return b, nil
	}
	return nil, nil
}

type Applied struct {
	Stored, Rejected, Pending int
}

func (s *Spool) ApplyResults(b *Batch, response *pb.SendDataResponse) (applied Applied, failure error) {
	ids := make([]string, 0, len(b.records))
	for _, r := range b.records {
		ids = append(ids, r.Entry.Value.SampleID)
	}
	results, err := proxyack.Validate(b.ID, ids, response)
	if err != nil {
		return Applied{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.closed[b.Segment]; !ok {
		return applied, nil
	}
	changed := false
	defer func() {
		if failure != nil {
			var read readFailure
			readOnly := !changed && errors.As(failure, &read)
			if s.applyFault == nil || s.readFault || !readOnly {
				s.blockedSegment, s.applyFault, s.readFault = b.Segment, failure, readOnly
			}
		} else if changed && s.blockedSegment == b.Segment {
			s.applyFault, s.readFault = nil, false
		}
	}()
	ack, err := s.ack(b.Segment)
	if err != nil {
		return Applied{}, err
	}
	for _, r := range b.records {
		result := results[r.Entry.Value.SampleID]
		if ack[r.Offset] == r.Entry.Value.SampleID {
			continue
		}
		if result == nil {
			applied.Pending++
			continue
		}
		switch result.Status {
		case pb.SampleResult_stored:
			applied.Stored++
		case pb.SampleResult_rejected:
			applied.Rejected++
			path := s.path(b.Segment, fmt.Sprintf("%d.reject", r.Offset))
			if _, err = os.Stat(path); errors.Is(err, os.ErrNotExist) {
				payload, err := json.Marshal(struct {
					Reason string
					Raw    []byte
				}{result.Reason, r.Raw})
				if err != nil {
					return Applied{}, err
				}
				if s.used+int64(len(payload))+8192 > s.limit {
					return Applied{}, errors.New("rejection exceeds spool quota")
				}
				err = durable.Replace(path, func(w io.Writer) error { _, err := w.Write(payload); return err })
				if err == nil {
					s.used += int64(len(payload))
				}
				if err != nil {
					return Applied{}, err
				}
				s.rejected++
			} else if err != nil {
				return Applied{}, err
			}
		default:
			applied.Pending++
			continue
		}
		ack[r.Offset] = r.Entry.Value.SampleID
		changed = true
	}
	if !changed {
		return applied, nil
	}
	if err = s.saveAck(b.Segment, ack); err != nil {
		return Applied{}, err
	}
	if _, err = s.load(b.Segment); err != nil {
		return Applied{}, err
	}
	if err := s.measure(); err != nil {
		return Applied{}, err
	}
	return applied, nil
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
	add(s.metrics.open)
	add(s.logs.open)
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
	if s.used+s.logACKReserve >= s.admissionLimit() {
		return errors.New("spool quota exceeded")
	}
	return durable.SyncDir(s.dir)
}

func (s *Spool) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var err error
	for _, w := range []*segmentWriter{&s.metrics, &s.logs} {
		if w.active != nil {
			err = errors.Join(err, w.active.Close())
			w.active = nil
		}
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
		part.add(r)
	}
	for _, part := range parts {
		part.seal()
	}
	return parts
}

func (b *Batch) add(r record) {
	b.records = append(b.records, r)
	b.Entries = append(b.Entries, r.Entry)
}

func (b *Batch) seal() {
	h := sha256.New()
	fmt.Fprintf(h, "%d/", b.Segment)
	for _, r := range b.records {
		fmt.Fprintf(h, "%d/", r.Offset)
	}
	b.ID = fmt.Sprintf("%x", h.Sum(nil))
}

// IsLogs distinguishes the homogeneous parts returned by Routes.
func (b *Batch) IsLogs() bool {
	return b.Entries[0].Log != nil
}
