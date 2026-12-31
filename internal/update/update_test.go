package update

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestCheck(t *testing.T) {
	for _, tc := range []struct {
		current, latest, want string
		invalid               bool
	}{
		{"0.9.9", "v0.10.0", "v0.10.0", false},
		{"0.10.0", "0.10.1", "0.10.1", false},
		{"1.0.0", "0.10.1", "", false},
		{"1.0.0", "v1.0.0", "", false},
		{"dev", "1.0.0", "", true},
		{"1.0.0", "2.0.0-beta", "", true},
		{"1.0.0", "2.0.0/../main", "", true},
	} {
		t.Run(tc.current+"-"+tc.latest, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprintf(w, `{"tag_name":%q}`, tc.latest) }))
			defer server.Close()
			got, err := check(t.Context(), tc.current, server.URL)
			if got != tc.want || (err != nil) != tc.invalid {
				t.Fatalf("got %q, %v", got, err)
			}
		})
	}
}

func TestInstall(t *testing.T) {
	for _, tc := range []struct{ name, asset, body, want string }{
		{"verified", "binary", "new", "new"},
		{"wrong platform", "other", "new", "old"},
		{"corrupt", "binary", "broken", "old"},
		{"missing", "binary", "", "old"},
		{"concurrent", "binary", "new", "newer"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "gohand")
			if err := os.WriteFile(path, []byte("old"), 0755); err != nil {
				t.Fatal(err)
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/checksums.txt":
					fmt.Fprintf(w, "%x  %s\n", sha256.Sum256([]byte("new")), tc.asset)
				case "/binary":
					if tc.body == "" {
						http.NotFound(w, r)
						return
					}
					if tc.name == "concurrent" {
						other := path + ".other"
						if err := os.WriteFile(other, []byte("newer"), 0755); err != nil {
							t.Error(err)
						}
						if err := os.Rename(other, path); err != nil {
							t.Error(err)
						}
					}
					fmt.Fprint(w, tc.body)
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			original, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			err = install(t.Context(), server.URL+"/", "binary", path, original)
			if (err == nil) != (tc.want == "new") {
				t.Fatalf("install: %v", err)
			}
			got, err := os.ReadFile(path)
			if err != nil || string(got) != tc.want {
				t.Fatalf("got %q, %v", got, err)
			}
			entries, err := os.ReadDir(dir)
			if err != nil || len(entries) != 1 {
				t.Fatalf("unexpected files: %v %v", entries, err)
			}
			if info, err := os.Stat(path); err != nil || info.Mode()&0100 == 0 {
				t.Fatal("not executable")
			}
		})
	}
}

func TestChangelog(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{"First\r\nSecond\r\n", "First\nSecond"},
		{" ", "No release notes published."},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, `{"tag_name":"v1.2.3","body":%q}`, tc.body)
		}))
		got, err := changelog(t.Context(), server.URL)
		server.Close()
		if err != nil || got != "GoHand v1.2.3\n"+tc.want {
			t.Fatalf("got %q, %v", got, err)
		}
	}
}
