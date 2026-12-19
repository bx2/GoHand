package mcp

import (
	"encoding/json"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

func TestCloseWithInheritedPipes(t *testing.T) {
	if os.Getenv("GOHAND_MCP_PIPE_HELPER") == "yes" {
		// The helper survives the server's process group and holds both pipes.
		child := exec.Command("sleep", "10")
		child.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		child.Stdout, child.Stderr = os.Stdout, os.Stderr
		if err := child.Start(); err != nil {
			t.Fatal(err)
		}
		if err := json.NewEncoder(os.Stdout).Encode(Item{"pid": child.Process.Pid}); err != nil {
			t.Fatal(err)
		}
		return
	}
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	srv := Server{Dir: t.TempDir(), Item: Item{"command": bin, "args": []string{"-test.run=^TestCloseWithInheritedPipes$"}, "env": Item{"GOHAND_MCP_PIPE_HELPER": "yes"}}}
	p, err := newProcess(t.Context(), srv)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case msg := <-p.messages:
		pid := msg.Int("pid")
		if pid <= 0 {
			t.Fatal("helper did not start", p.log.String())
		}
		defer syscall.Kill(pid, syscall.SIGKILL)
	case <-time.After(4 * time.Second):
		t.Fatal("no helper response")
	}
	closed := make(chan struct{})
	go func() { p.close(); close(closed) }()
	select {
	case <-closed:
		select {
		case <-p.done:
		default:
			t.Fatal("server was not reaped")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("close waited for the detached helper")
	}
}
