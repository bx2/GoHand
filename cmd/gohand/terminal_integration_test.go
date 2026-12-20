package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/creack/pty"
	"github.com/gorilla/websocket"

	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/model"
	"gohand/internal/obj"
	"gohand/internal/session"
)

// A real PTY exercises raw input, ANSI output, and cleanup, including when a
// test fails. Only the test goroutine inspects the captured stream.
type terminal struct {
	t      *testing.T
	master *os.File
	cmd    *exec.Cmd
	chunks chan string
	raw    string
}

func (s *sandbox) launch(t *testing.T, args ...string) *terminal {
	t.Helper()
	return launchTerminal(t, s.command(t, args...))
}

func launchTerminal(t *testing.T, cmd *exec.Cmd) *terminal {
	t.Helper()
	master, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: 108, Rows: 34})
	if err != nil {
		t.Fatal(err)
	}
	term := &terminal{t: t, cmd: cmd, master: master, chunks: make(chan string, 32)}
	stop := make(chan struct{})
	go func() {
		defer close(term.chunks)
		buf := make([]byte, 16384)
		for {
			n, err := master.Read(buf)
			if n > 0 {
				select {
				case term.chunks <- string(buf[:n]):
				case <-stop:
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
	t.Cleanup(func() {
		close(stop)
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
		master.Close()
	})
	term.wait("Ask anything")
	return term
}

func (term *terminal) send(keys string) {
	term.t.Helper()
	if _, err := io.WriteString(term.master, keys); err != nil {
		term.t.Fatal(err)
	}
}

// Only match output received since the last successful wait, not old frames.
func (term *terminal) wait(text string) string {
	term.t.Helper()
	deadline := time.After(6 * time.Second)
	for {
		select {
		case chunk, ok := <-term.chunks:
			if !ok {
				term.t.Fatalf("terminal closed before %q: %.500s", text, ansi.Strip(term.raw))
			}
			term.raw += chunk
			if strings.Contains(ansi.Strip(term.raw), text) {
				frame := term.raw
				term.raw = ""
				return frame
			}
		case <-deadline:
			plain := ansi.Strip(term.raw)
			term.t.Fatalf("timeout waiting for %q: %s", text, plain[max(0, len(plain)-600):])
		}
	}
}

var resumeCommand = regexp.MustCompile(`gohand --resume (\d{8}-\d{6}-[a-f0-9]+)`)

func (term *terminal) quit() string {
	term.t.Helper()
	term.send("\x04")
	for chunk := range term.chunks {
		term.raw += chunk
	}
	if err := term.cmd.Wait(); err != nil {
		term.t.Fatal(err)
	}
	before, after, ok := strings.Cut(term.raw, "\x1b[?1049l")
	if !ok {
		term.t.Fatal("did not restore the primary screen")
	}
	for _, code := range []string{"?1000l", "?1002l", "?1006l", "?2004l", "?7h", "?25h"} {
		if !strings.Contains(before, "\x1b["+code) {
			term.t.Errorf("did not restore terminal mode %s", code)
		}
	}
	text := ansi.Strip(after)
	match := resumeCommand.FindStringSubmatch(text)
	if len(match) != 2 || !strings.Contains(text, "Session saved") || strings.Contains(text, "gohand -c") {
		term.t.Fatal("missing explicit resume command")
	}
	return match[1]
}

func terminalResume(t *testing.T, s *sandbox) {
	png := []byte("\x89PNG\r\n\x1a\nfixture")
	path := filepath.Join(s.dir, "shot.png")
	if err := files.Write(path, png); err != nil {
		t.Fatal(err)
	}
	paste := strings.Repeat("unicode 🍎\n", 100) + "last line"
	s.provider(t, nil, func(w http.ResponseWriter, req message) {
		parts := req.Objects("input")[0].Objects("content")
		if len(parts) != 2 || !strings.HasSuffix(strings.TrimSpace(parts[0].String("text")), "check shot.png\n"+paste) || parts[1]["image_url"] != model.DataURL(png) {
			t.Error("lost multiline text, paste, or attachment")
		}
		reply(answer("The **saved** answer"))(w, req)
	})
	term := s.launch(t)
	term.send("check shot.png\\\r\x1b[200~" + paste + "\x1b[201~\r")
	term.wait("Worked for")
	id := term.quit()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	term = s.launch(t, "--resume", id)
	term.send("/export report.html\r")
	term.wait("report.html")
	if term.quit() != id {
		t.Fatal("wrong session resumed")
	}
	page := files.Text(filepath.Join(s.dir, "report.html"))
	if !strings.Contains(page, model.DataURL(png)) || !strings.Contains(page, "<strong>saved</strong>") {
		t.Fatal("export lost image or answer")
	}
}

func terminalLinks(t *testing.T, s *sandbox) {
	const url = "https://example.test/guide?a=1&b=2#links"
	const image = "chart 1.png"
	if err := files.Write(filepath.Join(s.dir, image), []byte("fixture")); err != nil {
		t.Fatal(err)
	}
	s.provider(t, nil, reply(answer("[Guide]("+url+") and ![Chart](<"+image+">)")))
	for _, name := range []string{"open", "xdg-open"} {
		if err := os.WriteFile(filepath.Join(s.home, name), []byte("#!/bin/sh\n[ \"$#\" = 1 ] || exit 1\nprintf '%s' \"$1\" > \"$HOME/opened\"\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	cmd := s.command(t)
	cmd.Env = append(cmd.Env, "PATH="+s.home)
	term := launchTerminal(t, cmd)
	term.send("Show me the links\r")
	frame := term.wait("Worked for")
	cursor := regexp.MustCompile(`\x1b\[(\d+);1H`)
	rows := cursor.Split(frame, -1)[1:]
	positions := cursor.FindAllStringSubmatch(frame, -1)
	for _, tc := range []struct{ label, want string }{{"Guide", url}, {"Chart", filepath.Join(s.dir, image)}} {
		var click string
		for i, row := range rows {
			if left, _, ok := strings.Cut(ansi.Strip(row), tc.label); ok {
				seq := fmt.Sprintf("\x1b[<0;%d;%s", ansi.StringWidth(left)+1, positions[i][1])
				click = seq + "M" + seq + "m"
			}
		}
		if click == "" {
			t.Fatal("missing link", tc.label, ansi.Strip(frame))
		}
		term.send(click)
		log := filepath.Join(s.home, "opened")
		deadline := time.Now().Add(3 * time.Second)
		for files.Text(log) != tc.want {
			if time.Now().After(deadline) {
				t.Fatalf("click %q on %q opened %q, want %q; output %q", click, tc.label, files.Text(log), tc.want, ansi.Strip(frame))
			}
			time.Sleep(10 * time.Millisecond)
		}
		if err := os.Remove(log); err != nil {
			t.Fatal(err)
		}
	}
	term.quit()
}

func terminalEditPastes(t *testing.T, s *sandbox) {
	png := []byte("\x89PNG\r\n\x1a\nfixture")
	if err := files.Write(filepath.Join(s.dir, "shot.png"), png); err != nil {
		t.Fatal(err)
	}
	long := "/help " + strings.Repeat("a", 1501)
	lines := strings.Repeat("line 🍎\n", 20) + "original"
	draft := long + " with " + lines + " [Image #1] please"
	s.provider(t, nil, func(w http.ResponseWriter, req message) {
		parts := req.Objects("input")[0].Objects("content")
		want := strings.Replace(draft, "original", "edited", 1)
		if len(parts) != 2 || !strings.HasSuffix(parts[0].String("text"), want) || parts[1]["image_url"] != model.DataURL(png) {
			t.Error("lost the external edit or image attachment")
		}
		reply(answer("done"))(w, req)
	})
	cmd := s.command(t)
	cmd.Env = append(cmd.Env, `VISUAL=sh -c 'cp "$1" draft && sed "s/original/edited/" draft > "$1"' editor`)
	term := launchTerminal(t, cmd)
	paste := func(s string) string { return "\x1b[200~" + s + "\x1b[201~" }
	term.send(paste(long) + "with " + paste(lines) + paste("shot.png") + "please")
	term.wait("[Pasted text #2 +21 lines]")
	term.send("\x07")
	term.wait("edited [Image #1] please")
	if got := files.Text(filepath.Join(s.dir, "draft")); got != draft {
		t.Errorf("unexpected editor input: %q", got)
	}
	term.send("\r")
	term.wait("Worked for")
	term.quit()
}

func terminalQueue(t *testing.T, s *sandbox) {
	started, release := make(chan struct{}), make(chan struct{})
	s.provider(t, nil, func(w http.ResponseWriter, req message) {
		close(started)
		select {
		case <-release:
		case <-time.After(6 * time.Second):
			return
		}
		reply(tool("bash", message{"command": "printf queued"}))(w, req)
	}, func(w http.ResponseWriter, req message) {
		input := obj.Compact(req["input"])
		if strings.Count(input, "follow up") != 1 || !strings.Contains(input, "follow up revised") || !strings.Contains(input, "function_call_output") {
			t.Error("queued input or result lost")
		}
		reply(answer("finished"))(w, req)
	})
	term := s.launch(t)
	term.send("start now\r")
	select {
	case <-started:
	case <-time.After(4 * time.Second):
		t.Fatal("turn not started")
	}
	term.send("follow up\r")
	term.wait("follow up")
	term.send("\x1b[A revised\r")
	term.wait("follow up revised")
	close(release)
	term.wait("Worked for")
	term.quit()
}

func terminalInterrupt(t *testing.T, s *sandbox) {
	s.provider(t, nil, func(w http.ResponseWriter, req message) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"Half of a reply\"}\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-t.Context().Done():
		case <-time.After(7 * time.Second):
			t.Error("stream did not cancel")
		}
	}, func(w http.ResponseWriter, req message) {
		if strings.Count(obj.Compact(req["input"]), "Half of a reply") != 1 {
			t.Error("partial reply not retained exactly once")
		}
		reply(answer("continued"))(w, req)
	})
	term := s.launch(t)
	term.send("start\r")
	term.wait("Half of a reply")
	term.send("\x03")
	term.wait("Interrupted")
	term.send("go on\r")
	term.wait("Worked for")
	term.quit()
}

func terminalRewind(t *testing.T, s *sandbox) {
	created := filepath.Join(s.dir, "created")
	s.provider(t, nil, reply(tool("bash", message{"command": "echo hello > created"})), reply(answer("wrote")), func(w http.ResponseWriter, req message) {
		if strings.Contains(obj.Compact(req["input"]), "echo hello > created") {
			t.Error("rewound tool call sent to provider")
		}
		reply(answer("retried"))(w, req)
	})
	term := s.launch(t)
	term.send("write file\r")
	term.wait("Worked for")
	if !files.Exists(created) {
		t.Fatal("tool did not run")
	}
	term.send("\x1b\x1b")
	term.wait("Rewind")
	term.send("\r")
	term.wait("Rewind conversation")
	term.send("\r")
	term.wait("Rewound to before")
	if got := files.Text(created); got != "hello\n" {
		t.Fatalf("rewind changed the working file: %q", got)
	}
	term.send("\x15retry\r")
	term.wait("Worked for")
	term.quit()
	if _, err := os.Lstat(filepath.Join(s.home, "snapshots")); !os.IsNotExist(err) {
		t.Fatalf("unexpected file snapshot store: %v", err)
	}
}

// A saved session can request WebSockets even for a loopback endpoint. Test
// both the live steer and the HTTP retry when the upgrade is declined.
func terminalTransport(t *testing.T, s *sandbox, refuse bool) {
	started := make(chan struct{}, 1)
	var upgrades, posts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !websocket.IsWebSocketUpgrade(r) {
			posts.Add(1)
			var req message
			if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&req) != nil || !strings.Contains(obj.Compact(req["input"]), "start here") {
				t.Error("unexpected fallback request")
			}
			w.Header().Set("Content-Type", "application/json")
			reply(answer("HTTP fallback"))(w, req)
			return
		}
		upgrades.Add(1)
		if refuse {
			http.Error(w, "upgrade refused", http.StatusMethodNotAllowed)
			return
		}
		ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer ws.Close()
		ws.SetReadDeadline(time.Now().Add(6 * time.Second))
		var req, steer message
		if ws.ReadJSON(&req) != nil || req["type"] != "response.create" {
			t.Error("missing create")
			return
		}
		ws.WriteJSON(message{"type": "response.created", "response": message{"id": "parent"}})
		started <- struct{}{}
		if ws.ReadJSON(&steer) != nil || steer["type"] != "response.steer" || steer["previous_response_id"] != "parent" || steer["input"] != "also this" {
			t.Error("missing follow-up")
			return
		}
		ws.WriteJSON(message{"type": "response.steer.accepted"})
		ws.WriteJSON(message{"type": "response.incomplete", "response": message{"status": "incomplete", "incomplete_details": message{"reason": "steered"}}})
		ws.WriteJSON(message{"type": "response.created", "response": message{"id": "child"}})
		ws.WriteJSON(message{"type": "response.completed", "response": message{"id": "child", "status": "completed", "output": []message{answer("steered reply")}}})
	}))
	defer server.Close()
	t.Setenv("GOHAND_HOME", s.home)
	s.configure(t, server.URL, nil)
	cfg, err := config.New(s.dir, true, nil, message{"api_base": server.URL, "api_key_env": "TEST_TOKEN"})
	if err != nil {
		t.Fatal(err)
	}
	cfg.Steering = true
	saved, err := session.Create(cfg, true, "local fixture")
	if err != nil {
		t.Fatal(err)
	}
	term := s.launch(t, "--resume", saved.ID)
	term.send("start here\r")
	if !refuse {
		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Fatal("WebSocket not started")
		}
		term.send("also this\r")
	}
	term.wait("Worked for")
	if term.quit() != saved.ID || upgrades.Load() != 1 || (refuse && posts.Load() != 1) || (!refuse && posts.Load() != 0) {
		t.Fatal("wrong session or transport", upgrades.Load(), posts.Load())
	}
	want := []string{"start here"}
	if !refuse {
		want = append(want, "also this")
	}
	if !slices.Equal(saved.Prompts(), want) {
		t.Error("lost or duplicated steer")
	}
}

func headlessTTY(t *testing.T, s *sandbox) {
	const raw = "before \x1b[31mred\x1b[0m\x07 after\nnext\tline"
	step := reply(answer(raw))
	s.provider(t, nil, step, step, step)
	if got := s.output(t, "-p", "pipe"); got != raw+"\n" {
		t.Errorf("changed piped text: %q", got)
	}
	events := s.task(t, "-p", "json")
	if got := events[len(events)-1].String("summary"); got != raw {
		t.Errorf("changed JSON: %q", got)
	}
	const plain = "before red after\nnext\tline"
	if got := s.terminalOutput(t, "-p", "terminal"); got != plain+"\n" {
		t.Errorf("terminal reply: %q", got)
	}
	for _, format := range []string{"--html=false", "--html"} {
		args := []string{"sessions", "export", events[0].String("id"), format}
		piped := s.output(t, args...)
		if !strings.Contains(piped, raw) {
			t.Fatalf("changed redirected export: %q", piped)
		}
		if got := s.terminalOutput(t, args...); got != strings.ReplaceAll(piped, raw, plain) {
			t.Errorf("terminal export %s: %q", format, got)
		}
	}
}

func (s *sandbox) terminalOutput(t *testing.T, args ...string) string {
	t.Helper()
	master, slave, err := pty.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer master.Close()
	defer slave.Close()
	cmd := s.command(t, args...)
	cmd.Stdout = slave
	// Keep the slave open while reading: macOS discards unread bytes on close.
	// Use a sentinel since HTML need not end with a newline.
	data := make(chan string, 1)
	go func() {
		text, _ := bufio.NewReader(master).ReadString(0)
		data <- text
	}()
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	if _, err := slave.Write([]byte{0}); err != nil {
		t.Fatal(err)
	}
	select {
	case text := <-data:
		return strings.ReplaceAll(strings.TrimSuffix(text, "\x00"), "\r\n", "\n")
	case <-time.After(3 * time.Second):
		t.Fatal("terminal output missing")
		return ""
	}
}
