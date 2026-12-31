package credentiallineage

import "testing"

func TestResolveActiveTerminalHeadWithoutObservation(t *testing.T) {
	ab := historyEdge("grok", "A", "A.json", "B", "B.json", "member:one", 20, 30)
	bc := historyEdge("xai", "B", "B.json", "C", "C.json", "member:one", 31, 40)
	g := BuildActiveLineageGraph([]LineageLink{ab, bc})
	if _, ok := g.ResolveTerminalHead("xai", "A", "A.json", "member:one", 0); ok {
		t.Fatal("history resolution unexpectedly accepted timestamp zero")
	}
	head, ok := g.ResolveActiveTerminalHead(" X-AI ", " A ", " A.json ", "member:one")
	if !ok || head.AuthIndex != "c" || head.FileName != "C.json" || head.HopDepth != 2 || head.LineageKey != bc.LineageKey {
		t.Fatalf("runtime head = %+v, %t", head, ok)
	}
	for _, tc := range []struct {
		name  string
		edges []LineageLink
	}{
		{"wrong lane at terminal", []LineageLink{ab, historyEdge("xai", "B", "B.json", "C", "C.json", "", 31, 40)}},
		{"cycle", []LineageLink{ab, historyEdge("xai", "B", "B.json", "A", "A.json", "member:one", 31, 40)}},
		{"fork", []LineageLink{ab, bc, historyEdge("xai", "B", "B.json", "D", "D.json", "member:one", 31, 40)}},
		{"inconsistent era bounds", []LineageLink{ab, historyEdge("xai", "B", "B.json", "C", "C.json", "member:one", 1, 15)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := BuildActiveLineageGraph(tc.edges)
			if got, ok := g.ResolveActiveTerminalHead("xai", "a", "A.json", "member:one"); ok {
				t.Fatalf("ambiguous or inconsistent head = %+v", got)
			}
		})
	}
}

func TestRuntimeRebindReportStatus(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		dry                  bool
		moves, merges, skips int
		want                 string
	}{
		{"empty", false, 0, 0, 0, "no_op"},
		{"empty preview", true, 0, 0, 0, "no_op"},
		{"preview", true, 0, 0, 1, "dry_run"},
		{"moves", false, 1, 0, 0, "rebound"},
		{"merges", false, 0, 1, 0, "rebound"},
		{"partially applied", false, 0, 1, 1, "rebound_with_skips"},
		{"skipped", false, 0, 0, 1, "skipped"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := RebindRuntimeStateReport{DryRun: tc.dry, ReboundCount: tc.moves, MergedCount: tc.merges, SkippedCount: tc.skips,
				Items: make([]RuntimeRebindItem, tc.moves+tc.merges+tc.skips)}
			if got := r.Status(); got != tc.want {
				t.Fatalf("Status = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestRuntimeRebindReportUsesRecordedStatus(t *testing.T) {
	for _, status := range []string{"no_op", "failed_nonblocking"} {
		r := RebindRuntimeStateReport{Recorded: true, RecordedStatus: status, ReboundCount: 1, Items: []RuntimeRebindItem{{Outcome: RuntimeRebindOutcomeRebound}}}
		if got := r.Status(); got != status {
			t.Fatalf("Status = %q, want recorded %q", got, status)
		}
	}
}
