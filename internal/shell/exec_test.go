package shell

import (
	"fmt"
	"gohand/internal/obj"
	"os"
	"strings"
	"testing"
)

func TestReadOutputLimits(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "command")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	head := strings.Repeat("α", 1000000)
	tail := strings.Repeat("b", 1999996) + "🪲"
	if _, err = f.WriteString(head + "omit" + tail); err != nil {
		t.Fatal(err)
	}
	out, err := readOutput(f)
	if err != nil {
		t.Fatal(err)
	}
	if out != head+fmt.Sprintf("\n…[4 bytes omitted here; full output: %s]…\n", f.Name())+tail {
		t.Fatal("wrong head/tail")
	}
	for n, want := range []string{"…🪲", "α…🪲", "α…b🪲", "αα…b🪲"} {
		if got := obj.Truncate(out, n+1, "…"); got != want {
			t.Error(n, got)
		}
	}
}
