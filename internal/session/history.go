// Package session keeps an append-only record of what the person saw. The
// editable transcript is deliberately not a source for history or exports.
package session

import (
	"bufio"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/obj"
)

const HistoryFile = "session.jsonl"

type Event = obj.Object

type Usage struct {
	Calls         int     `json:"model_calls"`
	Tools         int     `json:"tool_calls"`
	Input         int     `json:"input_tokens"`
	Cached        int     `json:"cached_tokens"`
	Written       int     `json:"cache_write_tokens"`
	Output        int     `json:"output_tokens"`
	Cost          float64 `json:"cost_usd"`
	MissingTokens bool    `json:"missing_tokens,omitempty"`
	MissingCache  bool    `json:"missing_cache,omitempty"`
}

type ResponseStats struct {
	Input          int   `json:"input_tokens"`
	Cached         int   `json:"cached_tokens"`
	CacheReported  bool  `json:"cache_reported"`
	FirstTextMS    int64 `json:"first_text_ms,omitempty"`
	FirstPreviewMS int64 `json:"first_preview_ms,omitempty"`
	DurationMS     int64 `json:"duration_ms,omitempty"`
	Attempts       int   `json:"attempts,omitempty"`
}

func (u State) UsageFields() obj.Object {
	fields := obj.Object{"model_calls": u.Calls, "tool_calls": u.Tools, "input_tokens": u.Input, "cached_tokens": u.Cached, "cache_write_tokens": u.Written, "output_tokens": u.Output, "cost_usd": u.Cost}
	if !u.Known {
		fields["cost_usd"] = nil
	}
	if u.MissingTokens {
		fields["missing_tokens"] = true
	}
	if u.MissingCache {
		fields["missing_cache"] = true
	}
	if u.LastResponse != (ResponseStats{}) {
		fields["last_response"] = u.LastResponse
	}
	return fields
}

type Reminder struct {
	Key     string    `json:"key"`
	At      time.Time `json:"at"`
	Message string    `json:"message"`
}

func (s State) Due(now time.Time) bool {
	return slices.ContainsFunc(s.Reminders, func(r Reminder) bool { return !r.At.After(now) })
}

type State struct {
	Reminders        []Reminder    `json:"reminders,omitempty"`
	RewindID         string        `json:"rewind_id,omitempty"`
	Workers          WorkerUsage   `json:"workers,omitzero"`
	PersistentPrefix bool          `json:"persistent_prefix,omitempty"`
	Fresh            bool          `json:"fresh,omitempty"`
	LastResponse     ResponseStats `json:"last_response,omitzero"`
	Usage
	Turn      int    `json:"turn"`
	Auth      string `json:"auth"`
	Known     bool   `json:"cost_known"`
	Context   int    `json:"last_context_tokens"`
	Reasoning int    `json:"reasoning_tokens"`
	Bash      int    `json:"bash_calls"`
	Deadline  int64  `json:"persistent_deadline,omitempty"`
	Count     int    `json:"count,omitempty"`
	Prefix    string `json:"prefix,omitempty"`
	Request   string `json:"request,omitempty"`
	Hash      string `json:"transcript_hash,omitempty"`
	Pending   bool   `json:"edit_pending,omitempty"`
}

type Session struct {
	index                                 *historyIndex
	Path, ID, CacheID, Dir, Title, Status string
	LastRequest                           string
	Interactive, Named                    bool
	Created, Asked, Updated               time.Time
	State                                 State
}

func (s Session) File(name string) string        { return filepath.Join(s.Path, name) }
func (s Session) Config() (config.Config, error) { return config.Read(s.File("config.json")) }
func (s Session) SaveConfig(c config.Config) error {
	return files.WriteJSON(s.File("config.json"), c.SaveView())
}
func (s Session) Empty() bool { return s.Asked.IsZero() && s.State.Turn == 0 }
func (s Session) Cost() string {
	if !s.State.Known {
		return "cost unknown"
	}
	prefix := ""
	if s.State.Auth == "chatgpt" {
		prefix = "≈"
	}
	return fmt.Sprintf("%s$%.2f", prefix, s.State.Cost)
}

func (s Session) record(kind string, fields Event) Event {
	return fields.With(Event{"type": kind, "timestamp": time.Now().UTC().Format(time.RFC3339Nano), "turn": s.State.Turn})
}

// AppendActivity records cross-conversation metadata. There is no single
// owner turn: workers and jobs can be active while the root is idle.
func (s Session) AppendActivity(fields Event) error {
	return appendEvent(s.File(HistoryFile), fields.With(Event{"type": "agent_activity", "timestamp": time.Now().UTC().Format(time.RFC3339Nano)}))
}

func (s Session) Append(kind string, fields Event) error {
	if kind == "trace_request" {
		fields = s.storeTrace(fields)
	}
	return appendEvent(s.File(HistoryFile), s.record(kind, fields))
}

// Keep related records in one append, without changing the JSONL format.
func appendEvent(path string, first Event, rest ...Event) error {
	b, err := obj.JSON(first, "")
	if err != nil {
		return err
	}
	for _, next := range rest {
		line, err := obj.JSON(next, "")
		if err != nil {
			return err
		}
		b = append(b, line...)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	// Auto-titles and renames can append even during a turn. Serialize just
	// the append so a short write can be undone without losing their records.
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	stat, err := f.Stat()
	if err != nil {
		return err
	}
	size := stat.Size()
	// Leave a torn final entry in place, but never let it swallow a new entry.
	if size > 0 {
		var last [1]byte
		if _, err = f.ReadAt(last[:], size-1); err != nil {
			return err
		}
		if last[0] != '\n' {
			b = append([]byte{'\n'}, b...)
		}
	}
	if n, err := f.Write(b); err != nil {
		if n > 0 {
			if undoErr := f.Truncate(size); undoErr != nil {
				return errors.Join(err, fmt.Errorf("history rollback failed: %w", undoErr))
			}
		}
		return err
	}
	return nil
}

func Create(c config.Config, interactive bool, prompt string) (Session, error) {
	id := time.Now().Format("20060102-150405") + "-" + files.ID(3)
	return create(c, interactive, prompt, config.Path("sessions"), id, files.UUIDHex())
}

// A child gets a private writer, transcript and logs, never a second entry
// in the session picker. The parent already owns its writer lock.
func (s Session) CreateChild(c config.Config) (Session, error) {
	prompt, err := os.ReadFile(s.File("prompt.md"))
	if err != nil {
		return Session{}, err
	}
	key := s.CacheID
	if c.Provider != config.Responses {
		key = files.UUIDHex()
	}
	return create(c, false, string(prompt), s.File("agents"), files.ID(4), key)
}

func create(c config.Config, interactive bool, prompt, root, id, cacheID string) (Session, error) {
	s := Session{ID: id, Path: filepath.Join(root, id), CacheID: cacheID, Created: time.Now(), Dir: c.Dir, Interactive: interactive, State: State{Known: true}}
	if err := os.MkdirAll(root, 0700); err != nil {
		return s, err
	}
	if err := os.Mkdir(s.Path, 0700); err != nil {
		return s, err
	}
	err := s.SaveConfig(c)
	if err == nil {
		err = files.Write(s.File("prompt.md"), []byte(prompt))
	}
	if err == nil {
		err = s.Append("session", Event{"version": 1, "id": id, "session_id": s.CacheID, "cwd": c.Dir, "interactive": interactive})
	}
	if err != nil {
		os.RemoveAll(s.Path)
	}
	return s, err
}

// Decode into the fields needed by each reader. In particular a session
// listing never builds object trees for traces, images, or tool outputs.
func visit[T any](path string, fn func(T)) error {
	return scan(path, func(line []byte) {
		var e T
		if json.Unmarshal(line, &e) == nil {
			fn(e)
		}
	})
}

func scan(path string, fn func([]byte)) error {
	f, err := os.Open(filepath.Join(path, HistoryFile))
	if err != nil {
		return err
	}
	defer f.Close()
	in := bufio.NewReader(f)
	for {
		line, err := in.ReadBytes('\n')
		if len(line) > 0 {
			fn(line)
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func (s Session) Events() ([]Event, error) {
	var events []Event
	err := s.visitEvents(func(e Event) { events = append(events, e) })
	return events, err
}

func clipTitle(text string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	r := []rune(line)
	if len(r) <= 80 {
		return line
	}
	cut := string(r[:79])
	if i := strings.LastIndexByte(cut, ' '); i > 40 {
		cut = cut[:i]
	}
	return strings.TrimRight(cut, " ,;:-") + "…"
}

// Model call prices can be unknown. A null price must not be replayed as free.
type callUsage struct {
	Usage
	Price     *float64 `json:"cost_usd"`
	Reasoning int      `json:"reasoning_tokens"`
}

func (c callUsage) charge() WorkerUsage {
	u := c.Usage
	u.Calls = 1
	if c.Price != nil {
		u.Cost = *c.Price
	}
	return WorkerUsage{Usage: u, Reasoning: c.Reasoning, Unknown: c.Price == nil}
}

type metadata struct {
	callUsage
	AnchorIDs                          []int        `json:"anchor_ids"`
	WorkerDelta                        *WorkerUsage `json:"worker_delta"`
	RequestHash                        string       `json:"sha256"`
	Type, ID, CWD, Status, Title, Text string
	CacheID                            string    `json:"session_id"`
	Timestamp                          time.Time `json:"timestamp"`
	Interactive                        bool
	ContextOnly                        bool `json:"context_only"`
	Bash                               int  `json:"bash_calls"`
	State                              *State
}

func (s *Session) apply(e metadata) {
	if !e.Timestamp.IsZero() {
		s.Updated = e.Timestamp
	}
	switch e.Type {
	case "session":
		s.ID, s.CacheID, s.Dir = e.ID, e.CacheID, e.CWD
		s.Created, s.Interactive = e.Timestamp, e.Interactive
	case "user":
		if !e.ContextOnly {
			s.Asked = e.Timestamp
			if s.Title == "" {
				s.Title = clipTitle(e.Text)
			}
		}
	case "rename":
		s.Named, s.Title = true, e.Title
	case "auto_title":
		if !s.Named {
			s.Named, s.Title = true, e.Title
		}
	case "trace_request":
		s.LastRequest = e.RequestHash
	case "model_call", "worker_usage":
		if e.WorkerDelta != nil {
			s.State.AddWorkers(*e.WorkerDelta)
		} else if e.Type == "model_call" {
			// Root calls are serialized with checkpoints. A later checkpoint
			// replaces these totals, while an interrupted turn keeps them.
			s.State.addCharges(e.charge())
		}
	case "tool_call":
		s.State.Tools++
	case "tool_result":
		s.State.Bash = max(s.State.Bash, e.Bash)
		fallthrough
	case "reminders":
		if e.State != nil {
			s.State.Reminders = e.State.Reminders
		}
	case "tool_batch", "checkpoint", "finish", "fork":
		if e.State != nil {
			workers := s.State.Workers
			s.State = *e.State
			if e.Type != "fork" {
				s.State.IncludeWorkers(workers)
			}
		}
		s.Status = e.Status
	}
}

func Open(path string) (Session, error) { return (Session{Path: path}).refresh("", false) }

// List can disqualify an unrelated session from its first line, even when
// that session doesn't have an index yet. Read the log, not mutable config.
func (s Session) refresh(dir string, interactive bool) (Session, error) {
	info, err := os.Lstat(s.Path)
	if err != nil {
		return Session{}, err
	}
	if !info.IsDir() {
		return Session{}, errors.New("not a session directory")
	}
	f, err := os.Open(s.File(HistoryFile))
	if err != nil {
		return Session{}, err
	}
	defer f.Close()
	if dir != "" || interactive {
		line, _ := bufio.NewReader(f).ReadBytes('\n')
		var h metadata
		if json.Unmarshal(line, &h) == nil && h.Type == "session" && (dir != "" && h.CWD != dir || interactive && !h.Interactive) {
			return Session{}, nil
		}
	}
	x, err := s.indexFor(f)
	if err != nil {
		return Session{}, err
	}
	fresh := x.Session
	if fresh.ID == "" || fresh.ID != filepath.Base(s.Path) || fresh.Dir == "" || fresh.CacheID == "" {
		return Session{}, errors.New("invalid session header")
	}
	fresh.Path, fresh.index = s.Path, x
	return fresh, nil
}

func List(dir string, interactive bool) []Session {
	root := config.Path("sessions")
	entries, _ := os.ReadDir(root)
	var list []Session
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		s, err := (Session{Path: filepath.Join(root, entry.Name())}).refresh(dir, interactive)
		if err != nil || s.Empty() || interactive && !s.Interactive || dir != "" && dir != s.Dir {
			continue
		}
		list = append(list, s)
	}
	slices.SortFunc(list, func(a, b Session) int { return cmp.Or(b.Asked.Compare(a.Asked), b.Updated.Compare(a.Updated)) })
	return list
}

func Find(prefix string) (Session, error) {
	var matches []string
	root := config.Path("sessions")
	entries, _ := os.ReadDir(root)
	for _, entry := range entries {
		if entry.IsDir() && strings.HasPrefix(entry.Name(), prefix) && files.Exists(filepath.Join(root, entry.Name(), HistoryFile)) {
			matches = append(matches, entry.Name())
		}
	}
	if prefix == "" || len(matches) != 1 {
		return Session{}, fmt.Errorf("No single session matches '%s' (see `gohand sessions --all`).", prefix)
	}
	return Open(filepath.Join(root, matches[0]))
}

func (s *Session) Rename(title string) error {
	title = strings.TrimSpace(title)
	if title == "" {
		return errors.New("give the session a title")
	}
	if err := s.Append("rename", Event{"title": title}); err != nil {
		return err
	}
	s.Title = title
	s.Named = true
	return nil
}

func (s Session) checkLocation() error {
	if s.ID == "" || filepath.Base(s.ID) != s.ID || !filepath.IsLocal(s.ID) || s.ID == "." || s.Path != config.Path("sessions", s.ID) {
		return errors.New("invalid session location")
	}
	return nil
}

func (s Session) Remove(trash bool) error {
	if err := s.checkLocation(); err != nil {
		return err
	}
	lock, err := s.Lock()
	if err != nil {
		return err
	}
	defer lock.Close()
	if !trash {
		return os.RemoveAll(s.Path)
	}
	return s.trash()
}

// DiscardEmpty retires an unused terminal session. A second process can have
// saved a turn since the terminal last read it, so recheck under the lock.
func (s Session) DiscardEmpty() error {
	if err := s.checkLocation(); err != nil {
		return err
	}
	return s.WithWriter(func(fresh Session) error {
		if !fresh.Empty() || fresh.Named {
			return nil
		}
		// Shared shell context and manual edits can predate the first prompt.
		if _, err := os.Lstat(fresh.File(TranscriptFile)); !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return fresh.trash()
	})
}

func (s Session) trash() error {
	if err := os.MkdirAll(config.Path("trash"), 0700); err != nil {
		return err
	}
	target := config.Path("trash", s.ID)
	if err := os.Rename(s.Path, target); err != nil {
		return err
	}
	return files.Write(filepath.Join(target, ".trashed-at"), []byte(time.Now().Format(time.RFC3339)))
}

func (s Session) Fork() (Session, error) {
	var branch Session
	err := s.WithWriter(func(parent Session) error {
		var err error
		branch, err = parent.fork()
		return err
	})
	return branch, err
}

func (s Session) fork() (branch Session, err error) {
	c, err := s.Config()
	if err != nil {
		return branch, err
	}
	prompt, err := os.ReadFile(s.File("prompt.md"))
	if err != nil {
		return branch, err
	}
	branch, err = Create(c, s.Interactive, string(prompt))
	if err != nil {
		return branch, err
	}
	defer func() {
		if err != nil {
			os.RemoveAll(branch.Path)
		}
	}()
	for _, name := range []string{TranscriptFile, RecoveryFile, "images", "image-blobs", "log/outputs", ".checkpoints"} {
		src := s.File(name)
		info, e := os.Lstat(src)
		if errors.Is(e, os.ErrNotExist) {
			continue
		}
		if e != nil {
			return branch, e
		}
		if info.IsDir() {
			if e = os.CopyFS(branch.File(name), os.DirFS(src)); e != nil {
				return branch, e
			}
		} else if info.Mode().IsRegular() {
			b, e := os.ReadFile(src)
			if e != nil {
				return branch, e
			}
			if e = files.Write(branch.File(name), b); e != nil {
				return branch, e
			}
		}
	}
	if err = s.copyHistory(branch); err != nil {
		return branch, err
	}
	branch.State = s.State
	branch.State.Reminders = nil
	branch.State.Deadline = 0
	if err = branch.Append("fork", Event{"parent": s.ID, "status": "idle", "state": branch.State}); err != nil {
		return branch, err
	}
	title := s.Title
	if title == "" {
		title = "Untitled"
	}
	if !strings.HasSuffix(title, "(branch)") {
		title += " (branch)"
	}
	if err = branch.Rename(title); err != nil {
		return branch, err
	}
	return Open(branch.Path)
}

// Hold the destination log lock across the copy. The caller removes the
// new branch on any failure. Preserve raw JSON, including integer precision.
func (s Session) copyHistory(branch Session) error {
	f, err := os.OpenFile(branch.File(HistoryFile), os.O_APPEND|os.O_WRONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return err
	}
	w := bufio.NewWriterSize(f, 64<<10)
	err = s.conversation(func(line []byte) {
		var header struct{ Type string }
		if json.Unmarshal(line, &header) != nil || header.Type == "" || header.Type == "session" || strings.HasPrefix(header.Type, "trace_") {
			return
		}
		w.Write(line)
		if line[len(line)-1] != '\n' {
			w.WriteByte('\n')
		}
	})
	return errors.Join(err, w.Flush(), f.Close())
}
