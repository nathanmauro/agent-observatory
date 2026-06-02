package indexer

import (
	"context"
	"crypto/sha256"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/nathanmauro/agent-observatory/internal/db"
	"github.com/nathanmauro/agent-observatory/internal/events"
	"github.com/nathanmauro/agent-observatory/internal/models"
	"github.com/nathanmauro/agent-observatory/internal/sources"
)

type Indexer struct {
	db     *db.DB
	bus    *events.Bus
	srcs   []sources.Source
	srcMap map[string]sources.Source
}

func New(database *db.DB, bus *events.Bus, srcs []sources.Source) *Indexer {
	srcMap := make(map[string]sources.Source, len(srcs))
	for _, s := range srcs {
		srcMap[s.AgentInfo().ID] = s
	}
	return &Indexer{db: database, bus: bus, srcs: srcs, srcMap: srcMap}
}

func (ix *Indexer) IndexAll(ctx context.Context) error {
	for _, src := range ix.srcs {
		agent := src.AgentInfo()
		if err := ix.ensureAgent(ctx, agent); err != nil {
			log.Printf("ensure agent %s: %v", agent.ID, err)
			continue
		}

		paths, err := src.DiscoverSessions()
		if err != nil {
			log.Printf("discover %s sessions: %v", agent.ID, err)
			continue
		}

		log.Printf("indexing %s: %d session files", agent.Name, len(paths))
		for _, path := range paths {
			if err := ix.indexFile(ctx, path, src); err != nil {
				log.Printf("index %s [%s]: %v", path, agent.ID, err)
			}
		}

		memPaths, err := src.DiscoverMemoryFiles()
		if err != nil {
			log.Printf("discover %s memory: %v", agent.ID, err)
			continue
		}
		if len(memPaths) > 0 {
			log.Printf("indexing %s: %d memory files", agent.Name, len(memPaths))
			for _, path := range memPaths {
				if err := ix.indexMemoryFile(ctx, path, src); err != nil {
					log.Printf("index memory %s [%s]: %v", path, agent.ID, err)
				}
			}
		}
	}

	// After all sources are indexed, infer cross-agent handoff candidates (shared project
	// path + temporal nesting). These are heuristic candidates only — they never feed the
	// deterministic closure or share a trace_id.
	if n, err := ix.db.DeriveHeuristicLineage(ctx); err != nil {
		log.Printf("derive heuristic lineage: %v", err)
	} else if n > 0 {
		log.Printf("inferred %d cross-agent handoff candidate(s)", n)
	}
	return nil
}

func (ix *Indexer) ensureAgent(ctx context.Context, agent models.Agent) error {
	now := time.Now().UTC()
	agent.CreatedAt = now
	agent.UpdatedAt = now
	return ix.db.UpsertAgent(ctx, agent)
}

func (ix *Indexer) IndexFile(ctx context.Context, path string) error {
	src := ix.sourceForPath(path)
	if src == nil {
		return fmt.Errorf("no source adapter for path: %s", path)
	}
	return ix.indexFile(ctx, path, src)
}

func (ix *Indexer) sourceForPath(path string) sources.Source {
	for _, src := range ix.srcs {
		roots, err := src.DiscoverRoots()
		if err != nil || len(roots) == 0 {
			continue
		}
		for _, root := range roots {
			rel, err := filepath.Rel(root, path)
			if err == nil && len(rel) > 0 && rel[0] != '.' {
				return src
			}
		}
	}
	return nil
}

func (ix *Indexer) indexFile(ctx context.Context, path string, src sources.Source) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("stat: %w", err)
	}

	agent := src.AgentInfo()
	pv := src.ParserVersion()

	existing, err := ix.db.GetIngestion(ctx, path)
	if err != nil {
		return fmt.Errorf("get ingestion: %w", err)
	}

	var startOffset int64
	if existing != nil && existing.ParserVersion == pv {
		sameMtime := existing.Mtime.Unix() == info.ModTime().Unix()
		sameSize := existing.SizeBytes == info.Size()

		if sameMtime && sameSize {
			return nil
		}

		if src.SupportsIncremental() && info.Size() >= existing.SizeBytes {
			startOffset = existing.OffsetBytes
		}
	}

	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open: %w", err)
	}
	defer f.Close()

	result, err := src.ParseFile(f, agent.ID, path, startOffset)
	if err != nil {
		return fmt.Errorf("parse: %w", err)
	}

	if result == nil || (result.SessionID == "" && len(result.Events) == 0) {
		return nil
	}

	projectPath := src.ProjectPathFromSource(path)
	if projectPath == "" {
		projectPath = result.ProjectPath
	}

	sessionID := deterministicID(path)
	existingSession, err := ix.db.GetSession(ctx, sessionID)
	if err != nil {
		return fmt.Errorf("get session: %w", err)
	}

	status := "unknown"
	if result.UserMsgCount > 0 {
		status = "active"
	}

	observedNano := time.Now().UTC().UnixNano()
	for i := range result.Events {
		result.Events[i].SessionID = sessionID
		result.Events[i].ObservedTsUnixNano = observedNano
	}
	// Incremental tails continue sequence numbering past the existing max so newly
	// appended events sort after earlier ones (the parser resets seq=-1 on incremental,
	// which would otherwise place tailed events before the rest).
	if startOffset > 0 && len(result.Events) > 0 {
		if maxSeq, err := ix.db.MaxEventSequence(ctx, sessionID); err == nil {
			for i := range result.Events {
				result.Events[i].Sequence = maxSeq + i + 1
			}
		}
	}

	// Session-level correlation. trace_id groups the run; root_span_id is the first span.
	// On incremental parses root_span_id is left empty so the upsert (COALESCE) never
	// overwrites the established root with a mid-session span. Sources without native
	// span ids (augment/cursor) fall back to a session-derived trace.
	traceID, rootSpanID := "", ""
	for _, ev := range result.Events {
		if traceID == "" && ev.TraceID != "" {
			traceID = ev.TraceID
		}
		if rootSpanID == "" && ev.SpanID != "" {
			rootSpanID = ev.SpanID
		}
		if traceID != "" && rootSpanID != "" {
			break
		}
	}
	if startOffset > 0 {
		rootSpanID = ""
	}
	if traceID == "" && startOffset == 0 && len(result.Events) > 0 {
		traceID = "trace:" + sessionID
	}

	title := result.Title
	if sources.LooksLikeOpaqueID(title) {
		title = ""
	}
	if title == "" && startOffset > 0 && existingSession != nil {
		title = existingSession.Title
	}
	if title == "" {
		title = sources.FallbackTitle(agent.Name, projectPath, path)
	}

	externalID := result.SessionID
	startedAt := result.StartedAt
	updatedAt := result.UpdatedAt
	messageCount := result.UserMsgCount
	if startOffset > 0 && existingSession != nil {
		if externalID == "" {
			externalID = existingSession.ExternalID
		}
		if projectPath == "" {
			projectPath = existingSession.ProjectPath
		}
		if status == "unknown" && existingSession.Status != "" {
			status = existingSession.Status
		}
		if startedAt.IsZero() || (!existingSession.StartedAt.IsZero() && existingSession.StartedAt.Before(startedAt)) {
			startedAt = existingSession.StartedAt
		}
		if updatedAt.IsZero() || updatedAt.Before(existingSession.UpdatedAt) {
			updatedAt = existingSession.UpdatedAt
		}
		messageCount += existingSession.MessageCount
	}

	sess := models.Session{
		ID:             sessionID,
		AgentID:        agent.ID,
		ExternalID:     externalID,
		SourcePath:     path,
		ProjectPath:    projectPath,
		Title:          title,
		Status:         status,
		StartedAt:      startedAt,
		UpdatedAt:      updatedAt,
		MessageCount:   messageCount,
		MetadataJSON:   "{}",
		TraceID:        traceID,
		RootSpanID:     rootSpanID,
		SpawnKind:      "root",
		ConversationID: externalID,
	}
	isNewSession := existing == nil || existing.ParserVersion != pv
	if err := ix.db.UpsertSession(ctx, sess); err != nil {
		return fmt.Errorf("upsert session: %w", err)
	}
	ix.emitTimelineForSession(ctx, sess, isNewSession)
	if ix.bus != nil {
		ix.bus.Publish(events.Event{
			Type:  "session.updated",
			Topic: "sessions",
			Data:  sess,
		})
	}

	// A full reparse (parser-version bump or file truncation/rotation) atomically REPLACES
	// the session's events so no stale rows survive — letting deterministic ids land
	// instead of accumulating duplicates alongside the old uuid-keyed rows — and so a
	// concurrent reader never sees an empty window. Brand-new files (existing == nil) and
	// incremental tails (startOffset > 0) just append in batches.
	if startOffset == 0 && existing != nil {
		if err := ix.db.ReplaceSessionEvents(ctx, sessionID, result.Events); err != nil {
			return fmt.Errorf("replace events: %w", err)
		}
	} else {
		const batchSize = 500
		for i := 0; i < len(result.Events); i += batchSize {
			end := i + batchSize
			if end > len(result.Events) {
				end = len(result.Events)
			}
			if err := ix.db.InsertEvents(ctx, result.Events[i:end]); err != nil {
				return fmt.Errorf("insert events batch at %d: %w", i, err)
			}
		}
	}
	if ix.bus != nil && len(result.Events) > 0 {
		ix.bus.Publish(events.Event{
			Type:  "event.appended",
			Topic: "sessions",
			Data: map[string]any{
				"session_id":  sessionID,
				"event_count": len(result.Events),
			},
		})
	}

	now := time.Now().UTC()
	if err := ix.db.UpsertIngestion(ctx, models.IngestionState{
		SourcePath:     path,
		AgentID:        agent.ID,
		ParserVersion:  pv,
		SizeBytes:      info.Size(),
		Mtime:          info.ModTime(),
		OffsetBytes:    result.OffsetBytes,
		LastIngestedAt: now,
	}); err != nil {
		return fmt.Errorf("upsert ingestion: %w", err)
	}

	return nil
}

func (ix *Indexer) indexMemoryFile(ctx context.Context, path string, src sources.Source) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("stat: %w", err)
	}

	agent := src.AgentInfo()
	checksum := fmt.Sprintf("%d-%d", info.Size(), info.ModTime().UnixNano())

	existing, err := ix.db.GetIngestion(ctx, "mem:"+path)
	if err != nil {
		return fmt.Errorf("get ingestion: %w", err)
	}
	if existing != nil && existing.Checksum == checksum {
		return nil
	}

	content, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read: %w", err)
	}

	title := filepath.Base(path)
	projectPath := src.ProjectPathFromSource(path)

	docID := deterministicID("mem:" + path)
	doc := models.MemoryDoc{
		ID:           docID,
		AgentID:      agent.ID,
		SourcePath:   path,
		ProjectPath:  projectPath,
		Title:        title,
		Content:      string(content),
		SizeBytes:    info.Size(),
		Mtime:        info.ModTime(),
		Checksum:     checksum,
		MetadataJSON: "{}",
	}
	if err := ix.db.UpsertMemoryDoc(ctx, doc); err != nil {
		return fmt.Errorf("upsert memory doc: %w", err)
	}

	isNew := existing == nil
	tlKind := "memory.updated"
	if isNew {
		tlKind = "memory.created"
	}
	ix.db.InsertTimelineItem(ctx, models.TimelineItem{
		ID:           deterministicID(fmt.Sprintf("tl:%s:%s", tlKind, path)),
		Timestamp:    info.ModTime(),
		AgentID:      agent.ID,
		MemoryDocID:  docID,
		Kind:         tlKind,
		Title:        fmt.Sprintf("%s: %s", agent.Name, title),
		MetadataJSON: "{}",
	})

	if ix.bus != nil {
		ix.bus.Publish(events.Event{
			Type:  "memory.updated",
			Topic: "memory",
			Data:  doc,
		})
	}

	now := time.Now().UTC()
	return ix.db.UpsertIngestion(ctx, models.IngestionState{
		SourcePath:     "mem:" + path,
		AgentID:        agent.ID,
		ParserVersion:  "mem-v1",
		SizeBytes:      info.Size(),
		Mtime:          info.ModTime(),
		Checksum:       checksum,
		LastIngestedAt: now,
	})
}

func (ix *Indexer) emitTimelineForSession(ctx context.Context, sess models.Session, isNew bool) {
	kind := "session.updated"
	if isNew {
		kind = "session.created"
	}
	ix.db.InsertTimelineItem(ctx, models.TimelineItem{
		ID:           deterministicID(fmt.Sprintf("tl:%s:%s", kind, sess.ID)),
		Timestamp:    sess.UpdatedAt,
		AgentID:      sess.AgentID,
		SessionID:    sess.ID,
		Kind:         kind,
		Title:        sess.Title,
		Body:         sess.Summary,
		MetadataJSON: "{}",
	})
}

func deterministicID(sourcePath string) string {
	h := sha256.Sum256([]byte(sourcePath))
	return fmt.Sprintf("%x", h[:16])
}
