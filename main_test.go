package main

import (
	"bytes"
	"debug/buildinfo"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestLicense(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "gohand")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	// The binary must carry the notices even outside the checkout, without
	// credentials, a session, or a usable configuration directory.
	t.Setenv("GOHAND_HOME", filepath.Join(bin, "unwritable"))
	for _, tc := range []struct {
		file string
		args []string
	}{
		{"LICENSE", []string{"license"}},
		{"THIRD_PARTY_NOTICES.md", []string{"license", "--third-party"}},
	} {
		t.Run(tc.file, func(t *testing.T) {
			want, err := os.ReadFile(tc.file)
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(bin, tc.args...)
			cmd.Dir = dir
			got, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("%v: %s", err, got)
			}
			if !bytes.Equal(got, want) {
				t.Fatalf("%v did not reproduce %s", tc.args, tc.file)
			}
		})
	}
	t.Run("usage", func(t *testing.T) {
		for _, arg := range []string{"--unknown", "extra"} {
			cmd := exec.Command(bin, "license", arg)
			cmd.Dir = dir
			got, err := cmd.CombinedOutput()
			if err == nil || cmd.ProcessState.ExitCode() != 2 || !bytes.Contains(got, []byte("usage: gohand license")) {
				t.Errorf("unexpected result for %q: %v: %s", arg, err, got)
			}
		}
	})
	t.Run("dependencies", func(t *testing.T) {
		info, err := buildinfo.ReadFile(bin)
		if err != nil {
			t.Fatal(err)
		}
		if len(info.Deps) == 0 {
			t.Fatal("no dependency information in executable")
		}
		b, err := os.ReadFile("THIRD_PARTY_NOTICES.md")
		if err != nil {
			t.Fatal(err)
		}
		notices := string(b)
		for _, dep := range info.Deps {
			if !strings.Contains(notices, "`"+dep.Path+"`") {
				t.Errorf("add %s %s to THIRD_PARTY_NOTICES.md", dep.Path, dep.Version)
			}
		}
	})
}
