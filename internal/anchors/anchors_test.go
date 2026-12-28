package anchors

import (
	"slices"
	"strings"
	"testing"
)

func TestParagraphProtocol(t *testing.T) {
	body := "Intro [#] inline\n[#] continuation\n\n> [#] quote\n\n- [#] list\n\n    [#] code\n\n~~~text\n[#] literal\n~~~\n\n[#] header | b\n---|---\n[#] row | c\n\n[#1](url)\n\n[#]  \n\n[#0] invalid\n\n[#] **café**\n\n[#ZZZ] new"
	var v Versions
	got, ids, refs := v.Assign(body)
	want := strings.Replace(strings.Replace(body, "[#] **café**", "[#A00/v1] **café**", 1), "[#ZZZ] new", "[#A01/v1] new", 1)
	if got != want || !slices.Equal(ids, []int{1, 2}) || !slices.Equal(refs, []string{"A00/v1", "A01/v1"}) {
		t.Fatalf("%q %v %v", got, ids, refs)
	}
	got, _, _ = v.Assign("[#A01] revised\n\n[#A00/v99] again\n\n[#] new")
	if got != "[#A01/v2] revised\n\n[#A00/v2] again\n\n[#A02/v1] new" {
		t.Fatal(got)
	}
}

func TestLabels(t *testing.T) {
	for id, want := range map[int]string{1: "A00", 100: "A99", 101: "B00", 2600: "Z99", 2601: "A0A", 2860: "A9Z", 2861: "AA0", 3796: "AZZ", 3797: "B0A", 33696: "ZZZ", 33697: ""} {
		if got := label(id); got != want {
			t.Errorf("%d: %s, want %s", id, got, want)
		}
	}
}

func TestExhaustion(t *testing.T) {
	v := make(Versions, capacity)
	got, ids, _ := v.Assign("[#] New\n\n[#A00] Existing")
	if got != "New\n\n[#A00/v1] Existing" || !slices.Equal(ids, []int{1}) {
		t.Fatal(got, ids)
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
		_, ids, _ := v.Assign("[#" + ref + "/v2] Again")
		if len(ids) != 1 || ids[0] != markerID(ref) {
			t.Fatal(ref, ids)
		}
	}
}
