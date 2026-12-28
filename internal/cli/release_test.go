package cli

import (
	"strings"
	"testing"
	"time"

	"gohand/internal/config"
)

func TestReleaseCommands(t *testing.T) {
	u := screenApp(t)
	u.ctx, u.events = t.Context(), make(chan event, 1)
	for _, cmd := range []string{"/update", "/changelog"} {
		if !u.slash(cmd, "unexpected") || u.busy() || u.flash != "Usage: "+cmd {
			t.Fatal(cmd, u.flash)
		}
	}
	u.updated = true
	u.slash("/update", "")
	if u.busy() || !strings.Contains(u.log[len(u.log)-1].String("text"), "Restart GoHand") {
		t.Fatal(u.log)
	}
	if config.Version != "dev" {
		return
	}
	u.updated = false
	u.slash("/update", "")
	select {
	case e := <-u.events:
		e.done()
	case <-time.After(5 * time.Second):
		t.Fatal("update did not finish")
	}
	if u.busy() || u.updated || !strings.Contains(u.log[len(u.log)-1].String("text"), "cannot update source build") {
		t.Fatal(u.log)
	}
}
