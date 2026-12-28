// Package cli contains the shell-facing interface. The terminal and -p share
// option handling, model selection, first-message context, and session files.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/spf13/pflag"

	"gohand/internal/agent"
	"gohand/internal/config"
	"gohand/internal/mcp"
	"gohand/internal/obj"
	"gohand/internal/session"
)

type Item = obj.Object

var help = `GoHand — a coding agent that leaves decisions to the model.

Usage: gohand [options] ["first message"]
       gohand [options] -p TASK
       gohand COMMAND [options]

  -p, --print TASK       run without the terminal UI; - reads from stdin
      --json             with -p: emit one JSON event per line
      --resume ID        open a saved session by ID or unique prefix
      --fork             resume a copy, leaving the original alone
      --model ID         override the session model
      --effort LEVEL     none, low, medium, high, xhigh, max, persistent
      --window SIZE      local token budget or configured preset
      --speed MODE       standard, fast, ultrafast (supported OpenAI models)
      --actors N         start N idle workers (0–64; default 0, on-demand only)
      --private-lines    allow paid private branches of active agents
      --persistent       use ` + config.PersistentModel + ` for up to 24 hours per task
      --provider NAME    openai-responses (default), openrouter or openai-chat
      --api-base URL     override the provider's API base
      --api-key-env VAR  name the variable with the API key
      --version          show version

Commands:
  auth                                list credentials
  auth SERVICE                        sign in with ChatGPT or save an API key
  auth --key-env VAR                  save an API key for a custom variable
  auth forget SERVICE                 revoke a sign-in or remove a saved key
  auth forget --key-env VAR           remove a saved key by variable name
  status                              show the credentials available
  models                              list models or update the catalog
  sessions                            list, export or remove sessions
  trace                               inspect or verify recorded model requests
  skills                              list available skills
  mcp                                 list, add, remove, inspect or call MCP servers
  acp                                 serve ACP v1 on standard input and output
  stats                               show token usage
  doctor                              check local setup without contacting a model
  gc                                  reclaim disk space
  update                              install the latest stable release
  check                               test a provider with a small task

For auth, SERVICE is chatgpt, openai or openrouter.

Commands run with your permissions, without a sandbox or approval prompts.`

type options struct {
	dir, task, first, id, command    string
	actors                           *int
	privateLines                     *bool
	args                             []string
	print, json, fork, version, help bool
	flags, settings                  Item
}

func flags(name string) *pflag.FlagSet {
	f := pflag.NewFlagSet(name, pflag.ContinueOnError)
	f.SetOutput(io.Discard)
	f.Usage = func() {}
	return f
}

func subcommand(name string) bool {
	switch name {
	case "auth", "status", "models", "sessions", "trace", "skills", "mcp", "stats", "doctor", "gc", "check", "acp", "update":
		return true
	}
	return false
}

func parse(args []string) (o options, err error) {
	// The first non-option word can be either a command or a whole first message.
	var top []string
scan:
	for i := 0; i < len(args); i++ {
		v := args[i]
		switch v {
		case "--":
			top = append(top, args[i:]...)
			break scan
		case "login":
			return o, errors.New("`gohand login` was replaced by `gohand auth chatgpt`, `gohand auth openai`, or `gohand auth openrouter`")
		case "logout":
			return o, errors.New("`gohand logout` was replaced by `gohand auth forget SERVICE` (chatgpt, openai or openrouter)")
		case "license":
			// Never send the former offline command to the model as a prompt.
			return o, errors.New("unknown command: license")
		case "--actors", "--resume", "-p", "--print", "--provider", "--model", "--effort", "--speed", "--window", "--api-base", "--api-key-env":
			if i+1 < len(args) {
				top = append(top, v, args[i+1])
				i++
				continue
			}
		default:
			if !strings.HasPrefix(v, "-") && subcommand(v) && o.first == "" {
				o.command = v
				o.args = args[i+1:]
				break scan
			}
			if !strings.HasPrefix(v, "-") {
				o.first = v
			}
		}
		top = append(top, v)
	}
	if o.command == "update" && len(args) != 1 {
		return o, errors.New("usage: gohand update")
	}
	f := flags("gohand")
	f.StringVarP(&o.task, "print", "p", "", "")
	f.BoolVar(&o.json, "json", false, "")
	f.BoolVar(&o.fork, "fork", false, "")
	f.BoolVar(&o.fork, "fork-session", false, "")
	f.Func("resume", "", func(id string) error {
		if strings.TrimSpace(id) == "" || strings.HasPrefix(id, "-") || subcommand(id) {
			return errors.New("expected a session ID (see `gohand sessions --all`)")
		}
		o.id = id
		return nil
	})
	f.BoolVarP(&o.help, "help", "h", false, "")
	f.BoolVar(&o.version, "version", false, "")
	actors := f.Int("actors", 0, "")
	privateLines := f.Bool("private-lines", false, "")
	persistent := f.Bool("persistent", false, "")
	names := map[string]string{"provider": "provider", "api-base": "api_base", "api-key-env": "api_key_env", "model": "model", "effort": "reasoning_effort", "speed": "speed", "window": "window"}
	for name := range names {
		f.String(name, "", "")
	}
	if err = f.Parse(top); err != nil {
		return
	}
	if f.Changed("actors") {
		if *actors < 0 || *actors > config.MaxActors {
			return o, fmt.Errorf("--actors expects 0 to %d idle workers", config.MaxActors)
		}
		o.actors = actors
	}
	if f.Changed("private-lines") {
		o.privateLines = privateLines
	}
	o.print = f.Changed("print")
	o.first = f.Arg(0)
	if f.NArg() > 1 {
		return o, fmt.Errorf("unexpected argument: %s", f.Arg(1))
	}
	if o.print && o.first != "" {
		return o, fmt.Errorf("give the task once: after -p, or as '%s' without -p", o.first)
	}
	o.flags = Item{}
	for k, key := range names {
		if value, _ := f.GetString(k); value != "" {
			o.flags[key] = value
		}
	}
	if f.Changed("window") {
		switch o.flags.String("window") {
		case "default", "extended", "maximum":
		default:
			if n, err := strconv.Atoi(o.flags.String("window")); err != nil || n <= 0 {
				return o, errors.New("--window requires a positive token count or default, extended, or maximum")
			}
		}
	}
	if f.Changed("speed") {
		switch o.flags.String("speed") {
		case "standard", "fast", "ultrafast":
		default:
			return o, errors.New("--speed requires standard, fast, or ultrafast")
		}
	}
	if *persistent {
		if f.Changed("effort") {
			return o, errors.New("--persistent is not allowed with --effort")
		}
		o.flags["reasoning_effort"] = "persistent"
	}
	if effort := o.flags.String("reasoning_effort"); effort == "persistent" {
		if o.flags["model"] == nil {
			o.flags["model"] = config.PersistentModel
		}
	} else if effort != "" && !slices.Contains(config.Levels, effort) {
		return o, fmt.Errorf("invalid reasoning effort: %s", effort)
	}
	if o.command == "" && o.flags["provider"] == config.Chat && (o.flags["api_base"] == nil || o.flags["model"] == nil) {
		return o, errors.New("--provider openai-chat needs --api-base and --model (for example --api-base https://openrouter.ai/api/v1 --model <model id> --api-key-env OPENROUTER_API_KEY).")
	}
	return
}

func problem(err error) int { fmt.Fprintln(os.Stderr, err); return 2 }

func Run(ctx context.Context, args []string) int {
	o, err := parse(args)
	if err != nil {
		return problem(err)
	}
	if o.help {
		fmt.Println(help)
		return 0
	}
	if o.version {
		fmt.Println("gohand", config.Version)
		return 0
	}
	if err = config.Init(); err != nil {
		return problem(err)
	}
	o.settings, err = config.Load()
	if err != nil {
		return problem(err)
	}
	o.dir, err = os.Getwd()
	if err != nil {
		return problem(err)
	}
	if path, e := filepath.EvalSymlinks(o.dir); e == nil {
		o.dir = path
	}
	switch {
	case o.command != "":
		return command(ctx, o)
	case o.print:
		return headless(ctx, o)
	default:
		return terminal(ctx, o)
	}
}

func (o options) earlier() (session.Session, error) {
	if o.id != "" {
		return session.Find(o.id)
	}
	return session.Session{}, nil
}

func (o options) resolved(s session.Session) (config.Config, error) {
	if s.ID == "" {
		c, err := config.New(o.dir, !o.print, o.settings, o.flags)
		c.Project, _ = config.Trust(o.settings, o.dir)
		return c, err
	}
	bound := []string{}
	for _, k := range []string{"provider", "api_base", "api_key_env"} {
		if o.flags[k] != nil {
			bound = append(bound, "--"+strings.ReplaceAll(k, "_", "-"))
		}
	}
	if len(bound) > 0 {
		fmt.Fprintln(os.Stderr, "Ignored for a resumed session:", strings.Join(bound, ", ")+".")
	}
	c, err := s.Config()
	if err != nil {
		return c, err
	}
	// A saved permission is an upper bound, not a grant. The terminal
	// can outlive a change to the personal settings, including on /fork.
	if c.Project {
		settings, err := config.Load()
		if err != nil {
			return c, err
		}
		c.Project, _ = config.Trust(settings, c.Dir)
	}
	if name := o.flags.String("model"); name != "" {
		if err = c.SetModel(name); err != nil {
			return c, err
		}
	}
	if effort := o.flags.String("reasoning_effort"); effort != "" {
		if err = c.SetEffort(effort); err != nil {
			return c, err
		}
	}
	if speed := o.flags.String("speed"); speed != "" {
		if err = c.OverrideSpeed(speed); err != nil {
			return c, err
		}
	}
	if preset := o.flags.String("window"); preset != "" {
		if err = c.SetWindow(preset); err != nil {
			return c, err
		}
	}
	return c, c.Check()
}

func (o options) subagentSettings() (int, bool) {
	actors, private := o.settings.Int("actors"), o.settings.Bool("private_lines")
	if o.actors != nil {
		actors = *o.actors
	}
	if o.privateLines != nil {
		private = *o.privateLines
	}
	return actors, private
}

func (o options) start(s session.Session, c config.Config) (*agent.Agent, error) {
	resuming := s.ID != ""
	var err error
	if s.ID == "" {
		s, err = agent.CreateSession(c, !o.print)
	} else if o.fork {
		parent := s.ID
		s, err = s.Fork()
		if err == nil {
			fmt.Fprintf(os.Stderr, "Forked %s into %s.\n", parent, s.ID)
		}
	}
	if err != nil {
		return nil, err
	}
	a, err := agent.New(s, c)
	if err != nil {
		return nil, err
	}
	if resuming && (o.flags["window"] != nil || o.flags["model"] != nil) {
		if err := a.ResumeWindow(o.flags.String("window")); err != nil {
			a.Client.Close()
			return nil, err
		}
	}
	if o.settings.Bool("trace_requests") {
		a.EnableTracing()
	}
	a.Terminal = !o.print
	a.Anchors = !o.print
	actors, private := o.subagentSettings()
	err = a.EnableActors(actors)
	if err == nil && private {
		err = a.EnablePrivateLines()
	}
	if err != nil {
		a.Close()
		return nil, err
	}
	return a, nil
}

func firstContext(c config.Config) (string, error) {
	return config.ContextBlock(c, mcp.Note(c.Dir, c.Project))
}

// A fresh -p task also saves the exact first request to task.md before the
// startup hook. Other turns need no environment lookup unless they are first.
func cliTurn(c config.Config, msg agent.Message) agent.Turn {
	return agent.Turn{Message: msg, InitialContext: sync.OnceValues(func() (string, error) { return firstContext(c) })}
}
