// Package snapshot stores the file side of /undo and rewind. Its private Git
// index is never the user's index, including while resolving a three-way merge.
package snapshot

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/session"
)

const ignores = `node_modules/
.venv/
venv/
__pycache__/
*.pyc
.mypy_cache/
.pytest_cache/
.ruff_cache/
.tox/
.DS_Store
`

type Store struct{ dir, repo string }

func New(dir string) Store {
	return Store{dir, config.Path("snapshots", fmt.Sprintf("%s-%x", filepath.Base(dir), sha256.Sum256([]byte(dir)))[:len(filepath.Base(dir))+17])}
}

func (s Store) git(stdin string, args ...string) (string, error) {
	return s.gitContext(context.Background(), stdin, args...)
}

func (s Store) gitContext(parent context.Context, stdin string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	options := []string{"--git-dir=" + s.repo, "--work-tree=" + s.dir, "-c", "core.fsmonitor=false", "-c", "core.quotePath=false", "-c", "core.hooksPath=/dev/null", "-c", "gc.auto=0"}
	cmd := exec.CommandContext(ctx, "git", append(options, args...)...)
	if args[0] == "apply" && slices.Contains(args, "--index") {
		// Git recreates files. Restrict its initial permissions, including
		// during rollback, without changing the multithreaded parent's umask.
		// The patch stays on stdin and all Git arguments remain literal.
		if cmd.Err != nil {
			return "", cmd.Err
		}
		cmd = exec.CommandContext(ctx, "/bin/sh", append([]string{"-c", `umask 077; exec "$@"`, "sh", cmd.Path}, cmd.Args[1:]...)...)
	}
	// Let Git remove its private index.lock when cancelled. Bound the
	// grace period too, including pipes inherited by a child process.
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 250 * time.Millisecond
	cmd.Dir = s.dir
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "GIT_") {
			cmd.Env = append(cmd.Env, e)
		}
	}
	cmd.Env = append(cmd.Env, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0")
	cmd.Stdin = strings.NewReader(stdin)
	var msg bytes.Buffer
	cmd.Stderr = &msg
	b, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if msg.Len() > 0 {
			return "", errors.New(strings.TrimSpace(msg.String()))
		}
		return "", err
	}
	return string(b), nil
}

func (s Store) lock(ctx context.Context) (*os.File, error) {
	if err := os.MkdirAll(s.repo, 0700); err != nil {
		return nil, err
	}
	path := filepath.Join(s.repo, "snapshot.lock")
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		f, err := files.Lock(path, ctx.Done() == nil)
		if !errors.Is(err, files.ErrBusy) {
			return f, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// Git may create HEAD before a cancelled init returns. The workdir marker
// is published last, after GoHand's exclusions and private index are ready.
func (s Store) initialize(ctx context.Context) error {
	marker := filepath.Join(s.repo, "workdir")
	exclude := filepath.Join(s.repo, "info", "exclude")
	if files.Exists(marker) && files.Exists(filepath.Join(s.repo, "HEAD")) && files.Exists(exclude) {
		return nil
	}
	if err := os.Remove(marker); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if _, err := s.gitContext(ctx, "", "init", "-q"); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(exclude), 0700); err != nil {
		return err
	}
	if err := files.Write(exclude, []byte(ignores)); err != nil {
		return err
	}
	// Older captures could have tracked dependencies after an interrupted
	// init. Ignore rules alone don't untrack them. Leave other entries and
	// the working directory untouched.
	if files.Exists(filepath.Join(s.repo, "index")) {
		paths, err := s.gitContext(ctx, "", "ls-files", "--cached", "--ignored", "--exclude-from="+exclude, "-z")
		if err != nil {
			return err
		}
		if paths != "" {
			if _, err := s.gitContext(ctx, paths, "update-index", "--force-remove", "-z", "--stdin"); err != nil {
				return err
			}
		}
	}
	return files.Write(marker, []byte(s.dir))
}

func (s Store) capture(ctx context.Context) (string, error) {
	if err := s.initialize(ctx); err != nil {
		return "", err
	}
	extras, err := s.gitContext(ctx, "", "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return "", err
	}
	args := []string{"add", "-A", "--", "."}
	if p, e := filepath.Rel(s.dir, config.Home()); e == nil && filepath.IsLocal(p) {
		if p == "." {
			return "", errors.New("cannot snapshot GoHand's settings folder")
		}
		args = append(args, ":(exclude,literal)"+p)
	}
	for _, path := range strings.Split(extras, "\x00") {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if path == "" {
			continue
		}
		info, err := os.Lstat(filepath.Join(s.dir, path))
		if strings.HasSuffix(path, "/") || err == nil && info.Size() > 1<<20 {
			args = append(args, ":(exclude,literal)"+strings.TrimSuffix(path, "/"))
		}
	}
	if _, err = s.gitContext(ctx, "", args...); err != nil {
		return "", err
	}
	tree, err := s.gitContext(ctx, "", "write-tree")
	return strings.TrimSpace(tree), err
}

func (s Store) Capture() (string, error) {
	return s.CaptureContext(context.Background())
}

// CaptureContext bounds the whole best-effort capture, including contention
// with other sessions sharing this worktree.
func (s Store) CaptureContext(parent context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	f, err := s.lock(ctx)
	if err != nil {
		return "", err
	}
	defer f.Close()
	tree, err := s.capture(ctx)
	if err != nil {
		return "", err
	}
	excluded, modes, err := s.captureMetadata(ctx)
	if err != nil {
		return "", err
	}
	return tree + ":" + excluded + ":" + modes, nil
}

type Pair = session.Snapshot

func Entries(sess session.Session) []Pair {
	timeline, _ := sess.Timeline()
	return timeline.Snapshots
}

var validTree = regexp.MustCompile(`^[0-9a-f]{40,64}$`)

// A legacy tree alone is sufficient for a diff or an edit, not a deletion.
func checkpoint(id string) (tree, excluded, modes string) {
	tree, excluded, _ = strings.Cut(id, ":")
	excluded, modes, _ = strings.Cut(excluded, ":")
	if !validTree.MatchString(tree) || excluded != "" && !validTree.MatchString(excluded) || modes != "" && !validTree.MatchString(modes) {
		return "", "", ""
	}
	return tree, excluded, modes
}

func (s Store) checkDeletions(after, before, excluded string) error {
	paths, err := s.git("", "diff", "--no-renames", "--name-only", "--diff-filter=D", "-z", after, before)
	if err != nil || paths == "" {
		return err
	}
	if excluded == "" {
		name, _, _ := strings.Cut(paths, "\x00")
		return fmt.Errorf("older checkpoint cannot verify that %q was new. Nothing was restored", name)
	}
	raw, err := s.git("", "cat-file", "blob", excluded)
	if err != nil {
		return fmt.Errorf("cannot verify excluded paths. Nothing was restored: %w", err)
	}
	protected := make(map[string]bool)
	for path := range strings.SplitSeq(raw, "\x00") {
		protected[strings.TrimSuffix(path, "/")] = true
	}
	for name := range strings.SplitSeq(strings.TrimSuffix(paths, "\x00"), "\x00") {
		for path := name; path != "."; path = filepath.Dir(path) {
			if protected[path] {
				return fmt.Errorf("%q was excluded from the earlier checkpoint. Nothing was restored", name)
			}
		}
	}
	return nil
}

func (s Store) Diff(from, to, path string) (string, error) {
	var err error
	if to == "" {
		to, err = s.Capture()
		if err != nil {
			return "", err
		}
	}
	from, _, _ = checkpoint(from)
	to, _, _ = checkpoint(to)
	if from == "" || to == "" {
		return "", errors.New("missing file checkpoint")
	}
	args := []string{"diff", "--no-color", "--no-ext-diff", "--no-textconv", from, to, "--"}
	if path != "" {
		args = append(args, ":(literal)"+path)
	}
	return s.git("", args...)
}

func (s Store) Restore(pairs []Pair, preview bool) ([]string, error) {
	if preview {
		return s.restore(pairs, nil, nil)
	}
	return s.Apply(pairs, nil, func() error { return nil })
}

// Apply keeps the private index locked until the session records the restore.
// A non-nil confirmation must match exactly, even for an empty path list.
func (s Store) Apply(pairs []Pair, confirmed *[]string, commit func() error) ([]string, error) {
	if commit == nil {
		return nil, errors.New("missing restore commit")
	}
	return s.restore(pairs, confirmed, commit)
}

// Plan all inverse patches against the files as they are now. A conflict at
// any point leaves *every* file alone. Only apply the resulting delta after
// proving that it still applies to the actual worktree.
func (s Store) restore(pairs []Pair, confirmed *[]string, commit func() error) ([]string, error) {
	f, err := s.lock(context.Background())
	if err != nil {
		return nil, err
	}
	defer f.Close()
	now, err := s.capture(context.Background())
	if err != nil {
		return nil, err
	}
	defer s.git("", "read-tree", now)
	for _, p := range slices.Backward(pairs) {
		before, excluded, _ := checkpoint(p.Before)
		after, _, _ := checkpoint(p.After)
		if before == "" || after == "" {
			return nil, errors.New("missing file checkpoint")
		}
		if before == after {
			continue
		}
		patch, e := s.git("", "diff", "--binary", "--no-renames", "--no-ext-diff", "--no-textconv", after, before)
		if e != nil {
			return nil, e
		}
		if patch == "" {
			continue
		}
		if err := s.checkDeletions(after, before, excluded); err != nil {
			return nil, err
		}
		if _, e = s.git(patch, "apply", "--cached", "--3way", "--whitespace=nowarn", "-"); e != nil {
			return nil, fmt.Errorf("files changed after the agent edited them. Nothing was restored: %w", e)
		}
	}
	changed, err := s.git("", "diff", "--cached", "--no-renames", "--name-only", "-z", now)
	if err != nil {
		return nil, err
	}
	var names []string
	if changed != "" {
		names = strings.Split(strings.TrimSuffix(changed, "\x00"), "\x00")
	}
	if confirmed != nil && !slices.Equal(names, *confirmed) {
		return nil, errors.New("files changed since the preview; run /undo again")
	}
	if commit == nil {
		return names, nil
	}
	if len(names) == 0 {
		return names, commit()
	}
	patch, err := s.git("", "diff", "--cached", "--binary", "--no-renames", "--no-ext-diff", "--no-textconv", now)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(s.dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	original, target, err := s.planModes(root, pairs, names)
	if err != nil {
		return nil, err
	}
	// --index checks that the current files exactly match the temporary index;
	// never follow a symlink introduced between preview and restoration.
	if _, err = s.git("", "read-tree", now); err != nil {
		return nil, err
	}
	if _, err = s.git("", "update-index", "--refresh"); err != nil {
		return nil, err
	}
	if _, err = s.git(patch, "apply", "--index", "--whitespace=nowarn", "-"); err != nil {
		return nil, err
	}
	if err = target.apply(root); err == nil {
		err = commit()
	}
	if err != nil {
		// Git checks the applied state against our index again. Never force
		// the reverse patch over an intervening edit by another program.
		if _, undoErr := s.git(patch, "apply", "--reverse", "--index", "--whitespace=nowarn", "-"); undoErr != nil {
			return nil, errors.Join(err, fmt.Errorf("file rollback failed; check the working directory: %w", undoErr))
		}
		if modeErr := original.apply(root); modeErr != nil {
			return nil, errors.Join(err, fmt.Errorf("permission rollback failed: %w", modeErr))
		}
		return nil, err
	}
	return names, nil
}
