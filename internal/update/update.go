// Package update discovers and installs stable GoHand releases from GitHub.
package update

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const latestURL = "https://api.github.com/repos/bx2/GoHand/releases/latest"
const downloads = "https://github.com/bx2/GoHand/releases/download/"

func version(tag string) ([3]int, bool) {
	var v [3]int
	s := strings.TrimPrefix(tag, "v")
	_, err := fmt.Sscanf(s, "%d.%d.%d", &v[0], &v[1], &v[2])
	return v, err == nil && v[0] >= 0 && v[1] >= 0 && v[2] >= 0 && fmt.Sprintf("%d.%d.%d", v[0], v[1], v[2]) == s
}

func get(ctx context.Context, url string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		return nil, fmt.Errorf("fetch %s: %s", url, res.Status)
	}
	return res.Body, nil
}

// Check returns an empty tag if the installed version is current or newer.
func Check(ctx context.Context, current string) (string, error) {
	return check(ctx, current, latestURL)
}

func check(ctx context.Context, current, url string) (string, error) {
	old, ok := version(current)
	if !ok {
		return "", fmt.Errorf("cannot update source build %s; install a release first", current)
	}
	r, err := latest(ctx, url)
	if err != nil {
		return "", err
	}
	next, _ := version(r.Tag)
	for i, n := range next {
		if n > old[i] {
			return r.Tag, nil
		}
		if n < old[i] {
			break
		}
	}
	return "", nil
}

type release struct {
	Tag  string `json:"tag_name"`
	Body string `json:"body"`
}

func latest(ctx context.Context, url string) (release, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	body, err := get(ctx, url)
	if err != nil {
		return release{}, err
	}
	defer body.Close()
	var r release
	if err := json.NewDecoder(io.LimitReader(body, 1<<20)).Decode(&r); err != nil {
		return release{}, err
	}
	if _, ok := version(r.Tag); !ok {
		return release{}, fmt.Errorf("invalid release tag %q", r.Tag)
	}
	return r, nil
}

// Changelog returns the latest stable release notes, including on source builds.
func Changelog(ctx context.Context) (string, error) {
	return changelog(ctx, latestURL)
}

func changelog(ctx context.Context, url string) (string, error) {
	r, err := latest(ctx, url)
	if err != nil {
		return "", err
	}
	notes := strings.TrimSpace(strings.ReplaceAll(r.Body, "\r\n", "\n"))
	if notes == "" {
		notes = "No release notes published."
	}
	return "GoHand " + r.Tag + "\n" + notes, nil
}

// Install replaces the executable, preserving any symlink used to run it.
func Install(ctx context.Context, tag string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	path, err := filepath.EvalSymlinks(exe)
	if err != nil {
		return err
	}
	original, err := os.Stat(path)
	if err != nil {
		return err
	}
	if runtime.GOOS == "linux" {
		// The path from os.Executable can name a replacement, but /proc/self/exe
		// still points to the inode this process is running.
		running, err := os.Stat("/proc/self/exe")
		if err != nil {
			return err
		}
		if !os.SameFile(original, running) {
			return fmt.Errorf("%s changed since launch; restart GoHand before updating", path)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	return install(ctx, downloads+tag+"/", "gohand-"+runtime.GOOS+"-"+runtime.GOARCH, path, original)
}

func install(ctx context.Context, base, asset, path string, original os.FileInfo) error {
	sums, err := get(ctx, base+"checksums.txt")
	if err != nil {
		return err
	}
	defer sums.Close()
	var expected string
	scan := bufio.NewScanner(io.LimitReader(sums, 64<<10))
	for scan.Scan() {
		fields := strings.Fields(scan.Text())
		if len(fields) == 2 && fields[1] == asset {
			expected = fields[0]
			break
		}
	}
	if err := scan.Err(); err != nil {
		return err
	}
	if len(expected) != sha256.Size*2 {
		return fmt.Errorf("missing SHA-256 checksum for %s", asset)
	}
	body, err := get(ctx, base+asset)
	if err != nil {
		return err
	}
	defer body.Close()
	tmp, err := os.CreateTemp(filepath.Dir(path), ".gohand-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, hash), body)
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if n == 0 || fmt.Sprintf("%x", hash.Sum(nil)) != expected {
		return fmt.Errorf("checksum verification failed for %s", asset)
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !os.SameFile(original, info) {
		return fmt.Errorf("%s changed during update; retry", path)
	}
	if err := os.Chmod(tmp.Name(), info.Mode().Perm()); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
