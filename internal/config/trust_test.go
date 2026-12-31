package config

import (
	"os/exec"
	"path/filepath"
	"testing"
)

func TestGitTrustDistinguishesTrailingSpace(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	repo := filepath.Join(t.TempDir(), "repo")
	for _, dir := range []string{repo, repo + " "} {
		if out, err := exec.Command("git", "init", "-q", dir).CombinedOutput(); err != nil {
			t.Fatalf("git init: %v: %s", err, out)
		}
	}
	if err := SetTrust(repo, true); err != nil {
		t.Fatal(err)
	}
	settings, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if trusted, known := Trust(settings, repo+" "); trusted || known {
		t.Fatalf("%q inherited the trust decision for %q", repo+" ", repo)
	}
}
