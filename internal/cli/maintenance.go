package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"gohand/internal/auth"
	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/session"
)

func diskUsage(root fs.FS, name string) (size int64) {
	fs.WalkDir(root, name, func(_ string, e fs.DirEntry, err error) error {
		if err == nil && e.Type().IsRegular() {
			if info, err := e.Info(); err == nil {
				size += info.Size()
			}
		}
		return nil
	})
	return size
}

func sizeString(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	value := float64(n)
	for _, unit := range []string{"KB", "MB", "GB"} {
		value /= 1024
		if value < 1024 || unit == "GB" {
			return fmt.Sprintf("%.1f %s", value, unit)
		}
	}
	return ""
}

var scheme = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*://`)

func proxyDisplay(raw string) string {
	// Proxy credentials need not have percent-encoded '?' or '@'.
	start := scheme.FindString(raw)
	if at := strings.LastIndexByte(raw, '@'); at >= len(start) {
		return start + "***" + raw[at:]
	}
	return raw
}

func doctorInstructions(c config.Config, row func(string, string, string)) {
	check := func(label, key, setting, fallback string) {
		path, err := config.CheckInstruction(key, setting)
		switch {
		case errors.Is(err, os.ErrNotExist):
			row("✗", label, err.Error()+"; using "+fallback)
		case err != nil:
			row("✗", label, err.Error())
		case path != "":
			row("✓", label, "override: "+path)
		default:
			row("✓", label, fallback)
		}
	}
	check("SYSTEM.md", "globals.system_prompt_path", c.SystemPromptPath, "built-in system prompt")
	agents := "no global instructions"
	if path := config.Path("AGENTS.md"); files.Exists(path) {
		agents = "default: " + path
	}
	check("global AGENTS.md", "globals.agents_path", c.GlobalAgentsPath, agents)
}

// Report local configuration, not provider availability or remaining quota.
func doctorWallets(c config.Config, row func(string, string, string)) {
	store, err := auth.Read()
	if err != nil {
		row("✗", "credentials", "cannot read auth.json")
		return
	}
	provider := modelProvider(c)
	selected := ""
	if c.Auth != "none" {
		selected = walletName(c)
	}
	wallet := func(id, label, env string) {
		mark, detail := "–", "not configured"
		if id == "codex" && store.HasPlan() {
			mark, detail = "✓", "configured"
		} else if store.Key(env) != "" {
			mark, detail = "✓", "configured · "+keySource(store, env)
		}
		if id == selected {
			detail += " · default"
			if mark == "–" {
				command := "gohand auth chatgpt"
				if id != "codex" {
					command = auth.KeyCommand(env)
				}
				mark, detail = "✗", detail+" — run `"+command+"`"
			}
		}
		row(mark, label, detail)
	}
	openai, router := "OPENAI_API_KEY", "OPENROUTER_API_KEY"
	switch provider {
	case "openai":
		openai = c.APIKeyEnv()
	case "openrouter":
		router = c.APIKeyEnv()
	}
	wallet("codex", "Codex subscription", "")
	wallet("openai", "OpenAI API", openai)
	wallet("openrouter", "OpenRouter", router)

	if c.Auth == "none" || (provider == "custom" && store.Kind(c) == "none") {
		row("✓", "credentials", "default endpoint uses no authentication")
	} else if provider == "custom" {
		row("✓", "credentials", "custom endpoint · "+keySource(store, c.APIKeyEnv()))
	}
}

func doctor(ctx context.Context, o options) int {
	if len(o.args) != 0 {
		return problem(fmt.Errorf("usage: gohand doctor"))
	}
	code := 0
	row := func(mark, label, detail string) {
		if mark == "✗" {
			code = 1
		}
		fmt.Printf("  %s %-18s %s\n", mark, label, safe(detail))
	}
	fmt.Printf("GoHand %s doctor (%s, %s)\n", config.Version, runtime.GOOS, runtime.Version())
	short, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if b, err := exec.CommandContext(short, "git", "--version").Output(); err == nil {
		row("✓", "git", strings.TrimSpace(string(b)))
	} else {
		row("!", "git", "not found (optional)")
	}
	shell, _ := exec.LookPath("bash")
	if shell == "" {
		shell, _ = exec.LookPath("sh")
	}
	if shell == "" {
		row("✗", "shell", "neither bash nor sh found on PATH")
	} else {
		row("✓", "shell", shell)
	}
	c, err := config.New(o.dir, true, o.settings, nil)
	if err != nil {
		row("✗", "settings", err.Error())
	} else {
		doctorInstructions(c, row)
		doctorWallets(c, row)
	}
	path := config.Path("auth.json")
	if info, err := os.Lstat(path); err == nil {
		mode := info.Mode().Perm()
		detail := fmt.Sprintf("mode 0o%o", mode)
		if !info.Mode().IsRegular() {
			row("✗", "auth.json", "expected a regular file")
		} else if mode&0077 != 0 {
			row("✗", "auth.json", detail+" (too open; run `chmod 600 "+path+"`)")
		} else {
			row("✓", "auth.json", detail)
		}
	}
	var proxies []string
	for _, key := range []string{"HTTPS_PROXY", "HTTP_PROXY", "ALL_PROXY", "NO_PROXY"} {
		if s := os.Getenv(key); s != "" {
			proxies = append(proxies, key+"="+proxyDisplay(s))
		}
	}
	if len(proxies) == 0 {
		proxies = []string{"none"}
	}
	row("✓", "proxy", strings.Join(proxies, ", "))
	editor := os.Getenv("VISUAL")
	if editor == "" {
		editor = os.Getenv("EDITOR")
	}
	if editor == "" {
		editor = "unset"
	}
	clip := "none"
	for _, p := range []string{"osascript", "wl-paste", "xclip"} {
		if _, err := exec.LookPath(p); err == nil {
			clip = p
			break
		}
	}
	row("✓", "tools", fmt.Sprintf("editor=%s, clipboard=%s", editor, clip))
	var total int64
	var parts []string
	for _, name := range []string{"sessions", "trash"} {
		if size := diskUsage(os.DirFS(config.Home()), name); size > 0 {
			total += size
			parts = append(parts, name+" "+sizeString(size))
		}
	}
	if total == 0 {
		parts = []string{"empty"}
	}
	detail := sizeString(total) + " (" + strings.Join(parts, ", ") + ")"
	if total > 1e9 {
		row("!", "disk", detail+" — run `gohand gc`")
	} else {
		row("✓", "disk", detail)
	}
	return code
}

func cutoff(days float64) (time.Time, error) {
	if math.IsNaN(days) || math.IsInf(days, 0) || days > 106751 || days < 0 {
		return time.Time{}, fmt.Errorf("expected a non-negative number of days")
	}
	return time.Now().Add(-time.Duration(days * float64(24*time.Hour))), nil
}

func cleanup(o options) int {
	f := flags("gc")
	days := f.Float64("days", 30, "")
	dry := f.Bool("dry-run", false, "")
	if err := f.Parse(o.args); err != nil {
		return problem(err)
	}
	before, err := cutoff(*days)
	if err != nil {
		return problem(err)
	}
	home, err := os.OpenRoot(config.Home())
	if err != nil {
		return failure(err)
	}
	defer home.Close()
	var freed int64
	var actions int
	remove := func(path string) {
		size := diskUsage(home.FS(), path)
		verb := "would remove"
		if !*dry {
			if err := home.RemoveAll(path); err != nil {
				fmt.Fprintf(os.Stderr, "  could not remove %s: %v\n", safe(path), err)
				return
			}
			verb = "removed"
		}
		actions++
		freed += size
		fmt.Printf("  %s %s (%s)\n", verb, safe(path), sizeString(size))
	}
	// Ignore any link on the way to a candidate. os.Root guards against a
	// concurrent replacement escaping the home between checking and removing.
	realDir := func(name string) bool { st, e := home.Lstat(name); return e == nil && st.IsDir() }
	for _, kind := range []string{"trash", "sessions"} {
		if !realDir(kind) {
			continue
		}
		entries, _ := fs.ReadDir(home.FS(), kind)
		for _, e := range entries {
			path := filepath.Join(kind, e.Name())
			info, err := e.Info()
			if err != nil {
				continue
			}
			switch kind {
			case "trash":
				if e.IsDir() {
					if t, err := home.Lstat(path + "/.trashed-at"); err == nil {
						info = t
					}
				}
				if info.ModTime().Before(before) {
					remove(path)
				}
			case "sessions":
				out := path + "/log/outputs"
				if !e.IsDir() || !realDir(path+"/log") || !realDir(out) {
					continue
				}
				hist, err := home.Lstat(path + "/" + session.HistoryFile)
				if err != nil || !hist.Mode().IsRegular() || !hist.ModTime().Before(before) {
					continue
				}
				if children, _ := fs.ReadDir(home.FS(), out); len(children) == 0 {
					continue
				}
				s := session.Session{Path: config.Path(path)}
				lock, err := s.Lock()
				if err != nil {
					continue
				}
				if current, err := home.Lstat(path + "/" + session.HistoryFile); err == nil && current.ModTime().Before(before) {
					remove(out)
				}
				lock.Close()
			}
		}
	}
	if actions == 0 {
		fmt.Printf("Nothing to clean (threshold: %g days).\n", *days)
	} else if *dry {
		fmt.Printf("Would free %s.\n", sizeString(freed))
	} else {
		fmt.Printf("Freed %s.\n", sizeString(freed))
	}
	return 0
}
