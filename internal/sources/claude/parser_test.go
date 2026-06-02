package claude

import (
	"errors"
	"io"
	"os"
	"testing"

	"github.com/nathanmauro/agent-observatory/internal/models"
)

func TestParseSession(t *testing.T) {
	f, err := os.Open("testdata/session.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	result, err := ParseSession(f, "agent-claude", "/test/session.jsonl", 0)
	if err != nil {
		t.Fatal(err)
	}

	if result.SessionID != "sess-abc-123" {
		t.Errorf("SessionID = %q, want %q", result.SessionID, "sess-abc-123")
	}
	if result.Title != "Fix authentication bug" {
		t.Errorf("Title = %q, want %q", result.Title, "Fix authentication bug")
	}
	if result.UserMsgCount != 1 {
		t.Errorf("UserMsgCount = %d, want 1", result.UserMsgCount)
	}
	if result.StartedAt.IsZero() {
		t.Error("StartedAt is zero")
	}
	if result.UpdatedAt.IsZero() {
		t.Error("UpdatedAt is zero")
	}
	if result.OffsetBytes == 0 {
		t.Error("OffsetBytes is 0")
	}

	wantKinds := []models.EventKind{
		models.EventSystem,
		models.EventMessage,
		models.EventThinking,
		models.EventMessage,
		models.EventToolUse,
		models.EventToolResult,
		models.EventMessage,
	}
	if len(result.Events) != len(wantKinds) {
		t.Fatalf("got %d events, want %d", len(result.Events), len(wantKinds))
	}
	for i, ev := range result.Events {
		if ev.Kind != wantKinds[i] {
			t.Errorf("event[%d].Kind = %q, want %q", i, ev.Kind, wantKinds[i])
		}
		if ev.AgentID != "agent-claude" {
			t.Errorf("event[%d].AgentID = %q, want %q", i, ev.AgentID, "agent-claude")
		}
		if ev.ID == "" {
			t.Errorf("event[%d].ID is empty", i)
		}
		if ev.ContentHash == "" {
			t.Errorf("event[%d].ContentHash is empty", i)
		}
	}

	thinkingEv := result.Events[2]
	if thinkingEv.Content == "" {
		t.Error("thinking event has empty content")
	}

	toolUseEv := result.Events[4]
	if toolUseEv.ToolName != "Read" {
		t.Errorf("tool_use.ToolName = %q, want %q", toolUseEv.ToolName, "Read")
	}

	toolResultEv := result.Events[5]
	if toolResultEv.ToolOutput == "" {
		t.Error("tool_result has empty ToolOutput")
	}
}

func TestParseSessionIncremental(t *testing.T) {
	f1, err := os.Open("testdata/session.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f1.Close()

	full, err := ParseSession(f1, "agent-claude", "/test/session.jsonl", 0)
	if err != nil {
		t.Fatal(err)
	}

	if full.OffsetBytes == 0 {
		t.Fatal("full parse returned 0 offset")
	}

	fi, _ := os.Stat("testdata/session.jsonl")
	if full.OffsetBytes != fi.Size() {
		t.Errorf("OffsetBytes = %d, want file size %d", full.OffsetBytes, fi.Size())
	}

	f2, err := os.Open("testdata/session.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f2.Close()

	incr, err := ParseSession(f2, "agent-claude", "/test/session.jsonl", full.OffsetBytes)
	if err != nil {
		t.Fatal(err)
	}
	if len(incr.Events) != 0 {
		t.Errorf("incremental parse from end returned %d events, want 0", len(incr.Events))
	}
}

func TestClaudeSpanWiring(t *testing.T) {
	f, err := os.Open("testdata/session.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	result, err := ParseSession(f, "agent-claude", "/test/session.jsonl", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Events) != 7 {
		t.Fatalf("got %d events, want 7", len(result.Events))
	}

	const trace = "claude:sess-abc-123"
	for i, ev := range result.Events {
		if ev.TraceID != trace {
			t.Errorf("event[%d].TraceID = %q, want %q", i, ev.TraceID, trace)
		}
	}

	// events[1] is the user message (uuid u1, no parent).
	if got := result.Events[1].SpanID; got != "claude:sess-abc-123:u1" {
		t.Errorf("user SpanID = %q, want claude:sess-abc-123:u1", got)
	}
	if got := result.Events[1].ParentSpanID; got != "" {
		t.Errorf("user ParentSpanID = %q, want empty (root)", got)
	}

	// events[2..4] are the three content blocks of message a1 — one shared span, parent u1.
	for _, i := range []int{2, 3, 4} {
		if got := result.Events[i].SpanID; got != "claude:sess-abc-123:a1" {
			t.Errorf("event[%d].SpanID = %q, want claude:sess-abc-123:a1", i, got)
		}
		if got := result.Events[i].ParentSpanID; got != "claude:sess-abc-123:u1" {
			t.Errorf("event[%d].ParentSpanID = %q, want claude:sess-abc-123:u1", i, got)
		}
	}

	// The three a1 blocks share a span but have distinct event ids.
	if result.Events[2].ID == result.Events[3].ID || result.Events[3].ID == result.Events[4].ID {
		t.Error("multi-block events of one message must have distinct ids")
	}

	// events[5] = a2 tool_result (parent a1); events[6] = a3 (parent a2).
	if got := result.Events[5].ParentSpanID; got != "claude:sess-abc-123:a1" {
		t.Errorf("a2 ParentSpanID = %q, want claude:sess-abc-123:a1", got)
	}
	if got := result.Events[6].ParentSpanID; got != "claude:sess-abc-123:a2" {
		t.Errorf("a3 ParentSpanID = %q, want claude:sess-abc-123:a2", got)
	}

	for i, ev := range result.Events {
		if ev.ID == "" || ev.EventName == "" {
			t.Errorf("event[%d] missing id (%q) or event_name (%q)", i, ev.ID, ev.EventName)
		}
	}
}

func TestClaudeDeterministicIDsStableAcrossReparse(t *testing.T) {
	parseIDs := func() []string {
		f, err := os.Open("testdata/session.jsonl")
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		res, err := ParseSession(f, "agent-claude", "/test/session.jsonl", 0)
		if err != nil {
			t.Fatal(err)
		}
		ids := make([]string, len(res.Events))
		for i, ev := range res.Events {
			ids[i] = ev.ID
		}
		return ids
	}
	a, b := parseIDs(), parseIDs()
	if len(a) != len(b) {
		t.Fatalf("event counts differ across parses: %d vs %d", len(a), len(b))
	}
	for i := range a {
		if a[i] != b[i] {
			t.Errorf("event[%d] id not stable: %q vs %q", i, a[i], b[i])
		}
		if a[i] == "" {
			t.Errorf("event[%d] id empty", i)
		}
	}
}

// A final line without a trailing newline must yield exact byte accounting (OffsetBytes
// == file size, so an incremental resume does not skip a byte) and still parse fully.
func TestClaudeNoTrailingNewline(t *testing.T) {
	line1 := `{"type":"user","sessionId":"s","uuid":"u1","timestamp":"2025-06-01T10:00:00.000Z","message":{"role":"user","content":"hi"}}`
	line2 := `{"type":"assistant","sessionId":"s","uuid":"a1","parentUuid":"u1","timestamp":"2025-06-01T10:00:01.000Z","message":{"role":"assistant","content":[{"type":"text","text":"yo"}]}}`
	content := line1 + "\n" + line2 // no trailing newline

	res, err := ParseSession(readerFromBytes([]byte(content)), "agent-claude", "/test/nonl.jsonl", 0)
	if err != nil {
		t.Fatal(err)
	}
	if res.OffsetBytes != int64(len(content)) {
		t.Errorf("OffsetBytes = %d, want %d (exact, no +1 overshoot)", res.OffsetBytes, len(content))
	}
	if len(res.Events) != 2 {
		t.Fatalf("got %d events, want 2", len(res.Events))
	}
	if res.Events[0].SpanID != "claude:s:u1" || res.Events[1].ParentSpanID != "claude:s:u1" {
		t.Errorf("span wiring wrong: %q parent %q", res.Events[0].SpanID, res.Events[1].ParentSpanID)
	}
}

func TestParseSessionEmpty(t *testing.T) {
	f, err := os.CreateTemp("", "empty*.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(f.Name())
	defer f.Close()

	result, err := ParseSession(f, "agent-claude", f.Name(), 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Events) != 0 {
		t.Errorf("empty file produced %d events", len(result.Events))
	}
}

// A non-EOF read error mid-stream must propagate (not be mistaken for end-of-input),
// so the indexer aborts and does not commit an advanced offset over a partial read.
func TestClaudeParsePropagatesReadError(t *testing.T) {
	line := `{"type":"user","sessionId":"s","uuid":"u1","timestamp":"2025-06-01T10:00:00.000Z","message":{"role":"user","content":"hi"}}` + "\n"
	r := &errAfterReader{data: []byte(line), err: errors.New("disk read failure")}
	if _, err := ParseSession(r, "agent-claude", "/test/io.jsonl", 0); err == nil {
		t.Fatal("expected a read error to propagate, got nil")
	}
}

func BenchmarkParseSession(b *testing.B) {
	data, err := os.ReadFile("testdata/session.jsonl")
	if err != nil {
		b.Fatal(err)
	}

	b.ResetTimer()
	b.SetBytes(int64(len(data)))
	for i := 0; i < b.N; i++ {
		r := readerFromBytes(data)
		_, err := ParseSession(r, "agent-claude", "/bench/session.jsonl", 0)
		if err != nil {
			b.Fatal(err)
		}
	}
}

type bytesReader struct {
	data []byte
	pos  int
}

func readerFromBytes(data []byte) *bytesReader {
	return &bytesReader{data: append([]byte(nil), data...)}
}

func (r *bytesReader) Read(p []byte) (int, error) {
	if r.pos >= len(r.data) {
		return 0, io.EOF
	}
	n := copy(p, r.data[r.pos:])
	r.pos += n
	return n, nil
}

// errAfterReader yields all of data, then returns err (a non-EOF error) on the next read.
type errAfterReader struct {
	data []byte
	pos  int
	err  error
}

func (r *errAfterReader) Read(p []byte) (int, error) {
	if r.pos >= len(r.data) {
		return 0, r.err
	}
	n := copy(p, r.data[r.pos:])
	r.pos += n
	return n, nil
}
