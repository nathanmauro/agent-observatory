package codex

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

	result, err := ParseSession(f, "agent-codex", "/test/session.jsonl", 0)
	if err != nil {
		t.Fatal(err)
	}

	if result.SessionID != "codex-sess-001" {
		t.Errorf("SessionID = %q, want %q", result.SessionID, "codex-sess-001")
	}
	if result.ProjectPath != "/home/user/api" {
		t.Errorf("ProjectPath = %q, want %q", result.ProjectPath, "/home/user/api")
	}
	if result.Title != "Add Rate Limiting API Endpoints" {
		t.Errorf("Title = %q, want %q", result.Title, "Add Rate Limiting API Endpoints")
	}
	if result.UserMsgCount != 1 {
		t.Errorf("UserMsgCount = %d, want 1", result.UserMsgCount)
	}
	if result.StartedAt.IsZero() {
		t.Error("StartedAt is zero")
	}

	wantKinds := []models.EventKind{
		models.EventMeta,
		models.EventMessage,
		models.EventMessage,
		models.EventToolUse,
		models.EventToolResult,
		models.EventMessage,
		models.EventMeta,
	}
	if len(result.Events) != len(wantKinds) {
		t.Fatalf("got %d events, want %d", len(result.Events), len(wantKinds))
	}
	for i, ev := range result.Events {
		if ev.Kind != wantKinds[i] {
			t.Errorf("event[%d].Kind = %q, want %q", i, ev.Kind, wantKinds[i])
		}
		if ev.AgentID != "agent-codex" {
			t.Errorf("event[%d].AgentID = %q, want %q", i, ev.AgentID, "agent-codex")
		}
	}

	fcEv := result.Events[3]
	if fcEv.ToolName != "write_file" {
		t.Errorf("function_call.ToolName = %q, want %q", fcEv.ToolName, "write_file")
	}

	fcoEv := result.Events[4]
	if fcoEv.ToolOutput != "File written successfully" {
		t.Errorf("function_call_output.ToolOutput = %q", fcoEv.ToolOutput)
	}

	for _, ev := range result.Events {
		if ev.Content == models.EncryptedReasoningContent {
			t.Fatal("encrypted reasoning should not be parsed into a visible event")
		}
	}
}

func TestCodexToolSpanPairing(t *testing.T) {
	f, err := os.Open("testdata/session.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	result, err := ParseSession(f, "agent-codex", "/test/session.jsonl", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Events) != 7 {
		t.Fatalf("got %d events, want 7", len(result.Events))
	}

	const trace = "codex:codex-sess-001"
	for i, ev := range result.Events {
		if ev.TraceID != trace {
			t.Errorf("event[%d].TraceID = %q, want %q", i, ev.TraceID, trace)
		}
	}

	// events[3] = function_call, events[4] = function_call_output, both call_id fc-1 ->
	// one shared tool span. (function_call previously dropped call_id entirely.)
	fc, fco := result.Events[3], result.Events[4]
	want := "codex:codex-sess-001:call:fc-1"
	if fc.SpanID != want {
		t.Errorf("function_call SpanID = %q, want %q", fc.SpanID, want)
	}
	if fco.SpanID != want {
		t.Errorf("function_call_output SpanID = %q, want %q", fco.SpanID, want)
	}
	if fc.ID == fco.ID {
		t.Error("call and output share a span but must have distinct event ids")
	}
	// function_call_output's ToolName still carries the call_id (unchanged behavior).
	if fco.ToolName != "fc-1" {
		t.Errorf("function_call_output.ToolName = %q, want fc-1 (unchanged)", fco.ToolName)
	}
}

func TestCodexDeterministicIDsStableAcrossReparse(t *testing.T) {
	parseIDs := func() []string {
		f, err := os.Open("testdata/session.jsonl")
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		res, err := ParseSession(f, "agent-codex", "/test/session.jsonl", 0)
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
	for i := range a {
		if a[i] != b[i] || a[i] == "" {
			t.Errorf("event[%d] id unstable/empty: %q vs %q", i, a[i], b[i])
		}
	}
}

func TestParseSessionIncremental(t *testing.T) {
	f1, err := os.Open("testdata/session.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f1.Close()

	full, err := ParseSession(f1, "agent-codex", "/test/session.jsonl", 0)
	if err != nil {
		t.Fatal(err)
	}

	f2, err := os.Open("testdata/session.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f2.Close()

	incr, err := ParseSession(f2, "agent-codex", "/test/session.jsonl", full.OffsetBytes)
	if err != nil {
		t.Fatal(err)
	}
	if len(incr.Events) != 0 {
		t.Errorf("incremental parse from end returned %d events, want 0", len(incr.Events))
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
		_, err := ParseSession(r, "agent-codex", "/bench/session.jsonl", 0)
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
	return &bytesReader{data: data}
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

// A non-EOF read error mid-stream must propagate, so the indexer aborts rather than
// committing an advanced offset over a partial read.
func TestCodexParsePropagatesReadError(t *testing.T) {
	line := `{"timestamp":"2025-06-01T12:00:00.000Z","type":"session_meta","payload":{"id":"x","cwd":"/p"}}` + "\n"
	r := &errAfterReader{data: []byte(line), err: errors.New("disk read failure")}
	if _, err := ParseSession(r, "agent-codex", "/test/io.jsonl", 0); err == nil {
		t.Fatal("expected a read error to propagate, got nil")
	}
}
