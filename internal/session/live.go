package session

import (
	"bufio"
	"os"
)

// LiveTimeline follows one open conversation. The initial read uses the normal
// index (including legacy trace skips). Following appends needs only the stable
// prefix, not a rewrite of metadata.json on every progress notification.
type LiveTimeline struct {
	prefix historyPrefix
	t      Timeline
}

// Refresh returns the visible events and how many leading events survived
// unchanged. The slice belongs to the view until its next refresh.
func (v *LiveTimeline) Refresh(s Session) ([]Event, int, error) {
	f, err := os.Open(s.File(HistoryFile))
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	info, err := historyStat(f)
	if err != nil {
		return nil, 0, err
	}
	if !v.prefix.matches(f, info) {
		x, err := s.indexAt(f, info)
		if err != nil {
			return nil, 0, err
		}
		var t Timeline
		if err := x.conversation(f, t.replay(true, nil)); err != nil {
			return nil, 0, err
		}
		*v = LiveTimeline{prefix: x.historyPrefix, t: t}
		return t.visible, 0, nil
	}
	kept := len(v.t.visible)
	if v.prefix.Offset != info.Size() {
		replay := v.t.replay(true, &kept)
		err = readRange(bufio.NewReader(nil), f, v.prefix.Offset, info.Size(), func(line []byte) {
			replay(line)
			// A rewind and replacement can leave the final length unchanged.
			kept = min(kept, len(v.t.visible))
		})
		if err != nil {
			*v = LiveTimeline{}
			return nil, 0, err
		}
		v.prefix = prefixAt(f, info)
	}
	return v.t.visible, kept, nil
}
