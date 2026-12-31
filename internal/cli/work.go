package cli

import (
	"context"
	"fmt"
	"os"
	"strings"

	"gohand/internal/acp"
	"gohand/internal/config"
	"gohand/internal/session"
	"gohand/internal/update"
)

func command(ctx context.Context, o options) int {
	switch o.command {
	case "acp":
		acp.Serve(ctx, o.flags, os.Stdin, os.Stdout)
		return 0
	case "doctor":
		return doctor(ctx, o)
	case "stats":
		return stats(o)
	case "gc":
		return cleanup(o)
	case "update":
		message, _, err := runUpdate(ctx, func(tag string) {
			fmt.Printf("Updating GoHand %s → %s…\n", config.Version, tag)
		})
		if err != nil {
			return failure(err)
		}
		fmt.Println(message)
		return 0
	case "models", "check":
		return modelCommand(ctx, o)
	case "trace":
		return trace(o)
	case "mcp":
		return mcpCommand(ctx, o)
	case "auth":
		return accountCommand(ctx, o)
	case "status":
		return credentialStatus(o)
	case "sessions":
		return sessionsCommand(o)
	case "skills":
		ok, _ := config.Trust(o.settings, o.dir)
		fmt.Println(safe(skillText(o.dir, ok, true)))
		return 0
	}
	return 2
}

func sessionsCommand(o options) int {
	f := flags("sessions")
	all := f.Bool("all", false, "")
	limit := f.Int("limit", 20, "")
	yes := f.BoolP("yes", "y", false, "")
	html := f.Bool("html", false, "")
	path := f.StringP("output", "o", "", "")
	if err := f.Parse(o.args); err != nil {
		return problem(err)
	}
	if f.NArg() > 2 {
		return problem(fmt.Errorf("usage: gohand sessions [export|rm] [id]"))
	}
	switch f.Arg(0) {
	case "export", "rm":
		s, err := session.Find(f.Arg(1))
		if err != nil {
			return failure(err)
		}
		if f.Arg(0) == "rm" {
			if !*yes {
				fmt.Printf("Delete session %s (%s)? [y/N] ", s.ID, safe(s.Title))
				var answer string
				fmt.Fscanln(os.Stdin, &answer)
				if strings.ToLower(answer) != "y" {
					return 1
				}
			}
			if err = s.Remove(false); err != nil {
				return failure(err)
			}
			fmt.Println("Deleted", s.ID)
			return 0
		}
		if *path != "" {
			format := ""
			if *html {
				format = "html"
			}
			if _, err = s.Export(*path, format); err != nil {
				return failure(err)
			}
			fmt.Println("Exported to", *path)
		} else {
			report, err := s.ReadReport(*html)
			if err != nil {
				return failure(err)
			}
			fmt.Print(stdoutText(report))
		}
		return 0
	case "list", "":
		dir := o.dir
		if *all {
			dir = ""
		}
		list := session.List(dir, false)
		for _, s := range list[:min(len(list), max(0, *limit))] {
			where := ""
			if *all {
				where = "  " + safe(s.Dir)
			}
			fmt.Printf("%s  %s  %4d calls  %6.2fM in  %.60s%s\n", s.ID, s.Updated.Local().Format("2006-01-02 15:04"), s.State.Calls, float64(s.State.Input)/1e6, safe(s.Title), where)
		}
		if len(list) == 0 {
			if *all {
				fmt.Println("No sessions yet.")
			} else {
				fmt.Println("No sessions here yet.")
			}
		}
		return 0
	}
	return problem(fmt.Errorf("unknown sessions command: %s", f.Arg(0)))
}

func runUpdate(ctx context.Context, progress func(string)) (message string, installed bool, err error) {
	tag, err := update.Check(ctx, config.Version)
	if err != nil {
		return "", false, err
	}
	if tag == "" {
		return "GoHand " + config.Version + " is up to date.", false, nil
	}
	if progress != nil {
		progress(tag)
	}
	if err := update.Install(ctx, tag); err != nil {
		return "", false, err
	}
	return "Updated to GoHand " + tag + ". Restart GoHand to use the new version.", true, nil
}
