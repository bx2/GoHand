package config

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"gohand/internal/files"
	"gohand/internal/obj"
)

func output(dir, name string, args ...string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	b, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func GitRoot(dir string) string {
	return output(dir, "git", "-c", "core.fsmonitor=false", "rev-parse", "--show-toplevel")
}

func ProjectKey(dir string) string {
	if path, err := filepath.EvalSymlinks(dir); err == nil {
		dir = path
	}
	if root := GitRoot(dir); root != "" {
		return root
	}
	return dir
}

func Trust(settings obj.Object, dir string) (trusted, known bool) {
	level := settings.Get("projects").String(ProjectKey(dir))
	return level == "trusted", level == "trusted" || level == "untrusted"
}

func SetTrust(dir string, trust bool) error {
	level := "untrusted"
	if trust {
		level = "trusted"
	}
	key := ProjectKey(dir)
	return Update(func(o obj.Object) error { o["projects"] = o.Get("projects").With(obj.Object{key: level}); return nil })
}

func ProjectFiles(dir string) []string {
	root := ProjectKey(dir)
	var found []string
	for {
		for _, file := range []string{"AGENTS.md", "CLAUDE.md"} {
			path := filepath.Join(dir, file)
			if files.Exists(path) {
				found = append(found, path)
				break
			}
		}
		if dir == root || filepath.Dir(dir) == dir {
			break
		}
		dir = filepath.Dir(dir)
	}
	slices.Reverse(found)
	return found
}

func ProjectDirs(dir string) []string { return slices.Compact([]string{ProjectKey(dir), dir}) }
func frontMatter(text string) (map[string]string, string) {
	values := map[string]string{}
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	if strings.TrimSpace(lines[0]) != "---" {
		return values, text
	}
	key := ""
	for i, line := range lines[1:] {
		if strings.TrimSpace(line) == "---" {
			return values, strings.Join(lines[i+2:], "\n")
		}
		if key != "" && (strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")) {
			values[key] = strings.TrimSpace(values[key] + " " + strings.TrimSpace(line))
			continue
		}
		k, v, ok := strings.Cut(line, ":")
		k = strings.TrimSpace(k)
		if !ok || k == "" || strings.HasPrefix(k, "#") {
			continue
		}
		key = k
		v = strings.TrimSpace(v)
		if slices.Contains([]string{">", "|", ">-", "|-"}, v) {
			v = ""
		}
		values[k] = strings.Trim(v, "\"'")
	}
	return values, text
}

type Skill struct {
	Name, Description, Path string
	Hidden                  bool
}

func Skills(dir string, project bool) []Skill {
	roots := []string{filepath.Join(os.Getenv("HOME"), ".agents", "skills"), Path("skills")}
	if project {
		for _, base := range ProjectDirs(dir) {
			for _, d := range []string{".agents", ".gohand"} {
				roots = append(roots, filepath.Join(base, d, "skills"))
			}
		}
	}
	var list []Skill
	index := map[string]int{}
	for _, root := range roots {
		entries, _ := os.ReadDir(root)
		for _, e := range entries {
			path := filepath.Join(root, e.Name(), "SKILL.md")
			if !files.Exists(path) {
				continue
			}
			meta, _ := frontMatter(obj.Clip(files.Text(path), 8000))
			name := meta["name"]
			if name == "" {
				name = e.Name()
			}
			hidden := slices.Contains([]string{"true", "yes", "1"}, strings.ToLower(meta["disable-model-invocation"]))
			skill := Skill{name, obj.Clip(strings.Join(strings.Fields(meta["description"]), " "), 500), path, hidden}
			if i, ok := index[name]; ok {
				list[i] = skill
			} else {
				index[name] = len(list)
				list = append(list, skill)
			}
		}
	}
	return list
}

func Environment(dir string) string {
	system := output(dir, "uname", "-s") + " " + output(dir, "uname", "-r")
	if runtime.GOOS == "darwin" {
		system = "macOS " + output(dir, "sw_vers", "-productVersion")
	}
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "sh"
	}
	text := fmt.Sprintf("cwd: %s\nos: %s (%s)\nshell: %s (commands run in bash -lc)\ndate: %s", dir, system, output(dir, "uname", "-m"), filepath.Base(shell), time.Now().Format("2006-01-02"))
	if root := GitRoot(dir); root != "" {
		text += "\ngit repository: " + root
	}
	return text
}

func instructionPath(path string) (string, error) {
	if rest, ok := strings.CutPrefix(path, "~/"); ok {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		path = filepath.Join(home, rest)
	} else if !filepath.IsAbs(path) {
		path = Path(path)
	}
	return path, nil
}

// UseInstructionDefaults clears only missing overrides on a new session's copy.
// Keep doctor strict and leave personal settings intact for the next launch.
func (c *Config) UseInstructionDefaults() []string {
	var warnings []string
	check := func(key string, setting *string, fallback string) {
		if *setting == "" {
			return
		}
		path, err := instructionPath(*setting)
		if err != nil {
			return
		}
		if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
			warnings = append(warnings, fmt.Sprintf("Warning: %s %q not found. %s", key, path, fallback))
			*setting = ""
		}
	}
	check("globals.system_prompt_path", &c.SystemPromptPath, "Using the built-in system prompt.")
	check("globals.agents_path", &c.GlobalAgentsPath, "Using the default AGENTS.md if present.")
	return warnings
}

func instructionFile(key, path string) (string, string, error) {
	if path == "" {
		return "", "", nil
	}
	path, err := instructionPath(path)
	if err != nil {
		return "", "", fmt.Errorf("%s: %w", key, err)
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", "", fmt.Errorf("%s: %w", key, err)
	}
	if !info.Mode().IsRegular() {
		return "", "", fmt.Errorf("%s: %s is not a regular file", key, path)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", "", fmt.Errorf("%s: %w", key, err)
	}
	text := string(raw)
	if strings.TrimSpace(text) == "" {
		return "", "", fmt.Errorf("%s: %s is empty", key, path)
	}
	return path, text, nil
}

// CheckInstruction validates an override and returns its resolved path without its contents.
func CheckInstruction(key, path string) (string, error) {
	resolved, _, err := instructionFile(key, path)
	return resolved, err
}

func (c Config) SessionPrompt() (string, error) {
	_, prompt, err := instructionFile("globals.system_prompt_path", c.SystemPromptPath)
	if err == nil {
		_, err = CheckInstruction("globals.agents_path", c.GlobalAgentsPath)
	}
	return prompt, err
}

func ContextBlock(c Config, mcpNote string) (string, error) {
	path, text, err := instructionFile("globals.agents_path", c.GlobalAgentsPath)
	if err != nil {
		return "", err
	}
	parts := []string{"<environment>\n" + Environment(c.Dir) + "\n</environment>"}
	add := func(path, tag, text string) {
		if cut := obj.Clip(text, 40000); cut != text {
			text = cut + "\n…[truncated; full file: " + path + "]"
		}
		parts = append(parts, fmt.Sprintf("<%s path=\"%s\">\n%s\n</%s>", tag, path, strings.TrimSpace(text), tag))
	}
	if path != "" {
		add(path, "user_instructions", text)
	} else if path := Path("AGENTS.md"); files.Exists(path) {
		add(path, "user_instructions", files.Text(path))
	}
	if c.Project {
		for _, p := range ProjectFiles(c.Dir) {
			add(p, "project_instructions", files.Text(p))
		}
	}
	var lines []string
	for _, s := range Skills(c.Dir, c.Project) {
		if !s.Hidden {
			lines = append(lines, "- "+s.Name+": "+s.Description+" ("+s.Path+")")
		}
	}
	if len(lines) > 0 {
		parts = append(parts, "<skills>\nInstructions the person keeps for particular kinds of task, one file each. Read a file when your task matches its description.\n"+strings.Join(lines, "\n")+"\n</skills>")
	}
	if mcpNote != "" {
		parts = append(parts, mcpNote)
	}
	return "<context>\n" + strings.Join(parts, "\n") + "\n</context>\n\n", nil
}

//go:embed commands.json
var builtins []byte
var commandName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,39}$`)

type Command struct{ Description, Body string }

func Commands(c Config) map[string]Command {
	var data map[string][2]string
	if err := json.Unmarshal(builtins, &data); err != nil {
		panic(err)
	}
	out := map[string]Command{}
	for k, v := range data {
		out[k] = Command{v[0], v[1]}
	}
	for _, s := range Skills(c.Dir, c.Project) {
		name := strings.ToLower(s.Name)
		if commandName.MatchString(name) {
			out["skill:"+name] = Command{obj.Clip(s.Description, 200), "Use the `" + name + "` skill: read " + s.Path + " first and follow it.\n\n$ARGUMENTS"}
		}
	}
	roots := []string{Path("commands")}
	if c.Project {
		for _, base := range ProjectDirs(c.Dir) {
			roots = append(roots, filepath.Join(base, ".gohand", "commands"))
		}
	}
	for _, root := range roots {
		entries, _ := os.ReadDir(root)
		for _, e := range entries {
			name, ok := strings.CutSuffix(e.Name(), ".md")
			name = strings.ToLower(name)
			if !ok || !commandName.MatchString(name) {
				continue
			}
			meta, body := frontMatter(files.Text(filepath.Join(root, e.Name())))
			desc := meta["description"]
			if desc == "" {
				desc, _, _ = strings.Cut(strings.TrimSpace(body), "\n")
				desc = strings.TrimSpace(strings.TrimLeft(desc, "#"))
			}
			out[name] = Command{obj.Clip(strings.Join(strings.Fields(desc), " "), 200), body}
		}
	}
	return out
}

func Expand(c Config, text string) (string, bool) {
	head, args, _ := strings.Cut(strings.TrimSpace(text), " ")
	if !strings.HasPrefix(head, "/") {
		return text, false
	}
	cmd, ok := Commands(c)[strings.ToLower(head[1:])]
	if !ok {
		return text, false
	}
	expanded, _ := cmd.Expand(strings.TrimSpace(args))
	return expanded, true
}

// Expand also reports where each copy of args starts. The terminal must
// distinguish the user's attachment markers from examples in the template.
func (cmd Command) Expand(args string) (string, []int) {
	body := strings.TrimSpace(cmd.Body)
	if args == "" {
		return strings.TrimSpace(strings.ReplaceAll(body, "$ARGUMENTS", "")), nil
	}
	parts := strings.Split(body, "$ARGUMENTS")
	if len(parts) == 1 {
		if body != "" {
			body += "\n\n"
		}
		return body + args, []int{len(body)}
	}
	var offsets []int
	at := 0
	for _, part := range parts[:len(parts)-1] {
		at += len(part)
		offsets = append(offsets, at)
		at += len(args)
	}
	return strings.Join(parts, args), offsets
}
