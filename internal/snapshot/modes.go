package snapshot

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

// A Git tree only records the executable bit. Store the nine permission
// bits separately, using the same NUL-delimited raw paths as ls-files.
func (s Store) captureModes() (string, error) {
	paths, err := s.git("", "ls-files", "-z")
	if err != nil {
		return "", err
	}
	var data strings.Builder
	for path := range strings.SplitSeq(paths, "\x00") {
		if path == "" {
			continue
		}
		info, err := os.Lstat(filepath.Join(s.dir, path))
		if err != nil {
			return "", err
		}
		if info.Mode().IsRegular() {
			fmt.Fprintf(&data, "%03o%s\x00", info.Mode().Perm(), path)
		}
	}
	id, err := s.git(data.String(), "hash-object", "-w", "--stdin")
	return strings.TrimSpace(id), err
}

type fileModes map[string]os.FileMode

func (s Store) readModes(id string) (fileModes, error) {
	data, err := s.git("", "cat-file", "blob", id)
	if err != nil {
		return nil, err
	}
	modes := fileModes{}
	for entry := range strings.SplitSeq(data, "\x00") {
		if entry == "" {
			continue
		}
		if len(entry) < 4 {
			return nil, errors.New("invalid checkpoint permissions")
		}
		mode, err := strconv.ParseUint(entry[:3], 8, 9)
		if err != nil {
			return nil, err
		}
		modes[entry[3:]] = os.FileMode(mode)
	}
	return modes, nil
}

// Only touch files the patch replaces. Walk mode changes backwards like the
// patches, retaining later manual chmods. For old checkpoints preserve live
// permissions and leave recreated files at the private Git umask.
func (s Store) planModes(root *os.Root, pairs []Pair, names []string) (fileModes, fileModes, error) {
	current := fileModes{}
	for _, path := range names {
		info, err := root.Lstat(path)
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		if info.Mode().IsRegular() {
			current[path] = info.Mode().Perm()
		}
	}
	target := maps.Clone(current)
	for _, p := range slices.Backward(pairs) {
		_, _, before := checkpoint(p.Before)
		_, _, after := checkpoint(p.After)
		if before == "" || after == "" || before == after {
			continue
		}
		old, err := s.readModes(before)
		if err != nil {
			return nil, nil, err
		}
		next, err := s.readModes(after)
		if err != nil {
			return nil, nil, err
		}
		for _, path := range names {
			mode, exists := target[path]
			expected, present := next[path]
			if exists != present || mode != expected {
				continue
			}
			if previous, ok := old[path]; ok {
				target[path] = previous
			} else {
				delete(target, path)
			}
		}
	}
	return current, target, nil
}

func (m fileModes) apply(root *os.Root) error {
	for name, mode := range m {
		info, err := root.Lstat(name)
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			continue
		}
		// Respect Git's executable-bit change even for pre-metadata snapshots.
		if (info.Mode()^mode)&0100 != 0 {
			mode = mode&^0111 | info.Mode()&0100
		}
		if info.Mode().Perm() == mode {
			continue
		}
		f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		if err != nil {
			return err
		}
		actual, err := f.Stat()
		if err == nil && !os.SameFile(info, actual) {
			err = fmt.Errorf("file changed during restore: %s", name)
		}
		if err == nil {
			err = f.Chmod(mode)
		}
		f.Close()
		if err != nil {
			return err
		}
	}
	return nil
}
