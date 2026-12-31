package update

import (
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

type mockRelease string

func (release mockRelease) RoundTrip(req *http.Request) (*http.Response, error) {
	const asset = "gohand-linux-" + runtime.GOARCH
	var body string
	switch filepath.Base(req.URL.Path) {
	case "checksums.txt":
		body = fmt.Sprintf("%x  %s\n", sha256.Sum256([]byte(release)), asset)
	case asset:
		body = string(release)
	default:
		return nil, fmt.Errorf("unexpected download: %s", req.URL)
	}
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func TestStaleProcessCannotReplaceInstalledUpdate(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	const name = "gohand-update-child"
	if child := os.Getenv("GOHAND_UPDATE_CHILD"); child == "" {
		// Run Install only in a disposable copy of the test executable.
		bin, err := os.ReadFile(exe)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(path, bin, 0755); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(path, "-test.run=^TestStaleProcessCannotReplaceInstalledUpdate$")
		cmd.Env = append(os.Environ(), "GOHAND_UPDATE_CHILD="+path)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		return
	} else if exe != child || filepath.Base(exe) != name {
		t.Fatal("unexpected test executable", exe)
	}

	previous := http.DefaultTransport
	defer func() { http.DefaultTransport = previous }()
	http.DefaultTransport = mockRelease("newer release")
	if err := Install(t.Context(), "v1.2.0"); err != nil {
		t.Fatal(err)
	}
	http.DefaultTransport = mockRelease("older release")
	if err := Install(t.Context(), "v1.1.0"); err == nil {
		t.Error("stale process installed an update")
	}
	if got, err := os.ReadFile(exe); err != nil || string(got) != "newer release" {
		t.Fatalf("installed binary: %q, %v", got, err)
	}
}
