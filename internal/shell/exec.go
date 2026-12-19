// Package shell runs user commands and the agent's bash tool. An output file
// rather than a pipe lets the terminal follow progress and lets detached jobs
// outlive the parent without delaying its Wait.
package shell

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"gohand/internal/config"
	"gohand/internal/obj"
)

var core = strings.Fields("HOME LANG LC_ALL LC_CTYPE LOGNAME PATH SHELL TERM TMPDIR USER TZ FREEHAND_HOME FREEHAND_SESSION GOHAND_HOME GOHAND_SESSION")

func matches(name string, patterns []string) bool {
	for _, pattern := range patterns {
		if ok, _ := filepath.Match(strings.ToUpper(pattern), strings.ToUpper(name)); ok {
			return true
		}
	}
	return false
}

func Env(policy *config.ShellPolicy, home string) []string {
	if policy == nil {
		policy = &config.ShellPolicy{}
	}
	env := map[string]string{}
	for _, pair := range os.Environ() {
		key, value, _ := strings.Cut(pair, "=")
		switch strings.ToLower(policy.Inherit) {
		case "none":
			continue
		case "core":
			if !slices.Contains(core, key) {
				continue
			}
		}
		if policy.IgnoreDefault != nil && !*policy.IgnoreDefault && matches(key, []string{"*KEY*", "*SECRET*", "*TOKEN*"}) {
			continue
		}
		if matches(key, policy.Exclude) || len(policy.Only) > 0 && !matches(key, policy.Only) {
			continue
		}
		env[key] = value
	}
	for k, v := range policy.Set {
		if v != nil {
			env[k] = fmt.Sprint(v)
		}
	}
	if home != "" {
		env["GOHAND_SESSION"] = home
		env["FREEHAND_SESSION"] = home
	}
	out := make([]string, 0, len(env))
	for k, v := range env {
		out = append(out, k+"="+v)
	}
	return out
}

const DefaultOutputLimit = 40000

type Result struct {
	Code         int
	Killed       bool
	Duration     time.Duration
	Chars        int
	Output, Text string
}

func Run(ctx context.Context, c config.Config, home, command, output string, timeout int) (Result, error) {
	var r Result
	bin, err := exec.LookPath("bash")
	if err != nil {
		bin = "sh"
	}
	if err = os.MkdirAll(filepath.Dir(output), 0700); err != nil {
		return r, err
	}
	f, err := os.OpenFile(output, os.O_CREATE|os.O_RDWR|os.O_TRUNC|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return r, err
	}
	defer f.Close()
	prefix := "$ " + command + "\n"
	if _, err = io.WriteString(f, prefix); err != nil {
		return r, err
	}
	start := time.Now()
	run, cancel := context.WithTimeout(ctx, time.Duration(timeout)*time.Second)
	defer cancel()
	cmd := exec.CommandContext(run, bin, "-lc", command)
	cmd.Dir = c.Dir
	cmd.Env = Env(c.Shell, home)
	cmd.Stdout = f
	cmd.Stderr = f
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	err = cmd.Run()
	if ctx.Err() != nil {
		return r, ctx.Err()
	}
	if err != nil && cmd.ProcessState == nil {
		return r, err
	}
	r.Duration = time.Since(start)
	r.Killed = run.Err() == context.DeadlineExceeded
	r.Code = cmd.ProcessState.ExitCode()
	if status, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		r.Code = -int(status.Signal())
	}
	outputText, err := readOutput(f)
	if err != nil {
		return r, err
	}
	r.Output = strings.TrimPrefix(outputText, prefix)
	r.Chars = utf8.RuneCountInString(r.Output)
	limit := c.OutputLimit
	if limit == 0 {
		limit = DefaultOutputLimit
	}
	shown := obj.Truncate(r.Output, limit, fmt.Sprintf("\n…[%d chars truncated; full output: %s]…\n", r.Chars-limit, output))
	if strings.TrimSpace(shown) != "" {
		r.Text = strings.TrimRight(shown, "\n") + "\n"
	}
	if r.Killed {
		r.Text += fmt.Sprintf("[killed after %ds timeout]", timeout)
	} else {
		r.Text += fmt.Sprintf("[exit %d, %.1fs]", r.Code, r.Duration.Seconds())
	}
	return r, nil
}

func readOutput(f *os.File) (string, error) {
	st, err := f.Stat()
	if err != nil {
		return "", err
	}
	size := st.Size()
	const half = 2000000
	var buf strings.Builder
	if _, err = io.Copy(&buf, io.NewSectionReader(f, 0, min(size, 2*half))); err != nil {
		return "", err
	}
	if size > 2*half {
		head := buf.String()[:half]
		buf.Reset()
		buf.WriteString(head)
		fmt.Fprintf(&buf, "\n…[%d bytes omitted here; full output: %s]…\n", size-2*half, f.Name())
		if _, err = io.Copy(&buf, io.NewSectionReader(f, size-half, half)); err != nil {
			return "", err
		}
	}
	return strings.ToValidUTF8(buf.String(), "�"), nil
}

// Parts separates the visible shell output and exit receipt.
func Parts(result string) (body, status string, ok bool) {
	k := strings.LastIndexByte(result, '\n')
	if !strings.HasPrefix(result[k+1:], "[") {
		return result, "not run", false
	}
	parts := strings.Split(strings.Trim(result[k+1:], "[]"), ", ")
	ok = parts[0] == "exit 0"
	if ok {
		parts = parts[1:]
	}
	return result[:max(k, 0)], strings.Join(parts, " · "), ok
}
