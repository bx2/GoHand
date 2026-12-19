package termui

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/png"
	"math/rand/v2"
	"strings"
	"testing"
)

func TestGraphicsDetection(t *testing.T) {
	for _, k := range []string{"TERM_PROGRAM", "TMUX", "STY", "ZELLIJ", "ZELLIJ_SESSION_NAME"} {
		t.Setenv(k, "")
	}
	t.Setenv("KITTY_WINDOW_ID", "1") // May be inherited by a nested terminal.
	for _, tc := range []struct {
		term, program, mux string
		want               bool
	}{
		{"xterm-kitty", "", "", true}, {"xterm-kitty", "kitty", "", true}, {"xterm-ghostty", "ghostty", "", true},
		{"xterm-256color", "", "", false}, {"dumb", "kitty", "", false}, {"", "", "", false},
		{"xterm-kitty", "vscode", "", false}, {"screen-256color", "kitty", "", false}, {"tmux-256color", "", "", false},
		{"xterm-kitty", "", "TMUX", false}, {"xterm-kitty", "", "STY", false}, {"xterm-ghostty", "ghostty", "ZELLIJ", false},
	} {
		t.Run(tc.term+"-"+tc.program+"-"+tc.mux, func(t *testing.T) {
			t.Setenv("TERM", tc.term)
			t.Setenv("TERM_PROGRAM", tc.program)
			if tc.mux != "" {
				t.Setenv(tc.mux, "1")
			}
			if supportsGraphics() != tc.want {
				t.Error("unexpected graphics detection")
			}
		})
	}
}

func TestThumbnailTransmission(t *testing.T) {
	if NewThumbnail([]byte("\x89PNG\r\n\x1a\n\x1b_Gf=100;garbage\x1b\\")) != nil {
		t.Fatal("accepted corrupt PNG")
	}
	src := image.NewRGBA(image.Rect(0, 0, 640, 240))
	r := rand.New(rand.NewPCG(123, 456))
	for i := range src.Pix {
		src.Pix[i] = byte(r.Uint32())
	}
	var input bytes.Buffer
	if err := png.Encode(&input, src); err != nil {
		t.Fatal(err)
	}
	thumb := NewThumbnail(input.Bytes())
	if thumb == nil || thumb.id <= 0 {
		t.Fatal("no thumbnail")
	}
	chunks := strings.Split(strings.TrimSuffix(thumb.transmit, "\x1b\\"), "\x1b\\")
	if len(chunks) < 2 {
		t.Fatal("expected multiple chunks")
	}
	var payload strings.Builder
	for i, chunk := range chunks {
		header, part, ok := strings.Cut(chunk, ";")
		if !ok || !strings.HasPrefix(header, "\x1b_G") || !strings.Contains(header, "q=2") || len(part) > 4096 || len(part)%4 != 0 {
			t.Fatal("invalid chunk", i, len(part))
		}
		if i == 0 && (!strings.Contains(header, "f=100") || !strings.Contains(header, fmt.Sprintf("i=%d", thumb.id))) {
			t.Fatal("invalid initial chunk", header)
		}
		if strings.Contains(header, "m=0") != (i == len(chunks)-1) {
			t.Fatal("wrong final chunk", header)
		}
		payload.WriteString(part)
	}
	decoded, err := png.Decode(base64.NewDecoder(base64.StdEncoding, strings.NewReader(payload.String())))
	if err != nil || decoded.Bounds() != image.Rect(0, 0, 320, 120) {
		t.Fatal("invalid downsampled image", err)
	}
}

func TestThumbnailPaint(t *testing.T) {
	a, b := &Thumbnail{id: 101, width: 640, height: 320, transmit: "PIXELS-A"}, &Thumbnail{id: 102, width: 80, height: 160, transmit: "PIXELS-B"}
	screen := Terminal{Width: 80, Height: 30, Graphics: true}
	ps, h := screen.ImageStrip([]*Thumbnail{a, b}, 27, 5)
	if h != 5 || len(ps) != 2 || ps[0].Columns != 20 || ps[1].Columns != 5 || ps[1].X < ps[0].Columns+ps[0].X {
		t.Fatal(ps, h)
	}
	rows := make([]string, 30)
	paint := func(ps []Placement) string { return screen.paint(rows, 6, 27, CursorBar, ps) }
	first := paint(ps)
	if strings.Count(first, "PIXELS-") != 2 || strings.Count(first, "a=p,") != 2 || !strings.HasSuffix(first, "\x1b[28;7H\x1b[?25h") {
		t.Fatal("invalid first paint")
	}
	if strings.Contains(paint(ps), "\x1b_G") {
		t.Fatal("repainted unchanged previews")
	}
	next, _ := screen.ImageStrip([]*Thumbnail{b}, 26, 5)
	moved := paint(next)
	if strings.Contains(moved, "PIXELS") || !strings.Contains(moved, "a=d,d=I,i=101,q=2") || !strings.Contains(moved, "a=p,i=102,p=1,") {
		t.Fatal("wrong deletion or placement", moved)
	}
	screen.Reset()
	if got := paint(next); !strings.Contains(got, "PIXELS-B") || strings.Contains(got, "PIXELS-A") {
		t.Fatal("redraw failed")
	}
	if got := paint(nil); strings.Count(got, "a=d,d=I,i=102,q=2") != 1 || strings.Contains(paint(nil), "\x1b_G") {
		t.Fatal("stale image")
	}
	screen = Terminal{Width: 80, Height: 30}
	if strip, h := screen.ImageStrip([]*Thumbnail{a}, 27, 5); len(strip) != 0 || h != 0 {
		t.Fatal("reserved rows on unsupported terminal")
	}
	screen.Reset()
	fallback := paint(ps)
	plain := Terminal{Width: 80, Height: 30}
	if fallback != plain.paint(rows, 6, 27, CursorBar, nil) {
		t.Fatal("changed marker-only paint")
	}
}
