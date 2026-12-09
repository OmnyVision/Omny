package spool

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"omny.dev/pkg/protocol"
	pb "omny.dev/proto/proxy/v1"
	"omny.dev/proxy/internal/model"
)

func entry(id string) model.Entry {
	return model.Entry{Host: "vm", HostID: 1, ConfigID: "config", Value: model.Value{ItemID: 2, Key: "key", Clock: 100, SampleID: id}}
}

func openTest(t *testing.T, path string) *Spool {
	t.Helper()
	s, err := Open(path, 8<<20)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func add(t *testing.T, s *Spool, e model.Entry) {
	t.Helper()
	if err := s.Append(e); err != nil {
		t.Fatal(err)
	}
}

func next(t *testing.T, s *Spool) *Batch {
	t.Helper()
	b, err := s.Next()
	if err != nil || b == nil {
		t.Fatalf("next: %v %v", b, err)
	}
	return b
}

func TestDelayedPartialAck(t *testing.T) {
	path := filepath.Join(t.TempDir(), "spool")
	s := openTest(t, path)
	for _, id := range []string{"A", "B", "R"} {
		add(t, s, entry(id))
	}
	sent := make(chan *Batch)
	reply := make(chan *pb.SendDataResponse)
	done := make(chan error)
	go func() {
		b, err := s.Next()
		sent <- b
		if err == nil {
			err = s.Apply(b, <-reply)
		}
		done <- err
	}()
	b := <-sent
	add(t, s, entry("C"))
	reply <- &pb.SendDataResponse{BatchId: b.ID, Results: []*pb.SampleResult{{SampleId: "A", Status: pb.SampleResult_stored}, {SampleId: "R", Status: pb.SampleResult_rejected, Reason: "bad_value"}}}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	s.Close()
	s = openTest(t, path)
	defer s.Close()
	if st := s.Stats(); st.Queue != 2 || st.Rejected != 1 {
		t.Fatal(st)
	}
	for _, id := range []string{"B", "C"} {
		b := next(t, s)
		if len(b.Entries) != 1 || b.Entries[0].Value.SampleID != id {
			t.Fatal(b)
		}
		if err := s.Apply(b, &pb.SendDataResponse{BatchId: b.ID, Results: []*pb.SampleResult{{SampleId: id, Status: pb.SampleResult_stored}}}); err != nil {
			t.Fatal(err)
		}
	}
	if s.Stats().Queue != 0 {
		t.Fatal(s.Stats())
	}
}

func TestDamageAndTornTail(t *testing.T) {
	path := filepath.Join(t.TempDir(), "spool")
	s := openTest(t, path)
	e := entry("large")
	e.Value.Value = strings.Repeat("z", 70000)
	add(t, s, e)
	offset := s.open.bytes
	add(t, s, entry("bad"))
	add(t, s, entry("last"))
	if _, err := s.active.WriteAt([]byte("!"), offset+headerSize); err != nil {
		t.Fatal(err)
	}
	if _, err := s.active.WriteAt([]byte("tail"), s.open.bytes); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s = openTest(t, path)
	defer s.Close()
	b := next(t, s)
	if len(b.Entries) != 2 || b.Entries[0].Value.Value != e.Value.Value || s.Stats().Rejected != 2 {
		t.Fatal(s.Stats())
	}
	paths, _ := filepath.Glob(filepath.Join(path+".segments", "*incomplete_header.damage"))
	if len(paths) != 1 {
		t.Fatal(paths)
	}
	data, err := os.ReadFile(paths[0])
	if err != nil || !bytes.Equal(data, []byte("tail")) {
		t.Fatal(err)
	}
}

func TestInvalidAckAndStorageFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "spool")
	s := openTest(t, path)
	defer s.Close()
	add(t, s, entry("A"))
	b := next(t, s)
	ack := &pb.SendDataResponse{BatchId: b.ID, Results: []*pb.SampleResult{{SampleId: "A", Status: pb.SampleResult_stored}, {SampleId: "foreign", Status: pb.SampleResult_stored}}}
	if s.Apply(b, ack) == nil || s.Stats().Queue != 1 {
		t.Fatal("applied invalid ack")
	}
	ack.Results = ack.Results[:1]
	if err := os.Mkdir(s.path(b.Segment, "ack"), 0700); err != nil {
		t.Fatal(err)
	}
	if s.Apply(b, ack) == nil || s.Writable() == nil || s.Append(entry("C")) == nil {
		t.Fatal("service write failure ignored")
	}
	if err := os.Remove(s.path(b.Segment, "ack")); err != nil {
		t.Fatal(err)
	}
	if err := s.Apply(b, ack); err != nil {
		t.Fatal(err)
	}
	s.limit = 64
	if s.Append(entry("C")) == nil {
		t.Fatal("quota ignored")
	}
	if _, err := os.Stat(s.path(b.Segment, "seg")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}

type failingFile struct {
	segmentFile
	mode string
}

func (f failingFile) WriteAt(b []byte, offset int64) (int, error) {
	if f.mode == "short" {
		return f.segmentFile.WriteAt(b[:len(b)/2], offset)
	}
	return f.segmentFile.WriteAt(b, offset)
}

func (f *failingFile) Sync() error {
	if f.mode == "sync" {
		f.mode = ""
		return syscall.ENOSPC
	}
	return f.segmentFile.Sync()
}

func TestAppendRollback(t *testing.T) {
	for _, mode := range []string{"short", "sync"} {
		t.Run(mode, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "spool")
			s := openTest(t, path)
			add(t, s, entry("A"))
			real := s.active
			s.active = &failingFile{real, mode}
			if s.Append(entry("B")) == nil {
				t.Fatal("accepted failed write")
			}
			s.active = real
			add(t, s, entry("C"))
			s.Close()
			s = openTest(t, path)
			defer s.Close()
			b := next(t, s)
			if len(b.Entries) != 2 || b.Entries[0].Value.SampleID != "A" || b.Entries[1].Value.SampleID != "C" {
				t.Fatal(b)
			}
		})
	}
}

// Прерывание дочернего процесса в промежуточных состояниях тома.
func TestCrashBoundaries(t *testing.T) {
	if path := os.Getenv("OMNY_CRASH_TEST_SPOOL"); path != "" {
		stage := os.Getenv("OMNY_CRASH_TEST_STAGE")
		s := openTest(t, path)
		add(t, s, entry("A"))
		id := s.open.id
		switch stage {
		case "torn":
			if _, err := s.active.WriteAt([]byte("tail"), s.open.bytes); err != nil {
				t.Fatal(err)
			}
		case "renamed":
			if err := os.Rename(s.path(id, "open"), s.path(id, "seg")); err != nil {
				t.Fatal(err)
			}
		case "checkpoint", "unlink":
			b := next(t, s)
			if err := s.saveAck(id, map[int64]string{b.records[0].Offset: "A"}); err != nil {
				t.Fatal(err)
			}
			if stage == "unlink" {
				if err := os.Remove(s.path(id, "seg")); err != nil {
					t.Fatal(err)
				}
			}
		}
		os.Exit(23)
	}
	for _, stage := range []string{"torn", "synced", "renamed", "checkpoint", "unlink"} {
		t.Run(stage, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "spool")
			cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestCrashBoundaries$")
			cmd.Env = append(os.Environ(), "OMNY_CRASH_TEST_SPOOL="+path, "OMNY_CRASH_TEST_STAGE="+stage)
			output, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 23 {
				t.Fatalf("%s: %v", output, err)
			}
			s := openTest(t, path)
			defer s.Close()
			want := 1
			if stage == "checkpoint" || stage == "unlink" {
				want = 0
			}
			st := s.Stats()
			if st.Queue != want || stage == "torn" && st.Rejected != 1 {
				t.Fatal(st)
			}
			add(t, s, entry("new"))
		})
	}
}

func TestRecoverAfterSegmentUnlink(t *testing.T) {
	s := openTest(t, filepath.Join(t.TempDir(), "spool"))
	defer s.Close()
	add(t, s, entry("A"))
	b := next(t, s)
	// Recreate a failure after unlinking the segment, before removing its journal.
	if err := os.Remove(s.path(b.Segment, "seg")); err != nil {
		t.Fatal(err)
	}
	delete(s.closed, b.Segment)
	s.blockedSegment, s.applyFault = b.Segment, syscall.EIO
	journal := s.path(b.Segment, "ack")
	if err := os.WriteFile(journal, []byte("journal"), 0600); err != nil {
		t.Fatal(err)
	}
	if batch, err := s.Next(); batch != nil || err != nil {
		t.Fatal(batch, err)
	}
	if _, err := os.Stat(journal); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("journal was not removed", err)
	}
	if err := s.Writable(); err != nil {
		t.Fatal(err)
	}
	add(t, s, entry("B"))
}

func TestRouteAcknowledgementsStayWithHistoricalAssignment(t *testing.T) {
	path := filepath.Join(t.TempDir(), "spool")
	s := openTest(t, path)
	for _, id := range []string{"old", "metric", "new"} {
		e := entry(id)
		if id != "metric" {
			e.ConfigID = id
			e.Log = &protocol.LogEntry{Host: e.Host, SampleID: id, Source: "test", Message: id, Clock: 100}
		}
		add(t, s, e)
	}
	parts := next(t, s).Routes()
	if len(parts) != 3 || parts[0].Entries[0].Log != nil || parts[1].Entries[0].ConfigID != "old" {
		t.Fatal("incorrect route partition")
	}
	ack := func(b *Batch, id string) error {
		return s.Apply(b, &pb.SendDataResponse{BatchId: b.ID, Results: []*pb.SampleResult{{SampleId: id, Status: pb.SampleResult_stored}}})
	}
	if ack(parts[0], "old") == nil {
		t.Fatal("accepted a log acknowledgement for a metric")
	}
	if err := ack(parts[0], "metric"); err != nil {
		t.Fatal(err)
	}
	if err := ack(parts[2], "new"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s = openTest(t, path)
	defer s.Close()
	pending := next(t, s).Routes()
	if len(pending) != 1 || pending[0].ID != parts[1].ID || pending[0].Entries[0].ConfigID != "old" {
		t.Fatal("unconfirmed assignment lost after restart")
	}
}
