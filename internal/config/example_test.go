package config_test

import (
	"os"
	"reflect"
	"slices"
	"testing"

	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/shell"
)

func TestExamplePreservesDefaults(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	example, err := os.ReadFile("../../config.example.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := files.Write(config.Path("config.json"), example); err != nil {
		t.Fatal(err)
	}
	s, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if s["trace_requests"] != false {
		t.Fatal("example must not enable request tracing")
	}
	if s["preconnect"] != true || s["request_prewarm"] != false || s["prompt_cache_prewarm"] != false {
		t.Fatal("example must opt in to the handshake only")
	}
	for _, interactive := range []bool{false, true} {
		dir := t.TempDir()
		want, err := config.New(dir, interactive, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		got, err := config.New(dir, interactive, s, nil)
		if err != nil {
			t.Fatal(err)
		}
		// The example spells out defaults otherwise represented by nil maps
		// and policies. Compare their effects before normalizing the structs.
		budgets := func(c config.Config) [4]any {
			on, threshold, reserve, keep := c.Budgets()
			return [4]any{on, threshold, reserve, keep}
		}
		if budgets(got) != budgets(want) || len(got.Compaction.Get("model_overrides")) != 0 {
			t.Fatal("compaction defaults changed")
		}
		gotEnv, wantEnv := shell.Env(got.Shell, ""), shell.Env(want.Shell, "")
		slices.Sort(gotEnv)
		slices.Sort(wantEnv)
		if !slices.Equal(gotEnv, wantEnv) {
			t.Fatal("shell defaults changed")
		}
		if len(got.Extra) != 0 || len(got.ModelOptions) != 0 {
			t.Fatal("example overrides requests or models")
		}
		got.Compaction, got.Shell, got.Extra, got.ModelOptions = nil, nil, nil, nil
		got.Defaults["request_extra"] = want.Defaults["request_extra"]
		if !reflect.DeepEqual(got, want) {
			t.Errorf("interactive=%v: example resolves to %+v, want %+v", interactive, got, want)
		}
	}
}
