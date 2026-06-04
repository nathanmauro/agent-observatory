package db

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/nathanmauro/agent-observatory/internal/models"
)

func edge(parent, child string) models.LineageEdge {
	return models.LineageEdge{ParentSessionID: parent, ChildSessionID: child, Relation: "spawn", TraceID: "t1"}
}

func mustAddEdge(t *testing.T, d *DB, ctx context.Context, parent, child string) {
	t.Helper()
	if err := d.AddLineageEdge(ctx, edge(parent, child)); err != nil {
		t.Fatalf("AddLineageEdge %s->%s: %v", parent, child, err)
	}
}

func wantDistance(t *testing.T, d *DB, ctx context.Context, a, b string, dist int, related bool) {
	t.Helper()
	res, err := d.ThreadDistance(ctx, a, b)
	if err != nil {
		t.Fatalf("ThreadDistance(%s,%s): %v", a, b, err)
	}
	if res.Related != related {
		t.Fatalf("ThreadDistance(%s,%s).Related = %v, want %v", a, b, res.Related, related)
	}
	if related && res.Distance != dist {
		t.Fatalf("ThreadDistance(%s,%s).Distance = %d, want %d", a, b, res.Distance, dist)
	}
}

// Tree: R -> A -> B -> C, plus R -> D (sibling subtree). Verifies closure depths,
// ancestor/descendant listings, and that thread-distance equals the tree LCA formula.
func TestClosureTreeDistances(t *testing.T) {
	d := testDB(t)
	ctx := context.Background()

	mustAddEdge(t, d, ctx, "R", "A")
	mustAddEdge(t, d, ctx, "A", "B")
	mustAddEdge(t, d, ctx, "B", "C")
	mustAddEdge(t, d, ctx, "R", "D")

	wantDistance(t, d, ctx, "A", "A", 0, true)
	wantDistance(t, d, ctx, "R", "C", 3, true) // R is ancestor of C, depth 3
	wantDistance(t, d, ctx, "A", "C", 2, true) // A is ancestor of C, depth 2
	wantDistance(t, d, ctx, "C", "D", 4, true) // via R: depth(R,C)=3 + depth(R,D)=1
	wantDistance(t, d, ctx, "B", "D", 3, true) // via R: depth(R,B)=2 + depth(R,D)=1

	anc, err := d.Ancestors(ctx, "C")
	if err != nil {
		t.Fatal(err)
	}
	gotAnc := map[string]int{}
	for _, a := range anc {
		gotAnc[a.SessionB] = a.Distance
	}
	for id, depth := range map[string]int{"B": 1, "A": 2, "R": 3} {
		if gotAnc[id] != depth {
			t.Errorf("Ancestors(C)[%s] = %d, want %d (got %+v)", id, gotAnc[id], depth, gotAnc)
		}
	}

	desc, err := d.Descendants(ctx, "R")
	if err != nil {
		t.Fatal(err)
	}
	if len(desc) != 4 { // A, B, C, D
		t.Errorf("Descendants(R) = %d, want 4 (%+v)", len(desc), desc)
	}
}

// Edges added out of order must still converge to correct shortest depths, because the
// cross-product ranges over the child's existing descendants.
func TestClosureOutOfOrderConverges(t *testing.T) {
	d := testDB(t)
	ctx := context.Background()

	mustAddEdge(t, d, ctx, "B", "C") // grandchild edge first
	mustAddEdge(t, d, ctx, "A", "B") // then the middle
	mustAddEdge(t, d, ctx, "R", "A") // then the root

	wantDistance(t, d, ctx, "R", "C", 3, true)
	wantDistance(t, d, ctx, "A", "C", 2, true)
}

func TestClosureRejectsSelfEdgeAndCycles(t *testing.T) {
	d := testDB(t)
	ctx := context.Background()

	if err := d.AddLineageEdge(ctx, edge("A", "A")); !errors.Is(err, ErrSelfEdge) {
		t.Errorf("self-edge: got %v, want ErrSelfEdge", err)
	}

	mustAddEdge(t, d, ctx, "R", "A")
	mustAddEdge(t, d, ctx, "A", "B")
	// B -> R would close a cycle (R is already an ancestor of B).
	if err := d.AddLineageEdge(ctx, edge("B", "R")); !errors.Is(err, ErrCycle) {
		t.Errorf("cycle: got %v, want ErrCycle", err)
	}
	// Direct child -> parent back-edge.
	if err := d.AddLineageEdge(ctx, edge("A", "R")); !errors.Is(err, ErrCycle) {
		t.Errorf("back-edge: got %v, want ErrCycle", err)
	}
}

func TestClosureIdempotentReAdd(t *testing.T) {
	d := testDB(t)
	ctx := context.Background()

	mustAddEdge(t, d, ctx, "R", "A")
	mustAddEdge(t, d, ctx, "A", "B")
	mustAddEdge(t, d, ctx, "R", "A") // re-add
	mustAddEdge(t, d, ctx, "A", "B") // re-add

	var closureRows, lineageRows int
	d.sql.QueryRow("SELECT COUNT(*) FROM session_closure").Scan(&closureRows)
	d.sql.QueryRow("SELECT COUNT(*) FROM session_lineage").Scan(&lineageRows)
	// reflexive R,A,B + R-A, R-B, A-B = 6 closure rows; 2 lineage edges.
	if closureRows != 6 {
		t.Errorf("closure rows = %d, want 6", closureRows)
	}
	if lineageRows != 2 {
		t.Errorf("lineage rows = %d, want 2", lineageRows)
	}
	wantDistance(t, d, ctx, "R", "B", 2, true)
}

// The partial-unique index keeps the deterministic graph a forest: a second different
// primary parent for a child is rejected (surfaced, not swallowed).
func TestClosurePrimaryChildConflict(t *testing.T) {
	d := testDB(t)
	ctx := context.Background()

	mustAddEdge(t, d, ctx, "P1", "C")
	err := d.AddLineageEdge(ctx, edge("P2", "C"))
	if !errors.Is(err, ErrConflictingParent) {
		t.Errorf("second primary parent: got %v, want ErrConflictingParent", err)
	}
	// The conflicting edge must not have built closure for P2->C.
	wantDistance(t, d, ctx, "P2", "C", 0, false)
}

// Heuristic edges are recorded in session_lineage but must NOT enter the closure, so they
// never shorten or fabricate a thread distance.
func TestHeuristicEdgesDoNotBuildClosure(t *testing.T) {
	d := testDB(t)
	ctx := context.Background()

	h := models.LineageEdge{
		ParentSessionID: "H1", ChildSessionID: "H2",
		Relation: "handoff", Source: "heuristic", Confidence: 0.6, EvidenceJSON: `{"k":"v"}`,
	}
	if err := d.AddLineageEdge(ctx, h); err != nil {
		t.Fatal(err)
	}

	wantDistance(t, d, ctx, "H1", "H2", 0, false) // not related: no closure rows

	var closureRows int
	d.sql.QueryRow("SELECT COUNT(*) FROM session_closure").Scan(&closureRows)
	if closureRows != 0 {
		t.Errorf("heuristic edge created %d closure rows, want 0", closureRows)
	}

	edges, err := d.LineageEdges(ctx, "H1")
	if err != nil {
		t.Fatal(err)
	}
	if len(edges) != 1 || edges[0].Source != "heuristic" {
		t.Errorf("LineageEdges(H1) = %+v, want one heuristic edge", edges)
	}

	// A heuristic edge to a child does not block a later deterministic primary parent,
	// and the two coexist.
	mustAddEdge(t, d, ctx, "P", "H2")
	wantDistance(t, d, ctx, "P", "H2", 1, true)
}

func TestDeriveHeuristicLineage(t *testing.T) {
	d := testDB(t)
	ctx := context.Background()

	base := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	d.UpsertAgent(ctx, models.Agent{ID: "claude", Type: "claude", Name: "Claude", CreatedAt: base, UpdatedAt: base})
	d.UpsertAgent(ctx, models.Agent{ID: "codex", Type: "codex", Name: "Codex", CreatedAt: base, UpdatedAt: base})

	// Parent Claude session active 10:00-10:05; child Codex session in the same project
	// starts at 10:02 (nested) -> a handoff candidate.
	d.UpsertSession(ctx, models.Session{
		ID: "claude-sess", AgentID: "claude", ExternalID: "c1", SourcePath: "/a",
		ProjectPath: "/proj/x", StartedAt: base, UpdatedAt: base.Add(5 * time.Minute),
	})
	d.UpsertSession(ctx, models.Session{
		ID: "codex-sess", AgentID: "codex", ExternalID: "x1", SourcePath: "/b",
		ProjectPath: "/proj/x", StartedAt: base.Add(2 * time.Minute), UpdatedAt: base.Add(8 * time.Minute),
	})
	// Unrelated session in a different project — must not be linked.
	d.UpsertSession(ctx, models.Session{
		ID: "codex-other", AgentID: "codex", ExternalID: "x2", SourcePath: "/c",
		ProjectPath: "/proj/y", StartedAt: base.Add(2 * time.Minute), UpdatedAt: base.Add(3 * time.Minute),
	})

	n, err := d.DeriveHeuristicLineage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("derived %d candidates, want 1", n)
	}

	edges, err := d.LineageEdges(ctx, "codex-sess")
	if err != nil {
		t.Fatal(err)
	}
	if len(edges) != 1 {
		t.Fatalf("LineageEdges(codex-sess) = %d, want 1", len(edges))
	}
	e := edges[0]
	if e.ParentSessionID != "claude-sess" || e.ChildSessionID != "codex-sess" {
		t.Errorf("edge direction = %s->%s, want claude-sess->codex-sess", e.ParentSessionID, e.ChildSessionID)
	}
	if e.Source != "heuristic" || e.Relation != "handoff" {
		t.Errorf("edge = %s/%s, want heuristic/handoff", e.Source, e.Relation)
	}
	if e.Confidence <= 0 || e.Confidence >= 1 {
		t.Errorf("confidence = %v, want in (0,1)", e.Confidence)
	}
	if e.TraceID != "" {
		t.Errorf("heuristic edge must not share a trace_id, got %q", e.TraceID)
	}

	// Heuristic candidate must not populate the closure.
	wantDistance(t, d, ctx, "claude-sess", "codex-sess", 0, false)

	// Idempotent re-run.
	n2, err := d.DeriveHeuristicLineage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n2 != 1 {
		t.Errorf("re-run derived %d, want 1 (idempotent)", n2)
	}
}

// Out-of-order deterministic edges must leave sessions.depth (the denormalized hint)
// correct for the whole subtree, not just the directly-attached child.
func TestClosureDenormalizedDepthSubtree(t *testing.T) {
	d := testDB(t)
	ctx := context.Background()

	now := time.Now().UTC().Truncate(time.Second)
	d.UpsertAgent(ctx, models.Agent{ID: "a1", Type: "claude", Name: "Claude", CreatedAt: now, UpdatedAt: now})
	for _, id := range []string{"R", "A", "B", "C"} {
		d.UpsertSession(ctx, models.Session{ID: id, AgentID: "a1", ExternalID: id, SourcePath: "/" + id, StartedAt: now, UpdatedAt: now})
	}

	// Bottom-up arrival: each ancestor is prepended above an already-populated subtree.
	mustAddEdge(t, d, ctx, "B", "C")
	mustAddEdge(t, d, ctx, "A", "B")
	mustAddEdge(t, d, ctx, "R", "A")

	for id, want := range map[string]int{"R": 0, "A": 1, "B": 2, "C": 3} {
		s, err := d.GetSession(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if s.Depth != want {
			t.Errorf("sessions.depth[%s] = %d, want %d (closure longest path)", id, s.Depth, want)
		}
	}
	// The direct-parent hint is set on the child only.
	c, _ := d.GetSession(ctx, "C")
	if c.ParentSessionID != "B" {
		t.Errorf("C.ParentSessionID = %q, want B", c.ParentSessionID)
	}
}

// A second deterministic edge for the same child with a different relation is a conflict,
// surfaced as ErrConflictingParent rather than an opaque UNIQUE constraint failure.
func TestClosureRelationConflict(t *testing.T) {
	d := testDB(t)
	ctx := context.Background()

	if err := d.AddLineageEdge(ctx, models.LineageEdge{ParentSessionID: "P", ChildSessionID: "C", Relation: "subagent"}); err != nil {
		t.Fatal(err)
	}
	err := d.AddLineageEdge(ctx, models.LineageEdge{ParentSessionID: "P", ChildSessionID: "C", Relation: "resume"})
	if !errors.Is(err, ErrConflictingParent) {
		t.Errorf("same parent / different relation: got %v, want ErrConflictingParent", err)
	}
	// Re-asserting the identical edge stays idempotent (no error).
	if err := d.AddLineageEdge(ctx, models.LineageEdge{ParentSessionID: "P", ChildSessionID: "C", Relation: "subagent"}); err != nil {
		t.Errorf("idempotent re-add errored: %v", err)
	}
}

func TestSpawnProximity(t *testing.T) {
	d := testDB(t)
	ctx := context.Background()

	base := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	d.UpsertAgent(ctx, models.Agent{ID: "claude", Type: "claude", Name: "Claude", CreatedAt: base, UpdatedAt: base})
	d.UpsertSession(ctx, models.Session{ID: "P", AgentID: "claude", ExternalID: "p", SourcePath: "/p", StartedAt: base, UpdatedAt: base})
	d.UpsertSession(ctx, models.Session{ID: "C", AgentID: "claude", ExternalID: "c", SourcePath: "/c", StartedAt: base.Add(time.Minute), UpdatedAt: base.Add(time.Minute)})
	d.UpsertSession(ctx, models.Session{ID: "Z", AgentID: "claude", ExternalID: "z", SourcePath: "/z", StartedAt: base.Add(48 * time.Hour), UpdatedAt: base.Add(48 * time.Hour)})

	mustAddEdge(t, d, ctx, "P", "C")

	near, err := d.SpawnProximity(ctx, "P", "C")
	if err != nil {
		t.Fatal(err)
	}
	far, err := d.SpawnProximity(ctx, "P", "Z")
	if err != nil {
		t.Fatal(err)
	}
	if !(near > far) {
		t.Errorf("expected related+near (%.3f) > unrelated+far (%.3f)", near, far)
	}
	if near <= 0 || near > 1 || far <= 0 || far > 1 {
		t.Errorf("proximity scores out of (0,1]: near=%.3f far=%.3f", near, far)
	}
}
