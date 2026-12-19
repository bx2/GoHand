package auth

import (
	"os"
	"testing"

	"gohand/internal/config"
	"gohand/internal/obj"
)

func TestCredentialScope(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("OPENROUTER_API_KEY", "router-key")
	t.Setenv("PROXY_KEY", "proxy-key")
	if err := SetKey("OPENAI_API_KEY", "stored-key"); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(config.Path("auth.json"))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal(info, err)
	}
	type settings = obj.Object
	const proxy = "https://api.openai.com.invalid/v1"
	for _, tc := range []struct {
		name            string
		personal, flags settings
		key             string
	}{
		{"default", nil, nil, "stored-key"},
		{"openrouter", nil, settings{"provider": "openrouter"}, "router-key"},
		{"custom", settings{"api_base": proxy}, nil, ""},
		{"override model service", settings{"api_key_env": "OPENAI_API_KEY"}, settings{"api_base": proxy}, ""},
		{"override router", settings{"provider": config.Chat, "api_key_env": "OPENROUTER_API_KEY"}, settings{"api_base": proxy}, ""},
		{"explicit", nil, settings{"api_base": proxy, "api_key_env": "PROXY_KEY"}, "proxy-key"},
		{"deliberate proxy", settings{"api_base": proxy, "api_key_env": "OPENAI_API_KEY"}, nil, "stored-key"},
		{"none", settings{"auth": "none"}, nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := config.New(t.TempDir(), false, tc.personal, tc.flags)
			if err != nil {
				t.Fatal(err)
			}
			key, kind, err := Token(t.Context(), c, "")
			if err != nil || key != tc.key || (kind == "none") != (tc.key == "") {
				t.Fatalf("unexpected credential kind %q for %s: %v", kind, c.Base, err)
			}
		})
	}
}
