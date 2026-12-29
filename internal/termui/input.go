// Package termui provides the small amount of terminal machinery the chat UI
// needs. All reads and writes are on one thread, including around $EDITOR.
package termui

import (
	"bytes"
	"fmt"
	"os"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

const (
	Esc      = "\x1b"
	Enter    = "\r"
	AltEnter = Esc + Enter
	Up       = "\x1b[A"
	Down     = "\x1b[B"
	Left     = "\x1b[D"
	Right    = "\x1b[C"
	PgUp     = "\x1b[5~"
	PgDn     = "\x1b[6~"
	FocusIn  = "\x1b[I"
	FocusOut = "\x1b[O"
	End      = "\x1b[F"
	Lower    = "\x1b<"
	Raise    = "\x1b>"
	Smaller  = "\x1b-"
	Larger   = "\x1b="
	Slower   = "\x1b;"
	Faster   = "\x1b'"
	Paste    = "\x1b[200~"
	endPaste = "\x1b[201~"

	statusPrefix       = "\x1b]7501;?"
	statusQuery        = statusPrefix + "\x1b\\"
	statusCapabilities = statusPrefix + ":"
)

var mappings = map[string]string{"\x1bOA": Up, "\x1bOB": Down, "\x1bOC": Right, "\x1bOD": Left, "\x1bOH": "\x01", "\x1bOF": End, "\x1b[H": "\x01", "\x1b[1;5F": End, "\x1b[1~": "\x01", "\x1b[4~": End, "\x1b[1;5D": "\x1bb", "\x1b[1;5C": "\x1bf", "\x1b[1;3D": "\x1bb", "\x1b[1;3C": "\x1bf"}

func init() {
	// Enter modifiers: Shift, Alt, Ctrl, and Super (Command).
	for mod, key := range map[int]string{2: "\n", 3: AltEnter, 5: "\n", 9: Enter} {
		mappings[fmt.Sprintf("\x1b[13;%du", mod)] = key
		mappings[fmt.Sprintf("\x1b[27;%d;13~", mod)] = key
	}
	// Terminals can report Alt+punctuation as CSI u or modifyOtherKeys
	// instead of an Escape prefix. Keep the shifted effort keys separate.
	for key, shifted := range map[string]byte{Slower: ':', Faster: '"', Smaller: '_', Larger: '+'} {
		mappings[fmt.Sprintf("\x1b[%d;3u", key[1])] = key
		mappings[fmt.Sprintf("\x1b[27;3;%d~", key[1])] = key
		mappings[fmt.Sprintf("\x1b[%d:%d;3u", key[1], shifted)] = key
	}
	for key, base := range map[string]byte{Lower: ',', Raise: '.'} {
		value := key[1]
		for _, pair := range [][2]byte{{value, 3}, {value, 4}, {base, 4}} {
			mappings[fmt.Sprintf("\x1b[%d;%du", pair[0], pair[1])] = key
			mappings[fmt.Sprintf("\x1b[27;%d;%d~", pair[1], pair[0])] = key
		}
		mappings[fmt.Sprintf("\x1b[%d:%d;4u", base, value)] = key
	}
}

// CursorStyle values are DECSCUSR parameters.
type CursorStyle int

const (
	CursorDefault CursorStyle = 0
	CursorBlock   CursorStyle = 2
	CursorBar     CursorStyle = 6
)

type Terminal struct {
	old                *term.State
	buf                []byte
	Mouse              bool
	Graphics           bool
	NativeStatus       bool
	cellAspect         float64
	shown              []Placement
	Width, Height      int
	prev               []string
	cursor             CursorStyle
	tty                bool
	title, state, kind string
}

func (t *Terminal) Size() {
	w, h := 80, 24
	var aspect float64
	if size, err := unix.IoctlGetWinsize(1, unix.TIOCGWINSZ); err == nil && size.Col > 0 && size.Row > 0 {
		w, h = int(size.Col), int(size.Row)
		if size.Xpixel > 0 && size.Ypixel > 0 {
			aspect = (float64(size.Ypixel) / float64(h)) / (float64(size.Xpixel) / float64(w))
		}
	}
	if t.Width != w || t.Height != h || t.cellAspect != aspect {
		t.cellAspect = aspect
		t.Reset()
	}
	t.Width, t.Height = max(10, w), max(5, h)
}

func (t *Terminal) Start() error {
	old, err := term.MakeRaw(0)
	if err != nil {
		return err
	}
	t.old = old
	t.tty = term.IsTerminal(1)
	t.Graphics = t.tty && supportsGraphics()
	t.Size()
	t.Reset()
	fmt.Print("\x1b[?1049h\x1b[?7l\x1b[?2004h\x1b[?1004h\x1b[?25l\x1b[2J")
	t.SetMouse(t.Mouse)
	return nil
}

func (t *Terminal) Reset() { t.prev = nil }
func (t *Terminal) SetMouse(on bool) {
	t.Mouse = on
	if on {
		fmt.Print("\x1b[?1000h\x1b[?1003h\x1b[?1006h")
	} else {
		fmt.Print("\x1b[?1000l\x1b[?1002l\x1b[?1003l\x1b[?1006l")
	}
}

func (t *Terminal) Close() {
	if t.old == nil {
		return
	}
	var out strings.Builder
	t.paintImages(&out, nil)
	t.Graphics = false
	out.WriteString(t.clearStatus())
	t.tty = false
	fmt.Print(out.String(), t.setCursorStyle(CursorDefault), "\x1b[0m\x1b[?1000l\x1b[?1002l\x1b[?1003l\x1b[?1006l\x1b[?1004l\x1b[?2004l\x1b[?7h\x1b[?25h\x1b[?1049l")
	term.Restore(0, t.old)
	t.old = nil
}

func (t *Terminal) Status(title, state, kind string) {
	if seq := t.setStatus(title, state, kind); seq != "" {
		fmt.Print(seq)
	}
}

// Keep OSC 7501 independent of the title so animation never repeats a report.
func (t *Terminal) setStatus(title, state, kind string) string {
	if !t.tty {
		return ""
	}
	var out strings.Builder
	if t.state == "" {
		out.WriteString("\x1b[22;0t") // Save the shell's icon and window titles.
		out.WriteString(statusQuery)  // Ask whether the terminal displays status.
	}
	if title != t.title {
		t.title = title
		// Neither a session name nor a directory may terminate OSC 0.
		title = strings.Map(func(r rune) rune {
			if !unicode.IsPrint(r) {
				return ' '
			}
			return r
		}, title)
		out.WriteString(ansi.SetIconNameWindowTitle(strings.Join(strings.Fields(title), " ")))
	}
	if state != t.state || kind != t.kind {
		t.state, t.kind = state, kind
		out.WriteString("\x1b]7501;state=" + state + ":app=gohand")
		if kind != "" {
			out.WriteString(":kind=" + kind)
		}
		out.WriteByte('\a')
	}
	return out.String()
}

func (t *Terminal) clearStatus() string {
	if t.state == "" {
		return ""
	}
	t.NativeStatus = false
	t.title, t.state, t.kind = "", "", ""
	return "\x1b]7501;state=clear\a\x1b[23;0t"
}

func (t *Terminal) read(timeout int) (bool, error) {
	fd := []unix.PollFd{{Fd: 0, Events: unix.POLLIN}}
	n, err := unix.Poll(fd, timeout)
	if err == unix.EINTR {
		return false, nil
	}
	if err != nil || n == 0 {
		return false, err
	}
	var raw [16384]byte
	n, err = os.Stdin.Read(raw[:])
	t.buf = append(t.buf, raw[:n]...)
	return n > 0, err
}

func (t *Terminal) Read(timeout int) ([]string, error) {
	if len(t.buf) == 0 {
		if ok, err := t.read(timeout); !ok || err != nil {
			return nil, err
		}
	}
	var keys []string
	for len(t.buf) > 0 {
		key, n := decode(t.buf)
		if n == 0 {
			if partialStatusReply(t.buf) {
				if err := t.finishStatusReply(t.read); err != nil {
					return nil, err
				}
				continue
			}
			ok, err := t.read(42)
			if err != nil {
				return nil, err
			}
			if ok {
				continue
			}
			if bytes.HasPrefix(t.buf, []byte(Paste)) {
				break
			}
			key, n = string(t.buf[:1]), 1
		}
		t.buf = t.buf[n:]
		// Terminals can echo the query or append a capability list.
		if key == statusQuery || key == statusPrefix+"\a" || strings.HasPrefix(key, statusCapabilities) {
			t.NativeStatus = true
			continue
		}
		if mapped, ok := mappings[key]; ok {
			key = mapped
		}
		keys = append(keys, key)
	}
	return keys, nil
}

// Keep fragmented replies across read timeouts once we can distinguish
// the OSC introducer from a standalone Escape key.
func partialStatusReply(b []byte) bool {
	return len(b) >= 2 && bytes.HasPrefix([]byte(statusQuery), b) ||
		len(b) < 4096 && bytes.HasPrefix(b, []byte(statusCapabilities))
}

// Bound the whole wait, not each read. On timeout, keep input received
// after the original fragment and any keyboard controls already present.
func (t *Terminal) finishStatusReply(read func(int) (bool, error)) error {
	fragment := len(t.buf)
	deadline := time.Now().Add(200 * time.Millisecond)
	for partialStatusReply(t.buf) {
		remaining := time.Until(deadline).Milliseconds()
		if remaining <= 0 {
			break
		}
		ok, err := read(int(remaining))
		if err != nil {
			return err
		}
		if !ok {
			break
		}
		if _, n := decode(t.buf); n != 0 {
			return nil
		}
	}
	for i := 2; i < fragment; i++ {
		c := t.buf[i]
		if c == 27 && i == fragment-1 {
			break
		} // Possible split ST.
		if c < 32 || c == 127 {
			fragment = i
			break
		}
	}
	t.buf = t.buf[fragment:]
	return nil
}

func decode(b []byte) (string, int) {
	if b[0] != 27 {
		if !utf8.FullRune(b) {
			return "", 0
		}
		_, n := utf8.DecodeRune(b)
		return string(b[:n]), n
	}
	if len(b) < 2 {
		return "", 0
	}
	if bytes.HasPrefix(b, []byte(Paste)) {
		if i := bytes.Index(b, []byte(endPaste)); i >= 0 {
			return string(b[:i]), i + len(endPaste)
		}
		return "", 0
	}
	switch b[1] {
	case '[', 'O':
		for i := 2; i < len(b); i++ {
			if b[i] >= 64 && b[i] <= 126 {
				return string(b[:i+1]), i + 1
			}
		}
		return "", 0
	case ']':
		for i := 2; i < len(b); i++ {
			if b[i] == 7 || b[i] == '\\' && b[i-1] == 27 {
				return string(b[:i+1]), i + 1
			}
		}
		return "", 0
	case 27:
		return Esc, 1
	}
	if b[1] < 32 && b[1] != '\r' {
		return Esc, 1
	}
	return string(b[:2]), 2
}

func (t *Terminal) setCursorStyle(style CursorStyle) string {
	if t.cursor == style {
		return ""
	}
	t.cursor = style
	return ansi.SetCursorStyle(int(style))
}

// Paint touches only changed rows and retains the frame for the next comparison.
func (t *Terminal) Paint(rows []string, x, y int, style CursorStyle, images []Placement) {
	fmt.Print(t.paint(rows, x, y, style, images))
}

func (t *Terminal) paint(rows []string, x, y int, style CursorStyle, images []Placement) string {
	var out strings.Builder
	out.WriteString("\x1b[?25l")
	out.WriteString(t.setCursorStyle(style))
	for i, line := range rows {
		if i < len(t.prev) && t.prev[i] == line {
			continue
		}
		fmt.Fprintf(&out, "\x1b[%d;1H\x1b[0m\x1b[2K%s\x1b[0m", i+1, line)
	}
	t.paintImages(&out, images)
	if y >= 0 {
		fmt.Fprintf(&out, "\x1b[%d;%dH\x1b[?25h", y+1, x+1)
	}
	t.prev = rows
	return out.String()
}
