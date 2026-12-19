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
