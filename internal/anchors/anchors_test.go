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
