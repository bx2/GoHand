package anchors

import "testing"

func TestTopicReference(t *testing.T) {
	for _, input := range []string{"[A44/v1]", "A44/v1", "[a44/v1]", "gohand://topic/a44/v1"} {
		r, ok := ParseReference(input)
		if !ok || r.ID != 45 || r.Revision != 1 || r.String() != "A44/v1" || r.URI() != "gohand://topic/A44/v1" {
			t.Errorf("%q: %+v %v", input, r, ok)
		}
	}
	for id := 1; id <= capacity; id++ {
		for _, version := range []int{0, 12} {
			ref := Reference{id, version}
			for _, s := range []string{ref.URI(), "@" + ref.String(), "[" + ref.String() + "]"} {
				if got, ok := ParseReference(s); !ok || got != ref {
					t.Fatalf("%q did not round-trip", s)
				}
			}
		}
	}
}

func TestInvalidReferences(t *testing.T) {
	for _, s := range []string{"[a44v1]", "A44v1", "#45v1", "[#45v1]", "[#A44/v1]", "", "[A44", "A44]", "[A44/v0]", "[A44/v01]", "[A44/v99999999999999999999999]", "#33697", "#0", "[123]", "[A44/]", "gohand://topic/A44v1", "gohand://topic/A44/v1?x", "gohand://topic/../A44", "gohand://topic/A44%2fv1", "gohand://other/A44", "[A44](url)", "[Image #1]"} {
		if _, ok := ParseReference(s); ok {
			t.Errorf("accepted %q", s)
		}
	}
}

func TestSlashMarkerAdvancesRevision(t *testing.T) {
	v := Versions{2}
	got, _, _ := v.Assign("[#A00/v1] Updated")
	if got != "[#A00/v3] Updated" {
		t.Fatal(got)
	}
}
