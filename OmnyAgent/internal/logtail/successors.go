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
	ids := s.successors.IDs
	changed := false
	if current != nil && current.Mode().IsRegular() {
		id, err := fileID(current)
		if err != nil {
			return err
		}
		if !slices.Contains(ids, id) {
			ids = appendSuccessor(ids, id)
			changed = true
		}
	}
	// The first unlink also invalidates a linked checkpoint when the
	// replacement was already known, or has temporarily lost its name.
	if len(ids) == 0 || !changed && s.successors.Unlinked {
		return nil
	}
	if err := s.store.RememberSuccessors(ctx, s.pos, ids); err != nil {
		return err
	}
	s.successors.IDs = ids
	s.successors.Unlinked = true
	return nil
}

func appendSuccessor(ids []string, id string) []string {
	if len(ids) == maxSuccessors {
		ids = append([]string{ids[0]}, ids[2:]...)
	}
	return append(ids, id)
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
	if err != nil && !os.IsNotExist(err) {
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

// A larger archive number is older. Zero denotes the active file.
// A non-numbered path alone cannot establish an ordering conflict.
func (files generations) precedes(archive int, candidate os.FileInfo) bool {
	for n, g := range files {
		if n < archive && os.SameFile(g.info, candidate) {
			return true
		}
	}
	return false
}

// A validated archive number orders even replacements that were never
// seen under the active name. Keep only files newer than the pinned one.
func (files generations) following(pinned int) ([]string, error) {
	if pinned == 0 {
		return nil, nil
	}
	var numbers []int
	for n := range files {
		if n < pinned {
			numbers = append(numbers, n)
		}
	}
	slices.Sort(numbers)
	var ids []string
	for i := len(numbers) - 1; i >= 0; i-- {
		info := files[numbers[i]].info
		if os.SameFile(info, files[pinned].info) {
			continue
		}
		id, err := fileID(info)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(ids, id) {
			ids = appendSuccessor(ids, id)
		}
	}
	return ids, nil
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
