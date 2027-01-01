// Modified by GoHand from mermaidtext a6b0c76; see THIRD_PARTY_NOTICES.md.
// ABOUTME: Tests for grouped (subgraph) rendering: titled frames, nesting,
// ABOUTME: frame proxies, edge scoping, empty-group dropping, and flips.
// Derived from crates/codegen/xai-grok-markdown/src/mermaid.rs in
// https://github.com/xai-org/grok-build at commit
// b189869b7755d2b482969acf6c92da3ecfeffd36 (Apache-2.0). See THIRD_PARTY_NOTICES.md.

package mermaid

import (
	"fmt"
	"strings"
	"testing"
	"unicode"
)

// Ports subgraph_renders_titled_frame (mermaid.rs:4617).
func TestSubgraphRendersTitledFrame(t *testing.T) {
	out := renderAt(t,
		"graph TD\n S[Start] --> one\n subgraph one [Group One]\n A --> B\n end\n one --> E[End]", 120).PlainLines
	joined := strings.Join(out, "\n")
	if !strings.Contains(joined, " Group One ") {
		t.Fatalf("%s", joined)
	}
	title := lineContaining(t, out, "Group One")
	a := lineContaining(t, out, "│ A │")
	b := lineContaining(t, out, "│ B │")
	frameClose := -1
	for i, l := range out {
		if strings.HasPrefix(strings.TrimLeftFunc(l, unicode.IsSpace), "└") {
			frameClose = i
		}
	}
	if frameClose < 0 {
		t.Fatalf("no square frame close:\n%s", joined)
	}
	if !(title < a && a < b && b <= frameClose) {
		t.Errorf("title %d < A %d < B %d <= close %d:\n%s", title, a, b, frameClose, joined)
	}
	if !strings.Contains(joined, "Start") || !strings.Contains(joined, "End") {
		t.Errorf("%s", joined)
	}
	if got := countRune(joined, '▼'); got != 3 {
		t.Errorf("arrowheads = %d, want 3:\n%s", got, joined)
	}
}

// Ports subgraph_edge_between_groups (mermaid.rs:4636).
func TestSubgraphEdgeBetweenGroups(t *testing.T) {
	out := renderAt(t,
		"graph TD\n subgraph api [API]\n A1 --> A2\n end\n subgraph db [Storage]\n B1\n end\n api --> db", 120).PlainLines
	joined := strings.Join(out, "\n")
	if !strings.Contains(joined, " API ") || !strings.Contains(joined, " Storage ") {
		t.Fatalf("%s", joined)
	}
	if lineContaining(t, out, "API") >= lineContaining(t, out, "Storage") {
		t.Errorf("API frame ranks above Storage:\n%s", joined)
	}
}

// Ports subgraph_nested_frames (mermaid.rs:4649).
func TestSubgraphNestedFrames(t *testing.T) {
	out := renderAt(t,
		"graph TD\n subgraph outer [Outer]\n subgraph inner [Inner]\n X --> Y\n end\n W --> X\n end\n S --> outer", 120).PlainLines
	joined := strings.Join(out, "\n")
	if !strings.Contains(joined, " Outer ") || !strings.Contains(joined, " Inner ") {
		t.Fatalf("%s", joined)
	}
	if lineContaining(t, out, "Outer") >= lineContaining(t, out, "Inner") {
		t.Errorf("%s", joined)
	}
}

// Ports subgraph_cross_member_edge_attaches_to_frame (mermaid.rs:4662).
func TestSubgraphCrossMemberEdgeAttachesToFrame(t *testing.T) {
	out := renderAt(t, "graph LR\n S --> A\n subgraph g [Workers]\n A --> B\n end\n B --> T", 120).PlainLines
	joined := strings.Join(out, "\n")
	if !strings.Contains(joined, " Workers ") {
		t.Fatalf("%s", joined)
	}
	if !strings.ContainsRune(joined, 'S') || !strings.ContainsRune(joined, 'T') {
		t.Errorf("%s", joined)
	}
	if got := countRune(joined, '▶'); got != 3 {
		t.Errorf("arrowheads = %d, want 3:\n%s", got, joined)
	}
	row := out[lineContaining(t, out, "│ A ├")]
	if indexIn(t, row, "S") >= indexIn(t, row, "A") {
		t.Errorf("A stays outside the group (first definition wins):\n%s", joined)
	}
}

// Ports subgraph_id_referenced_before_declaration (mermaid.rs:4675).
func TestSubgraphIDReferencedBeforeDeclaration(t *testing.T) {
	src := "graph TD\n X --> two\n subgraph two\n C --> D\n end"
	g := mustParseGraph(t, src)
	if len(g.groups) != 1 {
		t.Errorf("groups = %d, want 1", len(g.groups))
	}
	out := plain(t, src)
	if !strings.Contains(out, " two ") {
		t.Errorf("frame titled by id:\n%s", out)
	}
	if !strings.Contains(out, "│ C │") {
		t.Errorf("%s", out)
	}
}

// Ports subgraph_quoted_and_plain_titles (mermaid.rs:4684).
func TestSubgraphQuotedAndPlainTitles(t *testing.T) {
	out := plain(t, "graph TD\n subgraph \"My Stuff\"\n A\n end\n S --> A")
	if !strings.Contains(out, " My Stuff ") {
		t.Errorf("%s", out)
	}
	out2 := plain(t, "graph TD\n subgraph batch jobs\n B\n end\n S --> B")
	if !strings.Contains(out2, " batch jobs ") {
		t.Errorf("%s", out2)
	}
	out3 := plain(t, "graph TD\n subgraph \"a &lt;b&gt;\"\n C\n end\n S --> C")
	if !strings.Contains(out3, "a <b>") || strings.Contains(out3, "&lt;") {
		t.Errorf("%s", out3)
	}
}

// Ports subgraph_empty_is_dropped (mermaid.rs:4694).
func TestSubgraphEmptyIsDropped(t *testing.T) {
	out := plain(t, "graph TD\n subgraph ghost\n end\n A --> B")
	if strings.Contains(out, "ghost") {
		t.Errorf("%s", out)
	}
	if !strings.ContainsRune(out, '▼') {
		t.Errorf("%s", out)
	}
}

// Ports subgraph_bt_flips_frame_and_contents (mermaid.rs:4701).
func TestSubgraphBTFlipsFrameAndContents(t *testing.T) {
	out := renderAt(t, "flowchart BT\n S --> one\n subgraph one [Up]\n A --> B\n end", 120).PlainLines
	joined := strings.Join(out, "\n")
	if !strings.Contains(joined, " Up ") {
		t.Fatalf("%s", joined)
	}
	if lineContaining(t, out, "│ B │") >= lineContaining(t, out, "│ A │") {
		t.Errorf("contents flip with BT:\n%s", joined)
	}
	if lineContaining(t, out, " Up ") >= lineContaining(t, out, "S") {
		t.Errorf("frame above source in BT:\n%s", joined)
	}
	if !strings.ContainsRune(joined, '▲') {
		t.Errorf("%s", joined)
	}
}

// Ports subgraph_depth_over_cap_falls_back (mermaid.rs:4712).
func TestSubgraphDepthOverCapFallsBack(t *testing.T) {
	var b strings.Builder
	b.WriteString("graph TD\n")
	for i := 0; i < 8; i++ {
		fmt.Fprintf(&b, " subgraph g%d\n", i)
	}
	b.WriteString(" A --> B\n")
	for i := 0; i < 8; i++ {
		b.WriteString(" end\n")
	}
	out := plain(t, b.String())
	if out != "" {
		t.Errorf("%s", out)
	}
}

// Go-specific: an RL grouped diagram flips horizontally with frame titles
// still reading left-to-right (mermaid.rs:2018 -> flip_horizontal).
func TestSubgraphRLFlipsHorizontally(t *testing.T) {
	out := renderAt(t, "flowchart RL\n S --> one\n subgraph one [Up]\n A --> B\n end", 120).PlainLines
	joined := strings.Join(out, "\n")
	if !strings.Contains(joined, " Up ") {
		t.Fatalf("titles stay readable after the flip:\n%s", joined)
	}
	row := out[lineContaining(t, out, " S ")]
	if indexIn(t, row, " A ") >= indexIn(t, row, " S ") {
		t.Errorf("frame contents sit left of the edge source in RL:\n%s", joined)
	}
	if !strings.ContainsRune(joined, '◄') {
		t.Errorf("%s", joined)
	}
}

// Go-specific: a group referenced only by edges (no direct nodes, no kept
// children) is kept as a frame proxy (mermaid.rs:2007 referenced[] path is
// unreachable without membership, so this pins the keep sweep order).
func TestSubgraphKeepSweepChildrenBeforeParents(t *testing.T) {
	// inner has the only node; outer is kept solely because its kept child
	// exists — the reverse-index sweep must see inner before outer.
	out := plain(t, "graph TD\n subgraph outer [O]\n subgraph inner [I]\n X\n end\n end\n S --> X")
	if !strings.Contains(out, " O ") || !strings.Contains(out, " I ") {
		t.Errorf("nested empty-parent frames survive:\n%s", out)
	}
}

func TestGroupedMemberConnections(t *testing.T) {
	const source = `flowchart LR
    subgraph cli["internal/cli"]
        SL["slash.go<br/>modelPicker, modelWallets"]
        CHK["check.go<br/>check command"]
        AG["agent.go<br/>Agent.Start"]
        INT["interactive.go<br/>ApplyCatalog on idle"]
    end

    subgraph modelpkg["internal/model"]
        MODELS["catalog.go<br/>Models, live GET base/models"]
        PLAN["catalog.go<br/>DiscoverPlanModels, plan accounts, 24h gate"]
    end

    subgraph configpkg["internal/config"]
        SYNC["sync.go<br/>SyncCatalog"]
        NAMES["catalog.go<br/>ModelNames, bundled fallback"]
        CACHED["catalog.go<br/>Cached, RefreshWindow"]
    end

    OA["api.openai.com"]
    OR["openrouter.ai"]
    CU["custom endpoint"]
    CAT["public catalog URL"]

    SL --> MODELS
    MODELS --> OA
    MODELS --> OR
    MODELS --> CU
    MODELS -->|"IDs only, nothing saved"| SL

    AG --> PLAN
    PLAN --> MODELS
    PLAN -. "ready signal" .-> INT
    INT --> CACHED

    CHK --> SYNC
    SYNC --> CAT
    SYNC -->|"merge"| MJ[("models.json")]

    CACHED --> MJ
    NAMES --> MJ
    NAMES -. "fallback IDs" .-> SL
`
	art, ok := Render(source, Options{MaxWidth: 80, TryAlternate: true})
	if !ok {
		t.Fatalf("fallback %v width %d", art.FallbackReason, art.RequiredWidth)
	}
	s := strings.Join(art.PlainLines, "\n")
	for _, want := range []string{"internal/cli", "internal/model", "internal/config", "──▶ MJ  merge", "╌╌▶ INT  ready signal", "╌╌▶ SL  fallback IDs", "──▶ SL  IDs only, nothing saved", "MJ: models.json"} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Count(s, "▶") != 15 || strings.Count(s, "──▶ MJ") != 3 {
		t.Error("lost member edges")
	}
	for _, width := range []int{art.canvasWidth - 1, art.canvasWidth} {
		a, ok := Render(source, Options{MaxWidth: width, TryAlternate: true})
		if ok != (width == art.canvasWidth) || !ok && a.RequiredWidth != art.canvasWidth {
			t.Fatalf("width %d: ok %v, required %d", width, ok, a.RequiredWidth)
		}
	}
	multiline := strings.Replace(source, "catalog.go<br/>DiscoverPlanModels", `catalog.go\nDiscoverPlanModels`, 1)
	multi, ok := Render(multiline, Options{MaxWidth: art.canvasWidth - 1, TryAlternate: true})
	if !ok || len(multi.PlainLines) != len(art.PlainLines)+1 || !strings.Contains(strings.Join(multi.PlainLines, "\n"), "│   DiscoverPlanModels, plan accounts, 24h gate") {
		t.Errorf("member line break lost: %v", multi.PlainLines)
	}
	marked := strings.ReplaceAll(source, "MJ", "MJ\u05b0")
	if _, ok := Render(marked, Options{}); !ok {
		t.Error("expected member layout without mark rejection")
	}
	if a, ok := Render(marked, Options{RejectCombiningMarks: true}); ok || a.FallbackReason != FallbackUnsupported {
		t.Error("displayed a combining mark in a member ID")
	}
}
