package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
)

func linkCell(t *testing.T, u *app, label string) cell {
	t.Helper()
	rows, _, _ := u.frame()
	for y, row := range rows {
		if prefix, _, ok := strings.Cut(ansi.Strip(row), label); ok {
			return cell{y, ansi.StringWidth(prefix)}
		}
	}
	t.Fatalf("missing %q in %s", label, visibleLines(rows))
	return cell{}
}

func TestConversationLinks(t *testing.T) {
	u := screenApp(t)
	u.screen.Mouse = true
	u.screen.Width = 38
	const address = "https://example.test/a/very-long-path?q=1&b=2#here"
	u.push("user", "Read https://user.test/file.")
	u.push("assistant", "See [**月** report]("+address+") and ![chart](<figures/plot 1.png>).\n\n| Left | Right |\n|---|---|\n| [Docs](https://a.test/docs) | [Photo](images/b.png) |\n\n`https://code.test` and https://bare.test/x.\n\n> ![view][figure]\n\n[figure]: https://img.test/plot.png")
	u.say("Details: https://status.test/page")
	for _, tc := range []struct{ part, want string }{
		{"user.test", "https://user.test/file"}, {"月", address}, {"report", address}, {"#here", address}, {"chart", "figures/plot 1.png"}, {"plot 1.png", "figures/plot 1.png"},
		{"Docs", "https://a.test/docs"}, {"Photo", "images/b.png"}, {"b.png", "images/b.png"}, {"code.test", "https://code.test"}, {"bare.test", "https://bare.test/x"}, {"view", "https://img.test/plot.png"}, {"status.test", "https://status.test/page"}, {"See", ""}, {"Left", ""}, {"│", ""},
	} {
		p := linkCell(t, u, tc.part)
		if tc.part == "月" {
			p.col++
		}
		if got := u.targetAt(p.col, p.row).link; got != tc.want {
			t.Errorf("%q: got %q; want %q", tc.part, got, tc.want)
		}
	}
}

func TestWrappedMarkdownLinks(t *testing.T) {
	screenApp(t)
	const label = "Read the long label"
	for _, url := range []string{"https://one.test/a;b?a=1&b=2", "https://two.test/" + strings.Repeat("xyz", 900), "/Users/example/Downloads/Project report.html"} {
		var m markdownCache
		r := m.lines(0, "["+label+"](<"+url+">)", 17)
		for y, line := range r.rows {
			if strings.ContainsAny(sgr.ReplaceAllString(line, ""), "\x1b\a") {
				t.Fatal("leaked link controls", line)
			}
			for x, ch := range ansi.Strip(line) {
				if ch == '(' || ch == ')' {
					continue
				}
				if got := r.links.at(y, x).link; got != url {
					t.Fatalf("cell (%d,%d) in %q: target length %d, want %d", x, y, line, len(got), len(url))
				}
			}
		}
	}
}

func TestClickLinks(t *testing.T) {
	u, clip := mouseApp(t)
	u.ctx, u.events = t.Context(), make(chan event, 4)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	u.c.Dir = dir
	log := mockOpener(t)
	const web = "https://example.test/path?x=1&b=2#part"
	const image = "project chart.png"
	if err := os.WriteFile(filepath.Join(u.c.Dir, image), []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	u.editor.Set("keep my draft")
	u.push("assistant", "[Guide]("+web+") ![Graph](<"+image+">)")
	u.say("Visit https://status.test/page.")
	p := linkCell(t, u, "Guide")
	mouseAt(u, "down", p.col, p.row)
	mouseAt(u, "move", p.col+4, p.row)
	mouseAt(u, "up", p.col+4, p.row)
	if clip() != "Guide" {
		t.Fatal(clip())
	}
	for _, tc := range []struct{ label, want string }{{"Graph", filepath.Join(u.c.Dir, image)}, {"Guide", web}, {"?x=1", web}, {"status.test", "https://status.test/page"}} {
		p := linkCell(t, u, tc.label)
		mouseAt(u, "down", p.col, p.row)
		u.frame()
		mouseAt(u, "up", p.col, p.row)
		select {
		case ev := <-u.events:
			ev.done()
		case <-time.After(4 * time.Second):
			t.Fatal("could not open", tc.label, u.flash)
		}
		got, err := os.ReadFile(log)
		if err != nil || string(got) != tc.want {
			t.Fatal(tc.label, string(got), err, u.flash)
		}
		os.Remove(log)
	}
	if clip() != "Guide" || u.busy() || u.editor.Text != "keep my draft" {
		t.Fatal("click affected draft, clipboard or turn")
	}
}

func TestLinkClickGuards(t *testing.T) {
	u, _ := mouseApp(t)
	t.Setenv("SSH_CONNECTION", "remote")
	u.live = "[Chart](https://one.test/a.png)"
	p := linkCell(t, u, "Chart")
	down := func() { u.selection.clear(); mouseAt(u, "down", p.col, p.row) }
	up := func() { mouseAt(u, "up", p.col, p.row) }
	down()
	u.live = "[Chart](https://two.test/b.png)"
	u.frame()
	up()
	if u.flash != "" {
		t.Fatal("clicked a changed link", u.flash)
	}
	down()
	mouseAt(u, "move", p.col+2, p.row)
	up()
	if u.flash != "" {
		t.Fatal("drag became a click", u.flash)
	}
	u.screen.Mouse = false
	down()
	up()
	u.screen.Mouse = true
	if u.flash != "" {
		t.Fatal("mouse capture disabled", u.flash)
	}
	down()
	up()
	if !strings.Contains(u.flash, "SSH") || u.selection.dragging {
		t.Fatal("missing remote warning", u.flash)
	}
	u.live = ""
	for range 12 {
		u.say("earlier")
	}
	u.push("assistant", "[Middle](https://middle.test)")
	for range 12 {
		u.say("later")
	}
	u.screen.Height = 13
	u.frame()
	u.scroll = u.bodyLines/2 - u.viewport/2
	p = linkCell(t, u, "Middle")
	if u.selection.top == 0 || u.targetAt(p.col, p.row).link != "https://middle.test" || u.targetAt(p.col, u.viewport-1) != (clickTarget{}) {
		t.Fatal("incorrect scrolled link")
	}
	u.scroll = 0
	u.frame()
	if u.targetAt(p.col, p.row) != (clickTarget{}) {
		t.Fatal("stale scrolled link")
	}
}

func TestLinkSafety(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", dir)
	for _, name := range []string{"my report.html", "run.command", "exec.png"} {
		mode := os.FileMode(0600)
		if name == "exec.png" {
			mode = 0700
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte("fixture"), mode); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("run.command", filepath.Join(dir, "fake.png")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "dir.png"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"./my%20report.html", "~/my report.html", "file://" + dir + "/my%20report.html#summary"} {
		if got, err := linkDestination(dir, s); err != nil || got != filepath.Join(dir, "my report.html") {
			t.Errorf("%q -> %q %v", s, got, err)
		}
	}
	for _, s := range []string{"javascript:foo", "data:image/png;base64,abc", "shell://run", "file://other/tmp/photo.png", "//server/dir.png", "https:///no-host", "https://user:pw@example.com", "https://example.test/\x1b", "run.command", "exec.png", "fake.png", "dir.png", "%00.png", "--args", "missing.png", "#anchor"} {
		if got, err := linkDestination(dir, s); err == nil {
			t.Errorf("accepted %q as %q", s, got)
		}
	}
	u := screenApp(t)
	u.push("assistant", "&#27;]8;id=4;https://one.test&#7;pretend&#27;]8;;&#7;\n\n[Real](https://one.test)")
	p := linkCell(t, u, "pretend")
	if got := u.targetAt(p.col, p.row); got != (clickTarget{}) {
		t.Fatalf("encoded text created a hidden target: %+v", got)
	}
}

func TestLinkFilesAndOutput(t *testing.T) {
	u := screenApp(t)
	u.screen.Width = 53
	u.push("assistant", "See `./fig/preview.png` and /tmp/chart.jpeg.\n\n[Download](<file:///tmp/plot%201.pdf>)")
	u.log = append(u.log, Item{"type": "shell", "command": "check", "output": "Read https://example.test/a_(b).\nhttps://cut.test/" + strings.Repeat("x", 90)})
	for _, tc := range []struct{ part, want string }{{"preview.png", "./fig/preview.png"}, {"chart.jpeg", "/tmp/chart.jpeg"}, {"Download", "file:///tmp/plot%201.pdf"}, {"example.test", "https://example.test/a_(b)"}, {"cut.test", ""}} {
		p := linkCell(t, u, tc.part)
		if got := u.targetAt(p.col, p.row).link; got != tc.want {
			t.Errorf("%q: got %q; want %q", tc.part, got, tc.want)
		}
	}
}
