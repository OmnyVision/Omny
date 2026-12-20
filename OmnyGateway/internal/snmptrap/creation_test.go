package snmptrap

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/rs/zerolog"
	bolt "go.etcd.io/bbolt"
	"omny.dev/gateway/internal/config"
)

func TestTrapCreationInterruption(t *testing.T) {
	if phase := os.Getenv("TRAP_TEST_PHASE"); phase != "" {
		queueChild(t, phase, true)
		return
	}
	for _, phase := range []string{"before", "after", "published"} {
		t.Run(phase, func(t *testing.T) {
			c := trapConfig(t)
			interruptQueue(t, c, phase, true)
			if phase == "published" {
				s, err := Status(c.Path)
				check(t, err)
				if s.Recipient != c.Server || s.Pending != 0 || s.Version != 1 {
					t.Fatal(s)
				}
			} else if _, err := os.Lstat(c.Path); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("premature publication: %v", err)
			}
			for range 2 {
				check(t, openQueue(t, c).Close())
			}
			info, err := os.Stat(c.Path)
			check(t, err)
			if info.Mode().Perm() != 0600 {
				t.Fatal(info.Mode())
			}
		})
	}
}

func TestTrapConcurrentCreation(t *testing.T) {
	a := trapConfig(t)
	b := a
	a.Server = "a.invalid:10051"
	b.Server = "b.invalid:10051"
	type result struct {
		c   config.Traps
		db  *bolt.DB
		err error
	}
	results := make(chan result, 2)
	start := make(chan struct{})
	// Both contenders have observed that the destination is missing.
	for _, c := range []config.Traps{a, b} {
		go func() {
			<-start
			db, err := openBound(c, true, false)
			results <- result{c, db, err}
		}()
	}
	close(start)
	winner, loser := <-results, <-results
	if winner.err != nil {
		winner, loser = loser, winner
	}
	check(t, winner.err)
	if loser.db != nil || !errors.Is(loser.err, os.ErrExist) {
		t.Fatalf("unexpected competing open: %v", loser.err)
	}
	f, err := prepare(winner.c, zerolog.Nop())
	check(t, err)
	f.db = winner.db
	enqueue(f, 77)
	check(t, f.Close())
	s, err := Status(a.Path)
	check(t, err)
	if s.Pending != 1 || s.Recipient != winner.c.Server {
		t.Fatal(s)
	}
	before := contents(t, a)
	if _, err := Open(loser.c, zerolog.Nop()); !errors.Is(err, errMismatch) || contents(t, a) != before {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Dir(a.Path))
	check(t, err)
	if len(entries) != 1 {
		t.Fatal(entries)
	}
}

func TestTrapPublicationPreservesExistingFile(t *testing.T) {
	c := trapConfig(t)
	check(t, os.WriteFile(c.Path, []byte("foreign"), 0600))
	_, err := openBound(c, true, false)
	if !errors.Is(err, os.ErrExist) || contents(t, c) != "foreign" {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Dir(c.Path))
	check(t, err)
	if len(entries) != 1 {
		t.Fatal(entries)
	}
}
