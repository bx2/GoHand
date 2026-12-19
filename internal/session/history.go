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
	Calls   int     `json:"model_calls"`
	Tools   int     `json:"tool_calls"`
	Input   int     `json:"input_tokens"`
	Cached  int     `json:"cached_tokens"`
	Written int     `json:"cache_write_tokens"`
	Output  int     `json:"output_tokens"`
	Cost    float64 `json:"cost_usd"`
}

func (u Usage) Fields() obj.Object {
	return obj.Object{"model_calls": u.Calls, "tool_calls": u.Tools, "input_tokens": u.Input, "cached_tokens": u.Cached, "cache_write_tokens": u.Written, "output_tokens": u.Output, "cost_usd": u.Cost}
}

type State struct {
	Fresh bool `json:"fresh,omitempty"`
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
	Path, ID, CacheID, Dir, Title, Status string
	LastRequest                           string
	Interactive, Named                    bool
	Created, Asked, Updated               time.Time
	State                                 State
}

func (s Session) File(name string) string          { return filepath.Join(s.Path, name) }
func (s Session) Config() (config.Config, error)   { return config.Read(s.File("config.json")) }
func (s Session) Lock() (*os.File, error)          { return files.Lock(s.File(".lock"), false) }
func (s Session) SaveConfig(c config.Config) error { return files.WriteJSON(s.File("config.json"), c) }
func (s Session) Empty() bool                      { return s.Asked.IsZero() && s.State.Turn == 0 }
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

func (s Session) Append(kind string, fields Event) error {
	e := fields.With(Event{"type": kind, "timestamp": time.Now().UTC().Format(time.RFC3339Nano), "turn": s.State.Turn})
	return appendEvent(s.File(HistoryFile), e)
}

func appendEvent(path string, e Event) error {
	b, err := obj.JSON(e, "")
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	// Leave a torn final entry in place, but never let it swallow a new entry.
	if stat, err := f.Stat(); err == nil && stat.Size() > 0 {
		var last [1]byte
		if _, err = f.ReadAt(last[:], stat.Size()-1); err != nil {
			return err
		}
		if last[0] != '\n' {
			b = append([]byte{'\n'}, b...)
		}
	}
	_, err = f.Write(b)
	return err
}

func Create(c config.Config, interactive bool, prompt string) (Session, error) {
	now := time.Now()
	id := now.Format("20060102-150405") + "-" + files.ID(3)
	s := Session{ID: id, Path: config.Path("sessions", id), CacheID: files.UUIDHex(), Created: now, Dir: c.Dir, Interactive: interactive, State: State{Known: true}}
	if err := os.MkdirAll(config.Path("sessions"), 0700); err != nil {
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
	f, err := os.Open(filepath.Join(path, HistoryFile))
	if err != nil {
		return err
	}
	defer f.Close()
	in := bufio.NewReader(f)
	for {
		line, err := in.ReadBytes('\n')
		if len(line) > 0 {
			var e T
			if json.Unmarshal(line, &e) == nil {
				fn(e)
			}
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
	err := visit(s.Path, func(e Event) { events = append(events, e) })
	return events, err
}

// ModelCalls returns only calls made in this session. Forks copy their
// parent's log, including any earlier fork markers; rewinds do not undo costs.
func (s Session) ModelCalls(since time.Time, add func(model string, usage Usage, known bool)) error {
	type record struct {
		Type, Model string
		Timestamp   time.Time
		Usage
		Price *float64 `json:"cost_usd"`
	}
	var calls []record
	err := visit(s.Path, func(e record) {
		switch e.Type {
		case "fork":
			calls = nil
		case "model_call":
			if !e.Timestamp.Before(since) {
				calls = append(calls, e)
			}
		}
	})
	if err != nil {
		return err
	}
	for _, call := range calls {
		u := call.Usage
		u.Calls = 1
		if call.Price != nil {
			u.Cost = *call.Price
		}
		add(call.Model, u, call.Price != nil)
	}
	return nil
}

func (s Session) Visible() []Event {
	var events []Event
	var users []int
	_ = visit(s.Path, func(e Event) {
		switch e.String("type") {
		case "rewind":
			n := e.Int("users")
			if n >= 0 && n < len(users) {
				events = events[:users[n]]
				users = users[:n]
			}
			return
		case "user":
			if !e.Bool("context_only") && !e.Bool("queued") {
				users = append(users, len(events))
			}
		case "finish":
			if e.String("outcome") != "interrupted" {
				events = append(events, e.Pick("type", "outcome", "timestamp", "summary"))
			}
			return
		case "assistant", "reasoning", "tool_call", "tool_result", "context_edit", "interrupt", "compaction", "shell":
		default:
			return
		}
		events = append(events, e)
	})
	return events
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

type metadata struct {
	RequestHash                        string `json:"sha256"`
	Type, ID, CWD, Status, Title, Text string
	CacheID                            string    `json:"session_id"`
	Timestamp                          time.Time `json:"timestamp"`
	Interactive                        bool
	ContextOnly                        bool `json:"context_only"`
	State                              *State
}

func Open(path string) (Session, error) {
	s := Session{Path: path, State: State{Known: true}}
	info, err := os.Lstat(path)
	if err != nil {
		return s, err
	}
	if !info.IsDir() {
		return s, errors.New("not a session directory")
	}
	err = visit(path, func(e metadata) {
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
		case "checkpoint", "finish", "fork":
			if e.State != nil {
				s.State = *e.State
			}
			s.Status = e.Status
		}
	})
	if err == nil && (s.ID == "" || s.ID != filepath.Base(path) || s.Dir == "" || s.CacheID == "") {
		err = errors.New("invalid session header")
	}
	return s, err
}

// Prompts is the input history, including queued messages, but not shell
// output shared with the model. Rewind indices count only primary messages.
func (s Session) Prompts() []string {
	type line struct {
		Type, Text  string
		Queued      bool
		ContextOnly bool `json:"context_only"`
		Users       int
	}
	var prompts []string
	var starts []int
	_ = visit(s.Path, func(e line) {
		switch e.Type {
		case "user":
			if !e.ContextOnly {
				if !e.Queued {
					starts = append(starts, len(prompts))
				}
				prompts = append(prompts, e.Text)
			}
		case "rewind":
			if e.Users >= 0 && e.Users < len(starts) {
				prompts = prompts[:starts[e.Users]]
				starts = starts[:e.Users]
			}
		}
	})
	return prompts
}

func List(dir string, interactive bool) []Session {
	root := config.Path("sessions")
	entries, _ := os.ReadDir(root)
	var list []Session
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		s, err := Open(filepath.Join(root, entry.Name()))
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

func (s Session) Remove(trash bool) error { return s.remove(trash, false) }

// DiscardEmpty retires an unused terminal session. A second process can have
// saved a turn since the terminal last read it, so check under the writer lock.
func (s Session) DiscardEmpty() error { return s.remove(true, true) }

func (s Session) remove(trash, onlyEmpty bool) error {
	if s.ID == "" || filepath.Base(s.ID) != s.ID || !filepath.IsLocal(s.ID) || s.ID == "." || s.Path != config.Path("sessions", s.ID) {
		return errors.New("invalid session location")
	}
	lock, err := s.Lock()
	if err != nil {
		return err
	}
	defer lock.Close()
	if onlyEmpty {
		fresh, err := Open(s.Path)
		if err != nil {
			return err
		}
		if !fresh.Empty() || fresh.Named {
			return nil
		}
		// Shared shell context and manual edits can predate the first prompt.
		if _, err := os.Lstat(s.File("transcript.json")); !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if !trash {
		return os.RemoveAll(s.Path)
	}
	if err = os.MkdirAll(config.Path("trash"), 0700); err != nil {
		return err
	}
	target := config.Path("trash", s.ID)
	if err = os.Rename(s.Path, target); err != nil {
		return err
	}
	return files.Write(filepath.Join(target, ".trashed-at"), []byte(time.Now().Format(time.RFC3339)))
}

func (s Session) Fork() (branch Session, err error) {
	lock, err := s.Lock()
	if err != nil {
		return branch, err
	}
	defer lock.Close()
	s, err = Open(s.Path)
	if err != nil {
		return branch, err
	}
	c, err := s.Config()
	if err != nil {
		return branch, err
	}
	branch, err = Create(c, s.Interactive, files.Text(s.File("prompt.md")))
	if err != nil {
		return branch, err
	}
	defer func() {
		if err != nil {
			os.RemoveAll(branch.Path)
		}
	}()
	for _, name := range []string{"transcript.json", ".last-good.json", "images", "image-blobs", "log/outputs", "snapshots.git", ".checkpoints"} {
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
	var writeErr error
	err = visit(s.Path, func(e Event) {
		if writeErr == nil && e != nil && e.String("type") != "session" && !strings.HasPrefix(e.String("type"), "trace_") {
			writeErr = appendEvent(branch.File(HistoryFile), e)
		}
	})
	if err != nil || writeErr != nil {
		return branch, errors.Join(err, writeErr)
	}
	branch.State = s.State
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
