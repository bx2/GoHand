package anchors

import (
	"slices"
	"strings"
	"testing"
)

func TestParagraphProtocol(t *testing.T) {
	body := "Intro [#] inline\n[#] continuation\n\n> [#] quote\n\n- [#] list\n\n    [#] code\n\n~~~text\n[#] literal\n~~~\n\n[#] header | b\n---|---\n[#] row | c\n\n[#1](url)\n\n[#]  \n\n[#0] invalid\n\n[#] **café**\n\n[#999] new"
	var v Versions
	got, ids, refs := v.Assign(body)
	want := strings.Replace(strings.Replace(body, "[#] **café**", "[#1v1] **café**", 1), "[#999] new", "[#2v1] new", 1)
	if got != want || !slices.Equal(ids, []int{1, 2}) || !slices.Equal(refs, []string{"#1v1", "#2v1"}) {
		t.Fatalf("%q %v %v", got, ids, refs)
	}
	got, _, _ = v.Assign("[#2] revised\n\n[#1v99] again\n\n[#] new")
	if got != "[#2v2] revised\n\n[#1v2] again\n\n[#3v1] new" {
		t.Fatal(got)
	}
}

func TestDisplay(t *testing.T) {
	for ref, want := range map[string]string{"#1v1": "A00/v1", "#40v12": "A39/v12", "#100": "A99", "#101": "B00", "#2600": "Z99", "#2601": "A0A", "#2860": "A9Z", "#2861": "AA0", "#3796": "AZZ", "#3797": "B0A", "#33696": "ZZZ", "#33697": ""} {
		if got := Display(ref); got != want {
			t.Errorf("%s: %s, want %s", ref, got, want)
		}
	}
}

func TestLabelSpace(t *testing.T) {
	v := make(Versions, capacity)
	for id := 1; id <= 33696; id++ {
		s := label(id)
		if len(s) != 3 || s[0] < 'A' || s[0] > 'Z' || strings.ToUpper(s) != s || markerID(strings.ToLower(s)) != id {
			t.Fatalf("%d: %q", id, s)
		}
	}
	for _, ref := range []string{"a00", "Z99", "a0a", "vVv", "ZZZ"} {
		_, ids, _ := v.Assign("[#" + ref + "v2] Again")
		if len(ids) != 1 || ids[0] != markerID(ref) {
			t.Fatal(ref, ids)
		}
	}
}
