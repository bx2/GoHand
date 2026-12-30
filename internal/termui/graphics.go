package termui

import (
	"bytes"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"math"
	"math/rand/v2" // Kitty image IDs only. // nosemgrep: go.lang.security.audit.crypto.math_random.math-random-used
	"os"
	"slices"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/ansi/kitty"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

// Don't probe unknown terminals or rely on inherited window IDs. In
// particular, a multiplexer may eat the APC prefix but leak its payload.
func supportsGraphics() bool {
	for _, key := range []string{"TMUX", "STY", "ZELLIJ", "ZELLIJ_SESSION_NAME"} {
		if os.Getenv(key) != "" {
			return false
		}
	}
	program := strings.ToLower(os.Getenv("TERM_PROGRAM"))
	switch os.Getenv("TERM") {
	case "xterm-kitty":
		return program == "" || program == "kitty"
	case "xterm-ghostty":
		return program == "" || program == "ghostty"
	default:
		return false
	}
}

// Thumbnail contains only a small, re-encoded PNG, never terminal commands
// taken from an image, a filename, or message text. No temporary files.
type Thumbnail struct {
	id, width, height int
	transmit          string
}

func NewThumbnail(data []byte) *Thumbnail {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	// Bound memory even for a tiny compressed file with huge dimensions.
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 24_000_000/cfg.Height || max(cfg.Width, cfg.Height) > 32768 {
		return nil
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	scale := min(1., 320./float64(w), 180./float64(h))
	dst := image.NewRGBA(image.Rect(0, 0, max(1, int(math.Round(float64(w)*scale))), max(1, int(math.Round(float64(h)*scale)))))
	draw.BiLinear.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Src, nil)
	// Use a nonzero client ID so deletion is scoped to this image only.
	id := 1 + rand.IntN(1<<30)
	var encoded strings.Builder
	err = kitty.EncodeGraphics(&encoded, dst, &kitty.Options{
		Action: kitty.Transmit, ID: id, Quiet: 2, Transmission: kitty.Direct, Format: kitty.PNG, Chunk: true,
	})
	if err != nil {
		return nil
	}
	return &Thumbnail{id: id, width: dst.Bounds().Dx(), height: dst.Bounds().Dy(), transmit: encoded.String()}
}

// Placement uses zero-based screen coordinates, separate from the text
// rows that GoHand wraps, copies to the clipboard and prints at exit.
type Placement struct {
	Image               *Thumbnail
	X, Y, Columns, Rows int
	sourceY, sourceRows int
}

// InViewport clips a timeline image to the visible transcript rows. Crop
// the source in pixels too, so scrolling never squeezes the image or paints
// over the input or the scrollback hint.
func (p Placement) InViewport(top, end int) (Placement, bool) {
	first, last := max(p.Y, top), min(p.Y+p.Rows, end)
	if first >= last {
		return Placement{}, false
	}
	if last-first < p.Rows {
		h := p.Image.height
		p.sourceY = (first - p.Y) * h / p.Rows
		p.sourceRows = max(1, (last-p.Y)*h/p.Rows-p.sourceY)
	}
	p.Y, p.Rows = first-top, last-first
	return p, true
}

// ImageColumns also lets the timeline reserve space before pixels are ready.
func (t *Terminal) ImageColumns(count int) int {
	if !t.Graphics || count == 0 {
		return 0
	}
	columns := min(20, (t.Width-2)/count-2)
	if columns < 4 {
		return 0
	}
	return columns
}

// Fit thumbnails into a single strip. Use the actual cell dimensions where
// available, otherwise assume cells are twice as tall as they are wide.
func (t *Terminal) ImageStrip(images []*Thumbnail, bottom, maxRows int) ([]Placement, int) {
	columns := t.ImageColumns(len(images))
	if columns == 0 || maxRows < 2 {
		return nil, 0
	}
	aspect := t.cellAspect
	if aspect <= 0 {
		aspect = 2
	}
	x, height := 2, 0
	strip := make([]Placement, 0, len(images))
	for _, image := range images {
		ratio := float64(image.width) / float64(image.height) * aspect
		cols := min(columns, max(1, int(math.Round(float64(maxRows)*ratio))))
		rows := min(maxRows, max(1, int(math.Round(float64(columns)/ratio))))
		strip = append(strip, Placement{Image: image, X: x, Y: bottom - rows, Columns: cols, Rows: rows})
		height = max(height, rows)
		x += cols + 2
	}
	return strip, height
}

// Reuse transmitted pixels when the editor wraps. A placement ID lets
// Kitty move a thumbnail instead of stacking another copy. Ctrl+L and
// resizes reset the text frame, so rebuild the graphic layer too.
func (t *Terminal) paintImages(out *strings.Builder, next []Placement) {
	if !t.Graphics {
		return
	}
	reset := t.prev == nil
	for _, p := range t.shown {
		if reset || !slices.ContainsFunc(next, func(n Placement) bool { return n.Image == p.Image }) {
			out.WriteString(ansi.KittyGraphics(nil, fmt.Sprintf("a=d,d=I,i=%d,q=2", p.Image.id)))
		}
	}
	for _, p := range next {
		if !reset && slices.Contains(t.shown, p) {
			continue
		}
		if reset || !slices.ContainsFunc(t.shown, func(old Placement) bool { return old.Image == p.Image }) {
			out.WriteString(p.Image.transmit)
		}
		fmt.Fprintf(out, "\x1b[%d;%dH", p.Y+1, p.X+1)
		place := fmt.Sprintf("a=p,i=%d,p=1,c=%d,r=%d,C=1,q=2", p.Image.id, p.Columns, p.Rows)
		if p.sourceRows > 0 {
			place += fmt.Sprintf(",y=%d,h=%d", p.sourceY, p.sourceRows)
		}
		out.WriteString(ansi.KittyGraphics(nil, place))
	}
	t.shown = next
}
