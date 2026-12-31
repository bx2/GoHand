// Package mcp implements the Bash-to-MCP bridge. Merely loading or
// listing servers never runs a command or expands credentials.
package mcp

import (
	"context"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/obj"
)

type Item = obj.Object
type Server struct {
	Item
	Dir string
	Pi  bool
}
type Servers map[string]Server

func (s Servers) Names() []string { return slices.Sorted(maps.Keys(s)) }

var ValidName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)

func tilde(s string) string {
	if strings.HasPrefix(s, "~/") {
		home, _ := os.UserHomeDir()
		return filepath.Join(home, s[2:])
	}
	return s
}

func (s Server) Args() []string {
	var a []string
	switch v := s.Item["args"].(type) {
	case []string:
		a = slices.Clone(v)
	case []any:
		for _, x := range v {
			a = append(a, fmt.Sprint(x))
		}
	}
	if s.Bool("_literal") {
		return a
	}
	for i, v := range a {
		a[i] = tilde(v)
	}
	return a
}

func (s Server) Describe() string {
	if url := s.String("url"); url != "" {
		return url
	}
	if s.String("_socket") != "" {
		return "(ACP session)"
	}
	return strings.Join(append([]string{s.String("command")}, s.Args()...), " ")
}

func (s Server) Timeout() time.Duration {
	if n := s.Number("timeout"); n > 0 {
		return time.Duration(n * float64(time.Second))
	}
	if s.Pi {
		return time.Minute
	}
	return 2 * time.Minute
}

// Exact names take priority, then wildcard rules in lexical order.
func (s Server) visibility() func(string) bool {
	type rule struct {
		re      *regexp.Regexp
		visible bool
	}
	var rules []rule
	overrides := s.Get("toolExposure")
	for _, pattern := range slices.Sorted(maps.Keys(overrides)) {
		if strings.Contains(pattern, "*") {
			re, err := regexp.Compile("^" + strings.ReplaceAll(regexp.QuoteMeta(pattern), `\*`, ".*") + "$")
			if err == nil {
				rules = append(rules, rule{re, overrides[pattern] != "hidden"})
			}
		}
	}
	return func(name string) bool {
		if exposure := overrides.String(name); exposure != "" {
			return exposure != "hidden"
		}
		for _, r := range rules {
			if r.re.MatchString(name) {
				return r.visible
			}
		}
		return s.String("exposure") != "hidden"
	}
}

func (s Server) Visible(name string) bool { return s.visibility()(name) }

func canonical(name string) string { return strings.ReplaceAll(name, "-", "_") }
func (servers Servers) merge(dir string, entries Item, pi, project bool) error {
	for _, name := range slices.Sorted(maps.Keys(entries)) {
		it := entries.Get(name)
		if !ValidName.MatchString(name) || it == nil {
			continue
		}
		it = it.Without("_literal", "_socket", "_removed")
		isPi := pi
		var old Server
		for k, v := range servers {
			if canonical(k) == canonical(name) {
				old = v
				delete(servers, k)
				break
			}
		}
		if project && it["type"] == nil && it["command"] == nil && it["url"] == nil {
			if old.Item == nil {
				continue
			}
			it = old.With(it.Pick("enabled", "exposure", "toolExposure"))
			isPi = old.Pi
		} else if project && it["auth"] != nil {
			return fmt.Errorf("%s: provider credentials are not allowed in project mcp.json", name)
		}
		if it["enabled"] == false || it.Bool("disabled") || it["exposure"] == "hidden" && len(it.Get("toolExposure")) == 0 {
			continue
		}
		if (it.String("url") == "") == (it.String("command") == "") {
			continue
		}
		switch it.String("type") {
		case "", "http", "streamable-http", "stdio":
		default:
			continue
		}
		servers[name] = Server{it, dir, isPi}
	}
	return nil
}

func Load(dir string, trusted bool) (Servers, error) {
	settings, err := config.Load()
	if err != nil {
		return nil, err
	}
	home, _ := os.UserHomeDir()
	pi := os.Getenv("PI_CODING_AGENT_DIR")
	locations := []string{pi}
	if pi == "" {
		conf := os.Getenv("XDG_CONFIG_HOME")
		if conf == "" {
			conf = filepath.Join(home, ".config")
		}
		locations = []string{filepath.Join(home, ".pi", "agent"), filepath.Join(conf, "pi")}
	}
	servers := Servers{}
	read := func(p string, project bool) error {
		v, e := files.Object(p)
		if e != nil {
			return e
		}
		return servers.merge(dir, v.Get("mcpServers"), true, project)
	}
	for _, p := range append(locations, config.Home()) {
		if strings.HasPrefix(p, "~/") && !filepath.IsAbs(home) {
			continue
		}
		p = tilde(p)
		// Only an explicit Pi directory can be relative to the working directory.
		if pi == "" && !filepath.IsAbs(p) {
			continue
		}
		if err := read(filepath.Join(p, "mcp.json"), false); err != nil {
			return nil, err
		}
	}
	if err = servers.merge(dir, settings.Get("mcp_servers"), false, false); err != nil {
		return nil, err
	}
	if trusted {
		for _, d := range []string{".pi", ".gohand"} {
			if err = read(filepath.Join(dir, d, "mcp.json"), true); err != nil {
				return nil, err
			}
		}
	}
	return servers, nil
}

func Note(dir string, trusted bool) string {
	servers, err := Load(dir, trusted)
	if err != nil || len(servers) == 0 {
		return ""
	}
	return NamesNote(servers.Names())
}

// The binary may not be installed: a command in the model's shell must
// reach the executable that owns this session, even in a source checkout.
func command() string {
	bin, err := os.Executable()
	if err != nil {
		return "gohand"
	}
	if path, err := exec.LookPath("gohand"); err == nil {
		a, errA := os.Stat(path)
		b, errB := os.Stat(bin)
		if errA == nil && errB == nil && os.SameFile(a, b) {
			return "gohand"
		}
	}
	if ok, _ := regexp.MatchString(`^[a-zA-Z0-9_./+-]+$`, bin); ok {
		return bin
	}
	return "'" + strings.ReplaceAll(bin, "'", `'"'"'`) + "'"
}

func NamesNote(names []string) string {
	if len(names) == 0 {
		return ""
	}
	cmd := command() + " mcp"
	return "<mcp_servers>\nMCP servers the person has set up, reached from bash: `" + cmd + " tools <server>` lists a server's tools, `" + cmd + " tools <server> <tool>` shows one with its input schema, and `" + cmd + " call <server> <tool> '<JSON arguments>'` calls it.\n- " + strings.Join(names, "\n- ") + "\n</mcp_servers>"
}

var envName = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

func (s Server) expand(ctx context.Context, key string) (map[string]string, error) {
	out := map[string]string{}
	for k, v := range s.Get(key) {
		value := fmt.Sprint(v)
		if s.Bool("_literal") {
			out[k] = value
			continue
		}
		if s.Pi && strings.HasPrefix(value, "!") {
			cmd := exec.CommandContext(ctx, "sh", "-c", value[1:])
			cmd.Dir = s.Dir
			data, err := cmd.Output()
			if err != nil {
				return nil, fmt.Errorf("could not resolve %s.%s (%w)", key, k, err)
			}
			value = strings.TrimSpace(string(data))
		} else {
			value = envName.ReplaceAllStringFunc(value, func(s string) string { return os.Getenv(s[2 : len(s)-1]) })
		}
		out[k] = value
	}
	return out, nil
}
