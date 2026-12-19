package snapshot

import (
	"context"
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
// Ask for cached and untracked paths together. Without ignore filtering
// the latter are exactly the exclusions protected during reverse deletion.
func (s Store) captureMetadata(ctx context.Context) (string, string, error) {
	paths, err := s.gitContext(ctx, "", "ls-files", "--cached", "--others", "--directory", "--no-empty-directory", "-t", "-z")
	if err != nil {
		return "", "", err
	}
	var excluded, modes strings.Builder
	for entry := range strings.SplitSeq(paths, "\x00") {
		if err := ctx.Err(); err != nil {
			return "", "", err
		}
		if entry == "" {
			continue
		}
		kind, path, ok := strings.Cut(entry, " ")
		if !ok {
			return "", "", errors.New("malformed snapshot file list")
		}
		if kind == "?" {
			excluded.WriteString(path)
			excluded.WriteByte(0)
			continue
		}
		info, err := os.Lstat(filepath.Join(s.dir, path))
		if err != nil {
			return "", "", err
		}
		if info.Mode().IsRegular() {
			fmt.Fprintf(&modes, "%03o%s\x00", info.Mode().Perm(), path)
		}
	}
	// hash-object accepts stdin and files in the same invocation. In a
	// clean tree there are no exclusions, so even the scratch file is optional.
	path := os.DevNull
	if excluded.Len() != 0 {
		f, err := os.CreateTemp(s.repo, "exclusions-*")
		if err != nil {
			return "", "", err
		}
		path = f.Name()
		defer os.Remove(path)
		_, err = f.WriteString(excluded.String())
		if err = errors.Join(err, f.Close()); err != nil {
			return "", "", err
		}
	}
	result, err := s.gitContext(ctx, modes.String(), "hash-object", "-w", "--no-filters", "--stdin", "--", path)
	if err != nil {
		return "", "", err
	}
	ids := strings.Fields(result)
	if len(ids) != 2 || !validTree.MatchString(ids[0]) || !validTree.MatchString(ids[1]) {
		return "", "", errors.New("malformed snapshot metadata IDs")
	}
	return ids[1], ids[0], nil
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
