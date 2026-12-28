package logtail

import (
	"context"
	"os"
	"slices"
)

// Limit persistent and in-memory observations even if admission is blocked
// indefinitely. Keep the first anchor and the most recent replacements.
const maxSuccessors = 64

func (s *CursorReader) observeSuccessor(ctx context.Context, current os.FileInfo) error {
	if current == nil || !current.Mode().IsRegular() {
		return nil
	}
	id, err := fileID(current)
	if err != nil {
		return err
	}
	ids := s.unlinked.successors
	if slices.Contains(ids, id) {
		return nil
	}
	if len(ids) == maxSuccessors {
		ids = append([]string{ids[0]}, ids[2:]...)
	}
	ids = append(ids, id)
	if err = s.store.RememberSuccessors(ctx, s.pos, ids); err != nil {
		return err
	}
	s.unlinked.successors = ids
	return nil
}

// A quota refusal can precede EOF. Record a visible replacement without
// starting the EOF timer or giving up the refused bytes on the old descriptor.
func (s *CursorReader) observeOnRefusal(ctx context.Context) error {
	info, err := s.file.Stat()
	if err != nil {
		return err
	}
	gone, err := unlinked(info)
	if err != nil || !gone {
		return err
	}
	current, err := os.Stat(s.Path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	return s.observeSuccessor(ctx, current)
}

type generations map[int]generation

// The largest matching archive number is the earliest surviving generation.
// Never infer that unrelated, older archives belong to this wait.
func (files generations) successor(ids []string) (int, string, error) {
	next := 0
	reason := "rotation_gap"
	for n, g := range files {
		id, err := fileID(g.info)
		if err != nil {
			return 0, "", err
		}
		if n >= next && slices.Contains(ids, id) {
			next = n
			reason = "rotation_gap"
			if id == ids[0] {
				reason = ""
			}
		}
	}
	return next, reason, nil
}

func (files generations) same(other generations) bool {
	if len(files) != len(other) {
		return false
	}
	for n, g := range files {
		if candidate, ok := other[n]; !ok || !os.SameFile(g.info, candidate.info) {
			return false
		}
	}
	return true
}

// ENOENT on a vanished directory entry invalidates the scan. A symlink
// still present with the same identity and an absent target is not a log.
func danglingArchive(path string) (bool, error) {
	link, err := os.Lstat(path)
	if err != nil {
		return false, err
	}
	if link.Mode()&os.ModeSymlink == 0 {
		return false, nil
	}
	if _, err = os.Stat(path); !os.IsNotExist(err) {
		return false, err
	}
	again, err := os.Lstat(path)
	return err == nil && os.SameFile(link, again), err
}
