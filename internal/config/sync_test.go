package config

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"gohand/internal/files"
	"gohand/internal/obj"
)

func TestSyncAfterPlanDiscovery(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	const id = "gpt-test"
	previous := obj.Object{"plan_fetched": 1, "models": obj.Object{id: obj.Object{"context_window": 272000}, "example/model": obj.Object{"context_window": 123456}}}
	if err := files.WriteJSON(Path("models.json"), previous); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"other":{"models":{"gpt-test":{"limit":{"context":998877}},"openai/gpt-test":{"limit":{"context":123456}}}},"openrouter":{"models":{"openai/gpt-test":{"limit":{"context":900000}}}},"openai":{"models":{"gpt-test":{"limit":{"context":1050000}}}}}`)
	}))
	defer srv.Close()
	for range 2 {
		if _, err := SyncCatalog(t.Context(), srv.URL); err != nil {
			t.Fatal(err)
		}
		for auth, want := range map[string]int{"chatgpt": 272000, "api_key": 1050000} {
			c, err := New(t.TempDir(), true, obj.Object{"model": id, "auth": auth}, nil)
			if err != nil || c.Window != want {
				t.Fatal(auth, c.Window, err)
			}
		}
		router, err := New(t.TempDir(), true, obj.Object{"provider": "openrouter", "model": "openai/" + id}, nil)
		if err != nil || router.Window != 900000 {
			t.Fatal(router.Window, err)
		}
		if Window("example/model") != 123456 {
			t.Fatal("lost unrelated window")
		}
	}
}

func TestPartialPlanMigration(t *testing.T) {
	all := obj.Object{"gpt-one": obj.Object{"context_window": 123}, "gpt-two": obj.Object{"context_window": 456}, "example/model": obj.Object{"context_window": 789}}
	cache := obj.Object{"models": all, "plan_fetched": 1}
	PlanWindows(cache)["gpt-one"] = 987
	if PlanWindows(cache).Int("gpt-two") != 456 || all.Get("gpt-two")["context_window"] != nil || all.Get("example/model").Int("context_window") != 789 {
		t.Fatal(cache)
	}
}
