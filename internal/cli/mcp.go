package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/mcp"
	"gohand/internal/obj"
)

func failure(err error) int { fmt.Fprintln(os.Stderr, safe(err.Error())); return 1 }
func mcpCommand(ctx context.Context, o options) int {
	f := flags("mcp")
	raw := f.Bool("json", false, "")
	url := f.String("url", "", "")
	timeout := f.Float64("timeout", 0, "")
	persistent := f.Bool("persistent", false, "")
	headers := f.StringArray("header", nil, "")
	env := f.StringArray("env", nil, "")
	if err := f.Parse(o.args); err != nil {
		return problem(err)
	}
	action, name, tool := f.Arg(0), f.Arg(1), f.Arg(2)
	if action == "add" || action == "remove" {
		if !mcp.ValidName.MatchString(name) {
			return problem(errors.New("A server's name is letters, digits, `_`, `.` and `-`."))
		}
		spec := Item{}
		if action == "add" {
			argv := f.Args()[min(2, f.NArg()):]
			if (*url == "") == (len(argv) == 0) {
				return problem(errors.New("Give either --url URL or, after `--`, the command that starts the server."))
			}
			if *url != "" {
				spec["url"] = *url
			} else {
				spec["command"] = argv[0]
				spec["args"] = argv[1:]
				if *persistent {
					spec["persistent"] = true
				}
			}
			for k, pairs := range map[string][]string{"headers": *headers, "env": *env} {
				if len(pairs) == 0 {
					continue
				}
				values := Item{}
				for _, p := range pairs {
					key, v, ok := strings.Cut(p, "=")
					if !ok {
						return problem(fmt.Errorf("'%s' is not NAME=VALUE.", p))
					}
					values[key] = v
				}
				spec[k] = values
			}
		}
		err := files.Update(config.Path("config.json"), func(v Item) error {
			entries := v.Get("mcp_servers").With(nil)
			if action == "remove" {
				if entries[name] == nil {
					return fmt.Errorf("No MCP server is called '%s'.", name)
				}
				delete(entries, name)
			} else {
				entries[name] = spec
			}
			v["mcp_servers"] = entries
			return nil
		})
		if err != nil {
			return failure(err)
		}
		if action == "remove" {
			fmt.Printf("Removed %s.\n", name)
		} else {
			fmt.Printf("Added %s: %s\nNew sessions are told about it; `gohand mcp tools %s` checks that it answers.\n", name, safe(mcp.Server{Item: spec}.Describe()), name)
		}
		return 0
	}
	trusted, _ := config.Trust(o.settings, o.dir)
	servers, err := mcp.Load(o.dir, trusted)
	if err != nil {
		return failure(err)
	}
	if path := os.Getenv("GOHAND_SESSION"); path != "" {
		if err := mcp.SessionServers(path, servers); err != nil {
			return failure(err)
		}
	}
	names := servers.Names()
	if action == "list" || action == "" {
		for _, n := range names {
			spec := servers[n]
			tag := ""
			if spec.Bool("persistent") {
				tag = " (persistent)"
			}
			fmt.Println(n + "  " + safe(spec.Describe()) + tag)
		}
		if len(names) == 0 {
			fmt.Println("No MCP servers. Add one with `gohand mcp add NAME -- COMMAND [ARGS...]` or `gohand mcp add NAME --url URL`.")
		}
		return 0
	}
	spec, ok := servers[name]
	if !ok {
		note := "none is set up (`gohand mcp add`)"
		if len(names) > 0 {
			note = "there are: " + strings.Join(names, ", ")
		}
		return problem(fmt.Errorf("No MCP server is called '%s'; %s.", name, note))
	}
	if action == "_daemon" {
		if err = mcp.Serve(ctx, name, spec); err != nil {
			return failure(err)
		}
		return 0
	}
	req := Item{"op": action, "tool": tool}
	switch action {
	case "tools":
	case "call":
		if tool == "" {
			return problem(errors.New("Give the name of the tool to call."))
		}
		arg := f.Arg(3)
		if arg == "-" {
			b, e := io.ReadAll(os.Stdin)
			if e != nil {
				return failure(e)
			}
			arg = string(b)
		}
		if arg == "" {
			arg = "{}"
		}
		var args Item
		if err = json.Unmarshal([]byte(arg), &args); err != nil || args == nil {
			return problem(errors.New(`The arguments must be a JSON object, e.g. '{"path": "README.md"}'.`))
		}
		req["arguments"] = args
	default:
		return problem(errors.New("usage: gohand mcp [list|add|remove|tools|call]"))
	}
	result, err := mcp.Run(ctx, name, spec, time.Duration(*timeout*float64(time.Second)), req)
	if err != nil {
		return failure(fmt.Errorf("%s: %w", name, err))
	}
	if action == "call" {
		fmt.Println(safe(mcp.Result(result)))
		if result.Bool("isError") {
			return 1
		}
		return 0
	}
	tools := result.Objects("tools")
	if *raw {
		fmt.Println(mcp.Pretty(tools))
		return 0
	}
	var advertised []string
	for _, t := range tools {
		n := t.String("name")
		desc := strings.TrimSpace(safe(t.String("description")))
		if tool == "" {
			first, _, _ := strings.Cut(desc, "\n")
			fmt.Printf("%s  %s\n", safe(n), obj.Clip(first, 160))
		} else if tool == n {
			fmt.Printf("%s\n%s\n\nInput schema:\n%s\n", safe(n), desc, mcp.Pretty(t.Get("inputSchema").With(nil)))
			return 0
		}
		advertised = append(advertised, n)
	}
	if tool != "" {
		return failure(fmt.Errorf("%s has no tool '%s'; it has: %s.", name, tool, strings.Join(advertised, ", ")))
	}
	if len(tools) == 0 {
		fmt.Printf("%s offers no tools.\n", name)
	}
	return 0
}
