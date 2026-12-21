package cli

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/obj"
	"gohand/internal/session"
)

func trace(o options) int {
	f := flags("trace")
	verify := f.Bool("verify", false, "")
	n := f.Int("request", 0, "")
	out := f.StringP("output", "o", "", "")
	if err := f.Parse(o.args); err != nil {
		return problem(err)
	}
	if f.NArg() > 1 {
		return problem(errors.New("usage: gohand trace [id] [--verify | --request N [-o file]]"))
	}
	var s session.Session
	var err error
	if f.NArg() == 0 {
		list := session.List(o.dir, false)
		if len(list) == 0 {
			return failure(errors.New("No session here yet (pass a session ID)."))
		}
		s = list[0]
	} else if s, err = session.Find(f.Arg(0)); err != nil {
		return failure(err)
	}
	var rows strings.Builder
	var bad []string
	var req Item
	count, failed := 0, 0
	walk := s.ListTrace
	if *verify || f.Changed("request") {
		walk = s.WalkTrace
	}
	edits, err := walk(func(e session.TraceEntry) {
		count++
		if count == *n {
			req = e.Body()
		}
		if (*verify || *n == count) && !e.Verified() {
			bad = append(bad, strconv.Itoa(count))
		}
		if e.Status != "completed" && e.Status != "incomplete" {
			failed++
		}
		fmt.Fprintf(&rows, "%4d  %4d  %5d  %4d  %s\n", count, e.Turn, e.Length, e.Length-e.Prefix, safe(e.Status))
	})
	if err != nil {
		return failure(err)
	}
	if count == 0 {
		msg := s.ID + " has no recorded requests."
		if !o.settings.Bool("trace_requests") {
			msg += fmt.Sprintf(` To record future requests, set "trace_requests": true under "debug" in %s and restart GoHand.`, safe(config.Path("config.json")))
		}
		return failure(errors.New(msg))
	}
	switch {
	case f.Changed("request"):
		if req == nil {
			return failure(fmt.Errorf("No request %d; this session has 1 to %d.", *n, count))
		}
		if *out == "" {
			b, _ := obj.JSON(req, " ")
			os.Stdout.Write(b)
		} else {
			if err = files.WriteJSON(*out, req); err != nil {
				return failure(err)
			}
			fmt.Printf("Request %d written to %s\n", *n, *out)
			if len(bad) > 0 {
				fmt.Fprintln(os.Stderr, "This request does not match the recorded hash.")
			}
		}
	case *verify:
		fmt.Printf("%d of %d requests rebuild exactly as sent", count-len(bad), count)
		if len(bad) > 0 {
			fmt.Println("; these do not: " + strings.Join(bad, ", "))
			return 1
		}
		fmt.Println()
	default:
		fmt.Printf("%s · %d recorded requests (%d failed) · %d context edits\n   #  turn  items   new  outcome\n%s", s.ID, count, failed, edits, rows.String())
	}
	return 0
}
