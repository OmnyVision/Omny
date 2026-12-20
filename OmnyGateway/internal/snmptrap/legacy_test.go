package snmptrap

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"reflect"
	"testing"
	"time"

	"github.com/rs/zerolog"
	bolt "go.etcd.io/bbolt"
	"omny.dev/gateway/internal/config"
)

type pendingSnapshot struct {
	sequence     uint64
	keys, values []string
}

func snapshot(t *testing.T, path string) pendingSnapshot {
	t.Helper()
	db, err := openFile(path, false, true)
	check(t, err)
	var s pendingSnapshot
	check(t, db.View(func(tx *bolt.Tx) error {
		p := tx.Bucket(bucket)
		s.sequence = p.Sequence()
		return p.ForEach(func(k, v []byte) error {
			s.keys = append(s.keys, string(k))
			s.values = append(s.values, string(v))
			return nil
		})
	}))
	check(t, db.Close())
	return s
}

func updateQueue(t *testing.T, c config.Traps, fn func(*bolt.Tx) error) {
	t.Helper()
	db, e := openFile(c.Path, false, false)
	check(t, e)
	check(t, db.Update(fn))
	check(t, db.Close())
}

func legacyQueue(t *testing.T, c config.Traps, n int) {
	t.Helper()
	f := openQueue(t, c)
	for i := range n {
		enqueue(f, 77+i)
	}
	check(t, f.Close())
	updateQueue(t, c, func(tx *bolt.Tx) error { return tx.DeleteBucket([]byte(metadataBucket)) })
}

func TestLegacyMigration(t *testing.T) {
	c := trapConfig(t)
	legacyQueue(t, c, 2)
	before := contents(t, c)
	for _, confirm := range []string{"", "other:123"} {
		if AdoptLegacy(c, confirm) == nil || contents(t, c) != before {
			t.Fatal("accepted bad confirmation")
		}
	}
	_, err := Open(c, zerolog.Nop())
	if !errors.Is(err, errLegacy) || contents(t, c) != before {
		t.Fatal(err)
	}
	check(t, AdoptLegacy(c, c.Server))
	before = contents(t, c)
	if AdoptLegacy(c, c.Server) == nil || contents(t, c) != before {
		t.Fatal("accepted existing binding")
	}
	check(t, openQueue(t, c).Close())
	if contents(t, c) != before {
		t.Fatal("rewrote matching binding")
	}
	c = trapConfig(t)
	legacyQueue(t, c, 0)
	if AdoptLegacy(c, c.Server) == nil {
		t.Fatal("empty queue adopted")
	}
	check(t, openQueue(t, c).Close())
	s, err := Status(c.Path)
	check(t, err)
	if s.Pending != 0 || s.Recipient != c.Server {
		t.Fatal(s)
	}
}

// The parent waits for the transaction boundary before killing this test process.
func queueChild(t *testing.T, phase string, fresh bool) {
	path := os.Getenv("TRAP_TEST_PATH")
	db, err := openFile(path, fresh, false)
	check(t, err)
	signal := func() {
		_, err := os.Stdout.Write([]byte{1})
		check(t, err)
		time.Sleep(time.Minute)
	}
	check(t, db.Update(func(tx *bolt.Tx) error {
		if err := bind(tx, os.Getenv("TRAP_TEST_SERVER"), fresh, !fresh); err != nil {
			return err
		}
		if phase == "before" {
			signal()
		}
		return nil
	}))
	if phase == "published" {
		check(t, publishQueue(db.Path(), path))
	}
	signal()
}

func interruptQueue(t *testing.T, c config.Traps, phase string, fresh bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	test := "TestLegacyInterruption"
	if fresh {
		test = "TestTrapCreationInterruption"
	}
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^"+test+"$")
	cmd.Env = append(os.Environ(), "TRAP_TEST_PATH="+c.Path, "TRAP_TEST_PHASE="+phase, "TRAP_TEST_SERVER="+c.Server)
	pipe, e := cmd.StdoutPipe()
	check(t, e)
	cmd.Stderr = os.Stderr
	check(t, cmd.Start())
	defer func() {
		if err := cmd.Process.Kill(); err != nil {
			t.Error(err)
		}
		var exit *exec.ExitError
		if err := cmd.Wait(); !errors.As(err, &exit) || exit.ProcessState.Exited() {
			t.Errorf("expected forced termination, got %v", err)
		}
	}()
	var signal [1]byte
	_, e = io.ReadFull(pipe, signal[:])
	check(t, e)
	if signal[0] != 1 {
		t.Fatal("missing child signal")
	}
	if phase == "published" || (phase == "before" && !fresh) {
		_, err := Open(c, zerolog.Nop())
		if !errors.Is(err, bolt.ErrTimeout) {
			t.Fatal(err)
		}
	}
	check(t, ctx.Err())
}

func TestLegacyInterruption(t *testing.T) {
	if phase := os.Getenv("TRAP_TEST_PHASE"); phase == "before" || phase == "after" {
		queueChild(t, phase, false)
		return
	}
	for _, phase := range []string{"rollback", "before", "after"} {
		t.Run(phase, func(t *testing.T) {
			c := trapConfig(t)
			a, b := listener(t), listener(t)
			c.Server = a.Addr().String()
			legacyQueue(t, c, 2)
			before := snapshot(t, c.Path)
			if len(before.keys) != 2 {
				t.Fatal(before)
			}
			if phase == "rollback" {
				db, e := openFile(c.Path, false, false)
				check(t, e)
				abort := errors.New("abort")
				err := db.Update(func(tx *bolt.Tx) error {
					if err := bind(tx, c.Server, false, true); err != nil {
						return err
					}
					return abort
				})
				check(t, db.Close())
				if !errors.Is(err, abort) {
					t.Fatal(err)
				}
			} else {
				interruptQueue(t, c, phase, false)
			}
			s, err := Status(c.Path)
			check(t, err)
			foreign := c
			foreign.Server = b.Addr().String()
			if phase != "after" {
				if s.Recipient != "" || s.Version != 0 {
					t.Fatal(s)
				}
				_, err := Open(foreign, zerolog.Nop())
				if !errors.Is(err, errLegacy) {
					t.Fatal(err)
				}
				check(t, AdoptLegacy(c, c.Server))
			} else if s.Recipient != c.Server || s.Version != 1 {
				t.Fatal(s)
			}
			refuseRecipient(t, foreign, b, "stored")
			if s.Pending != 2 || !reflect.DeepEqual(before, snapshot(t, c.Path)) {
				t.Fatal("migration changed pending")
			}
			check(t, openQueue(t, c).Close())
		})
	}
}

func TestLegacyMalformed(t *testing.T) {
	for _, kind := range []string{"future", "missing", "truncated", "bad-address", "checksum", "nested", "foreign", "missing-pending", "pending-bucket"} {
		t.Run(kind, func(t *testing.T) {
			c := trapConfig(t)
			f := openQueue(t, c)
			enqueue(f, 77)
			check(t, f.Close())
			want := errInvalidQueue
			updateQueue(t, c, func(tx *bolt.Tx) error {
				m := tx.Bucket([]byte(metadataBucket))
				key := []byte(recipientKey)
				switch kind {
				case "future":
					want = errVersion
					return m.Put(key, []byte{9})
				case "missing":
					return m.Delete(key)
				case "truncated":
					return m.Put(key, []byte{1})
				case "bad-address":
					return m.Put(key, encodeRecipient(":1"))
				case "checksum":
					data := encodeRecipient(c.Server)
					data[2] ^= 1
					return m.Put(key, data)
				case "nested":
					_, e := m.CreateBucket([]byte("other"))
					return e
				case "foreign":
					_, e := tx.CreateBucket([]byte("other"))
					return e
				case "missing-pending":
					return tx.DeleteBucket(bucket)
				case "pending-bucket":
					_, e := tx.Bucket(bucket).CreateBucket([]byte("nested"))
					return e
				}
				return nil
			})
			before := contents(t, c)
			opened, e := Open(c, zerolog.Nop())
			if opened != nil {
				check(t, opened.Close())
			}
			_, statusErr := Status(c.Path)
			adoptErr := AdoptLegacy(c, c.Server)
			if !errors.Is(e, want) || !errors.Is(statusErr, want) || !errors.Is(adoptErr, want) || before != contents(t, c) {
				t.Fatal(e, statusErr, adoptErr)
			}
		})
	}
}
