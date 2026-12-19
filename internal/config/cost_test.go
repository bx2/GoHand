package config

import (
	"testing"

	"gohand/internal/obj"
)

func TestDefaultSessionCostCap(t *testing.T) {
	c, err := New(t.TempDir(), false, obj.Object{"max_cost_usd": 1.25}, nil)
	if err != nil || c.MaxCost == nil || *c.MaxCost != 1.25 {
		t.Fatal("ignored configured session cap", c.MaxCost, err)
	}
}

func TestSyncedCacheReadPrice(t *testing.T) {
	for _, tc := range []struct {
		name string
		read any
		want float64
	}{
		{"omitted", nil, 10}, {"free", 0.0, 0}, {"discounted", 2.0, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cost := obj.Object{"input": 10.0, "output": 50.0}
			if tc.read != nil {
				cost["cache_read"] = tc.read
			}
			parsed := parseCatalog(obj.Object{"demo": obj.Object{"models": obj.Object{"test": obj.Object{"cost": cost}}}})
			c := Config{Pricing: parsed.Models["test"].Get("pricing")}
			if got, known := c.Cost(1_000_000, 1_000_000, 0, 0); !known || got != tc.want {
				t.Fatalf("cost=%g known=%v, want %g", got, known, tc.want)
			}
		})
	}
}
