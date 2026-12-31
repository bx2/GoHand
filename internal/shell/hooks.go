package shell

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"gohand/internal/config"
	"gohand/internal/obj"
)

func Hook(ctx context.Context, event, dir, id string, payload obj.Object) string {
	conf, err := config.Load()
	if err != nil {
		if event == "pre_bash" {
			return err.Error()
		}
		return ""
	}
	v := conf.Get("hooks")[event]
	if v == nil {
		return ""
	}
	specs, ok := v.([]any)
	if !ok {
		specs = []any{v}
	}
	body, _ := obj.JSON(payload.With(obj.Object{"event": event, "session": id, "cwd": dir}), "")
	for _, s := range specs {
		cmd, _ := s.(string)
		timeout := 15.0
		if spec := obj.As(s); spec != nil {
			cmd = spec.String("command")
			if v, e := strconv.ParseFloat(fmt.Sprint(spec["timeout_s"]), 64); e == nil {
				timeout = min(120, max(1, v))
			}
		}
		if strings.TrimSpace(cmd) == "" {
			continue
		}
		reason := runHook(ctx, dir, cmd, body, timeout)
		if reason != "" && event == "pre_bash" {
			return reason
		}
	}
	return ""
}

func runHook(ctx context.Context, dir, command string, body []byte, timeout float64) string {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(timeout*1e9))
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", command)
	cmd.Dir = dir
	// A notifier may inherit any of the three streams. Use files so Wait
	// never blocks copying to or from a pipe after the hook exits.
	var streams [3]*os.File
	for i := range streams {
		f, err := os.CreateTemp("", "gohand-hook")
		if err != nil {
			return fmt.Sprintf("hook could not run (%s)", err)
		}
		defer f.Close()
		if err := os.Remove(f.Name()); err != nil {
			return fmt.Sprintf("hook could not run (%s)", err)
		}
		streams[i] = f
	}
	if _, err := streams[0].WriteAt(body, 0); err != nil {
		return fmt.Sprintf("hook could not run (%s)", err)
	}
	cmd.Stdin, cmd.Stderr, cmd.Stdout = streams[0], streams[1], streams[2]
	err := cmd.Run()
	if err == nil {
		return ""
	}
	if ctx.Err() != nil {
		return fmt.Sprintf("hook timed out after %gs", timeout)
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		return fmt.Sprintf("hook could not run (%s)", err)
	}
	for _, f := range streams[1:] {
		b, _ := io.ReadAll(io.NewSectionReader(f, 0, 65536))
		if text := strings.TrimSpace(string(b)); text != "" {
			return obj.Clip(text, 1000)
		}
	}
	return fmt.Sprintf("hook exited with status %d", exit.ExitCode())
}
