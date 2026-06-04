package indexer

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nathanmauro/agent-observatory/internal/db"
	"github.com/nathanmauro/agent-observatory/internal/models"
	"github.com/nathanmauro/agent-observatory/internal/sources"
)

// fakeSource returns a fixed set of events whose ids/hashes depend on the parser version,
// simulating the uuid->deterministic-id migration: a version bump produces rows with
// different keys than the prior pass.
type fakeSource struct {
	root    string
	path    string
	version string
	n       int
}

func (f *fakeSource) AgentInfo() models.Agent {
	return models.Agent{ID: "fake", Type: "claude", Name: "Fake", RootPath: f.root, Enabled: true, MetadataJSON: "{}"}
}
func (f *fakeSource) ParserVersion() string                  { return f.version }
func (f *fakeSource) DiscoverRoots() ([]string, error)       { return []string{f.root}, nil }
func (f *fakeSource) DiscoverSessions() ([]string, error)    { return []string{f.path}, nil }
func (f *fakeSource) DiscoverMemoryFiles() ([]string, error) { return nil, nil }
func (f *fakeSource) ProjectPathFromSource(string) string    { return "/proj/fake" }
func (f *fakeSource) SupportsIncremental() bool              { return false }
func (f *fakeSource) WatchExtensions() []string              { return []string{".jsonl"} }

func (f *fakeSource) ParseFile(r io.Reader, agentID, sourcePath string, startOffset int64) (*sources.ParseResult, error) {
	res := &sources.ParseResult{SessionID: "fake-ext", StartedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(), UserMsgCount: 1, OffsetBytes: 1}
	for i := 0; i < f.n; i++ {
		res.Events = append(res.Events, models.SessionEvent{
			ID:          fmt.Sprintf("%s-ev-%d", f.version, i),
			AgentID:     agentID,
			Sequence:    i + 1,
			Timestamp:   time.Now().UTC(),
			Kind:        models.EventMessage,
			Content:     fmt.Sprintf("event %d", i),
			ContentHash: fmt.Sprintf("%s:%d", f.version, i),
			TraceID:     "claude:fake-ext",
			SpanID:      fmt.Sprintf("claude:fake-ext:s%d", i),
		})
	}
	return res, nil
}

func countEvents(t *testing.T, d *db.DB, sessionID string) int {
	t.Helper()
	resp, err := d.GetSessionEvents(context.Background(), sessionID, 1000, "")
	if err != nil {
		t.Fatal(err)
	}
	return len(resp.Data)
}

// A parser-version bump must DELETE the prior rows and reinsert, not accumulate duplicates
// — even when the new ids and content hashes differ from the old ones (the exact failure
// the design-critique flagged for ON-CONFLICT-only backfill).
func TestIndexerVersionBumpDeletesStaleRows(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "session.jsonl")
	if err := os.WriteFile(path, []byte("placeholder\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	dbf := filepath.Join(dir, "test.db")
	d, err := db.Open(dbf)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	ctx := context.Background()
	src := &fakeSource{root: dir, path: path, version: "v1", n: 3}
	ix := New(d, nil, []sources.Source{src})

	if err := ix.IndexAll(ctx); err != nil {
		t.Fatal(err)
	}
	sessionID := deterministicID(path)
	if got := countEvents(t, d, sessionID); got != 3 {
		t.Fatalf("after v1: %d events, want 3", got)
	}

	// Bump the parser version (ids + hashes change) and touch the file so the indexer
	// does not short-circuit on identical mtime/size.
	src.version = "v2"
	future := time.Now().Add(2 * time.Second)
	os.Chtimes(path, future, future)

	if err := ix.IndexAll(ctx); err != nil {
		t.Fatal(err)
	}
	if got := countEvents(t, d, sessionID); got != 3 {
		t.Fatalf("after v2 bump: %d events, want 3 (stale rows must be deleted, not duplicated)", got)
	}

	// The surviving rows are the v2 rows (authoritative reparse).
	resp, _ := d.GetSessionEvents(ctx, sessionID, 1000, "")
	for _, ev := range resp.Data {
		if ev.SpanID == "" {
			t.Errorf("event %s missing span id after reparse", ev.ID)
		}
		if ev.ContentHash[:2] != "v2" {
			t.Errorf("event %s survived from a stale version: hash %q", ev.ID, ev.ContentHash)
		}
	}
}

// An unchanged file on the same version must be skipped (no reindex, no duplication).
func TestIndexerSkipsUnchanged(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "session.jsonl")
	if err := os.WriteFile(path, []byte("placeholder\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	d, err := db.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	ctx := context.Background()
	src := &fakeSource{root: dir, path: path, version: "v1", n: 2}
	ix := New(d, nil, []sources.Source{src})

	if err := ix.IndexAll(ctx); err != nil {
		t.Fatal(err)
	}
	if err := ix.IndexAll(ctx); err != nil { // second pass, nothing changed
		t.Fatal(err)
	}
	if got := countEvents(t, d, deterministicID(path)); got != 2 {
		t.Fatalf("after unchanged re-index: %d events, want 2", got)
	}
}
