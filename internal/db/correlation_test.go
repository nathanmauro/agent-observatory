package db

import (
	"context"
	"testing"
	"time"

	"github.com/nathanmauro/agent-observatory/internal/models"
)

// Round-trips a fully-populated event through the new correlation columns. The existing
// db_test inserts events with EMPTY new fields, so a column-order mismatch in the INSERT
// or the GetSessionEvents scan would pass there but be caught here.
func TestEventCorrelationRoundTrip(t *testing.T) {
	d := testDB(t)
	ctx := context.Background()

	now := time.Now().UTC().Truncate(time.Second)
	d.UpsertAgent(ctx, models.Agent{ID: "a1", Type: "claude", Name: "Claude", CreatedAt: now, UpdatedAt: now})
	d.UpsertSession(ctx, models.Session{
		ID: "s1", AgentID: "a1", ExternalID: "e1", SourcePath: "/x",
		StartedAt: now, UpdatedAt: now,
		TraceID: "claude:e1", RootSpanID: "claude:e1:u1", ConversationID: "e1",
	})

	want := models.SessionEvent{
		ID: "ev-1", SessionID: "s1", AgentID: "a1", Sequence: 1, Timestamp: now,
		Role: "assistant", Kind: models.EventToolUse, ToolName: "Read", ContentHash: "h1",
		TraceID: "claude:e1", SpanID: "claude:e1:a1", ParentSpanID: "claude:e1:u1",
		ObservedTsUnixNano: now.UnixNano(), EventName: "gen_ai.tool.call",
	}
	if err := d.InsertEvent(ctx, want); err != nil {
		t.Fatal(err)
	}

	resp, err := d.GetSessionEvents(ctx, "s1", 10, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Data) != 1 {
		t.Fatalf("got %d events, want 1", len(resp.Data))
	}
	got := resp.Data[0]
	if got.TraceID != want.TraceID {
		t.Errorf("TraceID = %q, want %q", got.TraceID, want.TraceID)
	}
	if got.SpanID != want.SpanID {
		t.Errorf("SpanID = %q, want %q", got.SpanID, want.SpanID)
	}
	if got.ParentSpanID != want.ParentSpanID {
		t.Errorf("ParentSpanID = %q, want %q", got.ParentSpanID, want.ParentSpanID)
	}
	if got.EventName != want.EventName {
		t.Errorf("EventName = %q, want %q", got.EventName, want.EventName)
	}
	if got.TsUnixNano != now.UnixNano() {
		t.Errorf("TsUnixNano = %d, want %d (derived from timestamp)", got.TsUnixNano, now.UnixNano())
	}
	if got.ObservedTsUnixNano != now.UnixNano() {
		t.Errorf("ObservedTsUnixNano = %d, want %d", got.ObservedTsUnixNano, now.UnixNano())
	}

	// Session correlation columns round-trip too.
	sess, err := d.GetSession(ctx, "s1")
	if err != nil {
		t.Fatal(err)
	}
	if sess.TraceID != "claude:e1" || sess.RootSpanID != "claude:e1:u1" || sess.ConversationID != "e1" {
		t.Errorf("session correlation = %+v, want trace/root/conv populated", sess)
	}
	if sess.SpawnKind != "root" {
		t.Errorf("SpawnKind = %q, want root (default)", sess.SpawnKind)
	}
}

// A zero/unknown timestamp must persist as NULL, never the time.Time{} sentinel
// (-6795364578871345152), which would poison trace-ordered queries.
func TestZeroTimestampStoresNull(t *testing.T) {
	d := testDB(t)
	ctx := context.Background()

	now := time.Now().UTC().Truncate(time.Second)
	d.UpsertAgent(ctx, models.Agent{ID: "a1", Type: "claude", Name: "Claude", CreatedAt: now, UpdatedAt: now})
	d.UpsertSession(ctx, models.Session{ID: "s1", AgentID: "a1", ExternalID: "e1", SourcePath: "/x", StartedAt: now, UpdatedAt: now})

	// System-style event with a zero timestamp (e.g. an unparseable/absent ts).
	if err := d.InsertEvent(ctx, models.SessionEvent{
		ID: "ev-z", SessionID: "s1", AgentID: "a1", Sequence: 1,
		Kind: models.EventSystem, Content: "boot", ContentHash: "hz",
	}); err != nil {
		t.Fatal(err)
	}

	var raw interface{}
	if err := d.sql.QueryRow("SELECT ts_unix_nano FROM session_events WHERE id = 'ev-z'").Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if raw != nil {
		t.Errorf("ts_unix_nano = %v, want NULL for a zero timestamp", raw)
	}

	resp, err := d.GetSessionEvents(ctx, "s1", 10, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Data) != 1 || resp.Data[0].TsUnixNano != 0 {
		t.Errorf("scanned TsUnixNano = %d, want 0 for NULL", resp.Data[0].TsUnixNano)
	}
}
