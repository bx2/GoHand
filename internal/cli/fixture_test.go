package cli

import (
	"net/http"
	"net/url"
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
