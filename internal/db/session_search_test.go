package db

import (
	"context"
	"testing"
	"time"

	"github.com/nathanmauro/agent-observatory/internal/models"
)

func seedSessionSearchData(t *testing.T, d *DB) {
	t.Helper()
	ctx := context.Background()
	now := time.Date(2026, 6, 5, 12, 0, 0, 0, time.UTC)

	if err := d.UpsertAgent(ctx, models.Agent{ID: "codex-agent", Type: "codex", Name: "Codex CLI", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := d.UpsertAgent(ctx, models.Agent{ID: "claude-agent", Type: "claude", Name: "Claude Code", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}

	if err := d.UpsertSession(ctx, models.Session{
		ID: "sess-codex", AgentID: "codex-agent", ExternalID: "ext-codex",
		SourcePath:  "/Users/nathan/.codex/sessions/a.jsonl",
		ProjectPath: "/Users/nathan/Developer/proj/ask-my-history",
		Title:       "Ask My History Next Steps Review", Status: "active",
		StartedAt: now, UpdatedAt: now, MessageCount: 2,
		TraceID: "trace-codex", ConversationID: "conv-codex",
	}); err != nil {
		t.Fatal(err)
	}
	if err := d.UpsertSession(ctx, models.Session{
		ID: "sess-claude", AgentID: "claude-agent", ExternalID: "ext-claude",
		SourcePath:  "/Users/nathan/.claude/projects/b.jsonl",
		ProjectPath: "/Users/nathan/Developer/proj/cockpit",
		Title:       "Frontend Review", Status: "done",
		StartedAt: now.Add(-time.Hour), UpdatedAt: now.Add(-time.Hour), MessageCount: 1,
	}); err != nil {
		t.Fatal(err)
	}
	if err := d.InsertEvents(ctx, []models.SessionEvent{
		{ID: "ev-codex-1", SessionID: "sess-codex", AgentID: "codex-agent", Sequence: 1, Timestamp: now, Role: "user", Kind: models.EventMessage, Content: "How does the search find history?", ContentHash: "h1", TraceID: "trace-codex", SpanID: "span-1", EventName: "gen_ai.user.message"},
		{ID: "ev-codex-2", SessionID: "sess-codex", AgentID: "codex-agent", Sequence: 2, Timestamp: now, Role: "assistant", Kind: models.EventToolUse, ToolName: "Bash", Content: "Checked Elasticsearch and Ollama", ContentHash: "h2", TraceID: "trace-codex", SpanID: "span-2", ParentSpanID: "span-1", EventName: "gen_ai.tool.message"},
		{ID: "ev-claude-1", SessionID: "sess-claude", AgentID: "claude-agent", Sequence: 1, Timestamp: now.Add(-time.Hour), Role: "assistant", Kind: models.EventMessage, Content: "Reviewed frontend", ContentHash: "h3"},
	}); err != nil {
		t.Fatal(err)
	}
}

func TestSessionSearchFiltersSessionsAndEvents(t *testing.T) {
	d := testDB(t)
	seedSessionSearchData(t, d)

	results, err := d.SearchSessions(context.Background(), `agent:codex AND history`, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) == 0 {
		t.Fatal("got no results")
	}
	for _, result := range results {
		if result.AgentType != "codex" {
			t.Fatalf("result %+v is not codex", result)
		}
	}
}

func TestSessionSearchHonorsNotAndFieldValues(t *testing.T) {
	d := testDB(t)
	seedSessionSearchData(t, d)

	results, err := d.SearchSessions(context.Background(), `project:/Users/nathan/Developer/proj/* AND NOT agent:claude`, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) == 0 {
		t.Fatal("got no results")
	}
	for _, result := range results {
		if result.AgentType == "claude" {
			t.Fatalf("result %+v should have been excluded", result)
		}
	}

	values, err := d.SessionSearchValues(context.Background(), "agent", "co", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(values) != 1 || values[0] != "codex" {
		t.Fatalf("values = %#v, want [codex]", values)
	}
}

func TestSessionSearchHidesOnlyEmptyThinking(t *testing.T) {
	d := testDB(t)
	seedSessionSearchData(t, d)
	ctx := context.Background()
	now := time.Date(2026, 6, 5, 12, 5, 0, 0, time.UTC)

	if err := d.InsertEvents(ctx, []models.SessionEvent{
		{ID: "ev-thinking-empty", SessionID: "sess-codex", AgentID: "codex-agent", Sequence: 3, Timestamp: now, Role: "assistant", Kind: models.EventThinking, ToolName: "empty-thinking", Content: "", ContentHash: "h-thinking-empty"},
		{ID: "ev-thinking-whitespace", SessionID: "sess-codex", AgentID: "codex-agent", Sequence: 4, Timestamp: now.Add(time.Second), Role: "assistant", Kind: models.EventThinking, ToolName: "whitespace-thinking", Content: " \n\t ", ContentHash: "h-thinking-whitespace"},
		{ID: "ev-thinking-real", SessionID: "sess-codex", AgentID: "codex-agent", Sequence: 5, Timestamp: now.Add(2 * time.Second), Role: "assistant", Kind: models.EventThinking, ToolName: "real-thinking", Content: "real thinking content", ContentHash: "h-thinking-real"},
	}); err != nil {
		t.Fatal(err)
	}

	results, err := d.SearchSessions(ctx, `kind:thinking`, 10)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, result := range results {
		seen[result.Title] = true
	}
	if seen["empty-thinking"] {
		t.Fatal("empty thinking event should have been excluded")
	}
	if seen["whitespace-thinking"] {
		t.Fatal("whitespace-only thinking event should have been excluded")
	}
	if !seen["real-thinking"] {
		t.Fatalf("real thinking event was not returned; results = %#v", results)
	}
}

func TestSessionSearchFieldsExposeCuratedAutocompleteSchema(t *testing.T) {
	fields := SessionSearchFields()
	seen := map[string]models.SearchField{}
	for _, field := range fields {
		seen[field.Name] = field
	}
	for _, name := range []string{"agent", "title", "content", "tool_name", "kind", "role", "project", "session_id", "status", "trace_id"} {
		if _, ok := seen[name]; !ok {
			t.Fatalf("missing field %q from %#v", name, fields)
		}
	}
	if !seen["agent"].Aggregatable {
		t.Fatal("agent should be aggregatable for value autocomplete")
	}
	if seen["content"].Aggregatable {
		t.Fatal("content should not be aggregatable")
	}
}
