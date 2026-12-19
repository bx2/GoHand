package cli

import (
	"embed"
	"net/http"
	"net/url"
	"os"
	"testing"
)

// Run the actual CLI with production endpoint selection but route provider
// traffic to a loopback fixture. No endpoint override ships in the binary.
type fixtureTransport struct{ target *url.URL }

func (f fixtureTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Hostname() == "api.openai.com" || r.URL.Hostname() == "openrouter.ai" {
		r = r.Clone(r.Context())
		r.URL.Scheme = f.target.Scheme
		r.URL.Host = f.target.Host
		r.Host = f.target.Host
	}
	if r.URL.Hostname() != "127.0.0.1" {
		return nil, http.ErrNotSupported
	}
	return (&http.Transport{DisableKeepAlives: true}).RoundTrip(r)
}

func TestFixtureCLI(t *testing.T) {
	endpoint := os.Getenv("GOHAND_TEST_ENDPOINT")
	if endpoint == "" {
		t.Skip("used by the differential provider tests")
	}
	target, err := url.Parse(endpoint)
	if err != nil || target.Hostname() != "127.0.0.1" {
		t.Fatal("expected loopback test server")
	}
	http.DefaultTransport = fixtureTransport{target}
	os.Exit(Run(t.Context(), os.Args[3:], embed.FS{}))
}
