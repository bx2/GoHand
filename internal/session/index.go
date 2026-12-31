package session

import (
	"bufio"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"gohand/internal/files"
	"gohand/internal/model"
)

// metadata.json is disposable. Each snapshot describes a complete prefix of
// the append-only log. Keep the snapshot immutable: a Session is copied to the
// UI while the worker advances a separate copy of the active conversation.
const indexFile = "metadata.json"
const indexVersion = 3 // Earlier indexes omit anchor versions.

type span struct{ Start, End int64 }

type historyPrefix struct {
	Device, Inode    uint64
	Offset, Modified int64
	Boundary         string
}

type historyIndex struct {
	AnchorVersions []int
	Version        int
	historyPrefix
	Session       Session
	Calls, Traces []span
	CallTimes     []time.Time // parallel to Calls; preserves sub-second cutoffs
	ToolStart     int64       // start of an uncheckpointed batch; zero between batches
}

// AnchorVersions includes rewound turns. The append-only assistant events,
// not the editable or compacted model transcript, own the numbering.
func (s Session) AnchorVersions() []int {
	if s.index == nil {
		return nil
	}
	return slices.Clone(s.index.AnchorVersions)
}

type storedIndex struct {
	Checksum string
	Data     json.RawMessage
}

func readIndex(path string) *historyIndex {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}
	var disk storedIndex
	if files.ReadJSON(path, &disk) != nil || disk.Checksum != fmt.Sprintf("%x", sha256.Sum256(disk.Data)) {
		return nil
	}
	var index historyIndex
	if json.Unmarshal(disk.Data, &index) != nil || index.Version != indexVersion || len(index.CallTimes) != len(index.Calls) || index.ToolStart < 0 || index.ToolStart > index.Offset {
		return nil
	}
	// Never use invalid file offsets for seeking or sizing a buffer.
	for _, spans := range [][]span{index.Calls, index.Traces} {
		var end int64
		for _, row := range spans {
			if row.Start < end || row.Start >= row.End || row.End > index.Offset {
				return nil
			}
			end = row.End
		}
	}
	return &index
}

func (x *historyIndex) store(path string) {
	if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
		return
	}
	data, err := json.Marshal(x)
	if err != nil {
		return
	}
	raw, err := json.Marshal(storedIndex{fmt.Sprintf("%x", sha256.Sum256(data)), data})
	if err == nil {
		_ = files.Write(path, raw) // read-only sessions still work
	}
}

// Check the start and the old append boundary before consuming a longer
// file. In particular, do not continue a torn final entry as a new record.
func boundary(f *os.File, offset int64) string {
	if offset <= 0 {
		return ""
	}
	const n = 4096
	var buf [2 * n]byte
	first := min(offset, n)
	if _, err := f.ReadAt(buf[:first], 0); err != nil {
		return ""
	}
	last := min(offset-first, n)
	if last > 0 {
		if _, err := f.ReadAt(buf[first:first+last], offset-last); err != nil {
			return ""
		}
	}
	if buf[first+last-1] != '\n' {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256(buf[:first+last]))
}

func prefixAt(f *os.File, info os.FileInfo) historyPrefix {
	stat := info.Sys().(*syscall.Stat_t)
	return historyPrefix{Device: uint64(stat.Dev), Inode: uint64(stat.Ino), Offset: info.Size(),
		Modified: info.ModTime().UnixNano(), Boundary: boundary(f, info.Size())}
}

func (x historyPrefix) matches(f *os.File, info os.FileInfo) bool {
	stat := info.Sys().(*syscall.Stat_t)
	if x.Boundary == "" || x.Offset <= 0 || x.Offset > info.Size() || x.Device != uint64(stat.Dev) || x.Inode != uint64(stat.Ino) {
		return false
	}
	if x.Offset == info.Size() && x.Modified != info.ModTime().UnixNano() {
		return false
	}
	return boundary(f, x.Offset) == x.Boundary
}

// Read one stable prefix. Appenders serialize a complete record (including
// rollback of short writes) with flock. Don't block them while replaying it.
func historyStat(f *os.File) (os.FileInfo, error) {
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_SH); err != nil {
		return nil, err
	}
	info, err := f.Stat()
	syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return info, err
}

func (s Session) indexFor(f *os.File) (*historyIndex, error) {
	info, err := historyStat(f)
	if err != nil {
		return nil, err
	}
	return s.indexAt(f, info)
}

func (s Session) indexAt(f *os.File, info os.FileInfo) (*historyIndex, error) {
	old := s.index
	if old == nil {
		old = readIndex(s.File(indexFile))
	}
	next := historyIndex{Version: indexVersion, Session: Session{State: State{Known: true}}}
	if old != nil && old.matches(f, info) && old.Session.ID == filepath.Base(s.Path) {
		if old.Offset == info.Size() {
			return old, nil
		}
		next = *old
		next.AnchorVersions = slices.Clone(old.AnchorVersions)
		next.Calls = slices.Clip(next.Calls)
		next.CallTimes = slices.Clip(next.CallTimes)
		next.Traces = slices.Clip(next.Traces)
	}
	err := readRange(bufio.NewReaderSize(nil, 64<<10), f, next.Offset, info.Size(), func(line []byte) {
		pos := span{next.Offset, next.Offset + int64(len(line))}
		next.Offset = pos.End
		var e metadata
		if json.Unmarshal(line, &e) != nil {
			return
		}
		next.Session.apply(e)
		switch e.Type {
		case "assistant":
			for _, id := range e.AnchorIDs {
				if id == len(next.AnchorVersions)+1 {
					next.AnchorVersions = append(next.AnchorVersions, 0)
				}
				if id > 0 && id <= len(next.AnchorVersions) {
					next.AnchorVersions[id-1]++
				}
			}
		case "tool_batch":
			next.ToolStart = pos.Start
		case "checkpoint", "finish":
			next.ToolStart = 0
		case "model_call":
			next.Calls = append(next.Calls, pos)
			next.CallTimes = append(next.CallTimes, e.Timestamp)
		case "fork":
			next.CallTimes = nil
			next.Calls = nil // copies aren't additional charges
		case "trace_request":
			// Only the old inline format can dwarf the conversation. The new
			// references are smaller than the cost of another seek per request.
			if len(line) > 4096 {
				next.Traces = append(next.Traces, pos)
			}
		}
	})
	if err != nil {
		return nil, err
	}
	if next.Offset != info.Size() {
		return nil, io.ErrUnexpectedEOF
	}
	next.historyPrefix = prefixAt(f, info)
	if next.Boundary != "" && next.Session.ID == filepath.Base(s.Path) {
		next.store(s.File(indexFile))
	}
	return &next, nil
}

func readRange(r *bufio.Reader, f *os.File, start, end int64, fn func([]byte)) error {
	r.Reset(io.NewSectionReader(f, start, end-start))
	for {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 {
			fn(line)
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// Only an interrupted exchange needs replay. Read the same stable prefix
// as the session metadata, not concurrent appends from a running writer.
func (s Session) HasToolProgress() bool { return s.index != nil && s.index.ToolStart > 0 }

// ToolProgress returns the journaled batch and its position in a transcript
// published before the next checkpoint. A mid-turn edit can move the batch.
func (s Session) ToolProgress(provider string) (tail []Event, start int, err error) {
	if !s.HasToolProgress() {
		return nil, 0, nil
	}
	f, err := os.Open(s.File(HistoryFile))
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	start = s.State.Count
	err = readRange(bufio.NewReaderSize(nil, 64<<10), f, s.index.ToolStart, s.index.Offset, func(line []byte) {
		var e Event
		if json.Unmarshal(line, &e) != nil {
			return
		}
		switch e.String("type") {
		case "tool_batch":
			tail = e.Objects("items")
		case "context_edit":
			if e.String("when") == "mid-turn" {
				start = e.Int("after")
			}
		case "tool_result":
			tail = append(tail, model.ImageToolResult(provider, e.String("id"), e.String("result"), e.Get("image")))
		}
	})
	if err == nil && len(tail) == 0 {
		return nil, 0, fmt.Errorf("missing tool batch in session history")
	}
	return tail, start, err
}

// Skip the diagnostic payloads without changing or copying an old log.
func (s Session) conversation(fn func([]byte)) error {
	f, err := os.Open(s.File(HistoryFile))
	if err != nil {
		return err
	}
	defer f.Close()
	x, err := s.indexFor(f)
	if err != nil {
		return err
	}
	return x.conversation(f, fn)
}

func (x *historyIndex) conversation(f *os.File, fn func([]byte)) error {
	r := bufio.NewReaderSize(nil, 64<<10)
	var start int64
	for _, skip := range x.Traces {
		if err := readRange(r, f, start, skip.Start, fn); err != nil {
			return err
		}
		start = skip.End
	}
	return readRange(r, f, start, x.Offset, fn)
}

// ModelCalls reads original usage rows directly. Keep each timestamp, price
// and token count separate: the time cutoff and long-context rate vary per call.
func (s Session) ModelCalls(since time.Time, add func(model string, usage Usage, known bool)) error {
	f, err := os.Open(s.File(HistoryFile))
	if err != nil {
		return err
	}
	defer f.Close()
	x, err := s.indexFor(f)
	if err != nil {
		return err
	}
	var buf []byte
	// Appends need not be chronological, including after clock changes.
	for i, row := range x.Calls {
		if x.CallTimes[i].Before(since) {
			continue
		}
		var call struct {
			Type, Model string
			Timestamp   time.Time
			Usage
			Price *float64 `json:"cost_usd"`
		}
		size := int(row.End - row.Start)
		buf = slices.Grow(buf[:0], size)[:size]
		if _, err := f.ReadAt(buf, row.Start); err != nil {
			return err
		}
		if json.Unmarshal(buf, &call) != nil || call.Type != "model_call" || call.Timestamp.Before(since) {
			continue
		}
		u := call.Usage
		u.Calls = 1
		if call.Price != nil {
			u.Cost = *call.Price
		}
		add(call.Model, u, call.Price != nil)
	}
	return nil
}
