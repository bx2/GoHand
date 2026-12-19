package cli

import (
	"os"
	"testing"

	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/session"
	"gohand/internal/termui"
)

func TestSessionLevels(t *testing.T) {
	u := sessionApp(t, config.OpenAI)
	u.opts.settings["reasoning_effort"] = "medium"
	u.opts.settings["service_tier"] = "default"
	if err := config.Save(u.opts.settings); err != nil {
		t.Fatal(err)
	}
	before := files.Text(config.Path("config.json"))
	u.opts.flags["speed"] = "fast"
	u.opts.flags["reasoning_effort"] = "low"
	u.open(session.Session{}, false, true)
	if u.c.Speed() != "fast" || u.c.Effort != "low" {
		t.Fatal("startup overrides not applied")
	}
	if err := u.s.Append("user", Item{"text": "keep"}); err != nil {
		t.Fatal(err)
	}
	saved, err := session.Open(u.s.Path)
	if err != nil {
		t.Fatal(err)
	}
	u.submit("/effort high")
	u.submit("/speed ultrafast")
	u.submit("/new")
	if u.c.Effort != "medium" || u.c.Speed() != "standard" {
		t.Fatal("new session inherited previous levels", u.c.Effort, u.c.Speed())
	}
	if files.Text(config.Path("config.json")) != before {
		t.Fatal("personal defaults changed")
	}
	u.open(saved, false, true)
	if u.c.Effort != "high" || u.c.Speed() != "ultrafast" {
		t.Fatal("resume lost levels", u.c.Effort, u.c.Speed())
	}
}

func TestLevelChangesSkipHistory(t *testing.T) {
	u := sessionApp(t, config.OpenAI)
	for _, name := range []string{session.HistoryFile, "prompt.md"} {
		if err := os.Rename(u.s.File(name), u.s.File(name+".unavailable")); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{session.TranscriptFile, session.RecoveryFile, "config.json"} {
		path := u.s.File(name)
		if name == "config.json" {
			path = config.Path(name)
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(config.Path("models.json"), 0700); err != nil {
		t.Fatal(err)
	}
	u.key(termui.Lower)
	u.key(termui.Faster)
	u.quit()
	saved, err := u.s.Config()
	if err != nil || saved.Effort != "medium" || saved.Speed() != "fast" || u.a.Config.Effort != "medium" || u.c.Speed() != "fast" {
		t.Fatal("changes require unrelated session files", err, saved.Effort, saved.Speed())
	}
}

func TestLevelSaveConflicts(t *testing.T) {
	u := sessionApp(t, config.OpenAI)
	lock, err := u.s.Lock()
	if err != nil {
		t.Fatal(err)
	}
	u.key(termui.Faster)
	if !u.finishLevelSave() || u.c.Speed() != "standard" || u.a.Config.Speed() != "standard" {
		t.Fatal("kept an unsaved paid tier")
	}
	lock.Close()
	other := u.c
	if err := other.SetSpeed("fast"); err != nil {
		t.Fatal(err)
	}
	other.Window = 123456
	if err := u.s.SaveConfig(other); err != nil {
		t.Fatal(err)
	}
	u.key(termui.Lower)
	u.finishLevelSave()
	var saved config.Config
	err = files.ReadJSON(u.s.File("config.json"), &saved)
	if err != nil || saved.Effort != "medium" || saved.Speed() != "fast" || saved.Window != 123456 {
		t.Fatal("effort replaced another writer's settings", err, saved.Effort, saved.Speed(), saved.Window)
	}
	other.Model = config.PersistentModel
	if err := u.s.SaveConfig(other); err != nil {
		t.Fatal(err)
	}
	u.key(termui.Raise)
	if !u.finishLevelSave() || u.c.Effort != "medium" || u.a.Config.Effort != "medium" {
		t.Fatal("accepted change on a different model")
	}
}
