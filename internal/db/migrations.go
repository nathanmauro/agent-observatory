package db

import (
	"context"
	"database/sql"
	"fmt"
)

var migrations = []string{
	`CREATE TABLE IF NOT EXISTS agents (
		id TEXT PRIMARY KEY,
		type TEXT NOT NULL,
		name TEXT NOT NULL,
		root_path TEXT NOT NULL,
		enabled INTEGER NOT NULL DEFAULT 1,
		metadata_json TEXT NOT NULL DEFAULT '{}',
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL
	)`,

	`CREATE TABLE IF NOT EXISTS sessions (
		id TEXT PRIMARY KEY,
		agent_id TEXT NOT NULL REFERENCES agents(id),
		external_id TEXT,
		source_path TEXT,
		project_path TEXT,
		title TEXT,
		status TEXT DEFAULT 'unknown',
		started_at TEXT,
		updated_at TEXT,
		message_count INTEGER NOT NULL DEFAULT 0,
		summary TEXT,
		metadata_json TEXT NOT NULL DEFAULT '{}',
		UNIQUE(agent_id, external_id, source_path)
	)`,

	`CREATE TABLE IF NOT EXISTS session_events (
		id TEXT PRIMARY KEY,
		session_id TEXT NOT NULL REFERENCES sessions(id),
		agent_id TEXT NOT NULL,
		sequence INTEGER NOT NULL,
		timestamp TEXT,
		role TEXT,
		kind TEXT NOT NULL,
		content TEXT,
		tool_name TEXT,
		tool_input_json TEXT,
		tool_output TEXT,
		files_json TEXT NOT NULL DEFAULT '[]',
		raw_json TEXT,
		content_hash TEXT NOT NULL,
		UNIQUE(session_id, sequence, content_hash)
	)`,

	`CREATE TABLE IF NOT EXISTS ingestion_state (
		source_path TEXT PRIMARY KEY,
		agent_id TEXT NOT NULL,
		parser_version TEXT NOT NULL,
		size_bytes INTEGER NOT NULL,
		mtime TEXT NOT NULL,
		checksum TEXT,
		offset_bytes INTEGER,
		last_ingested_at TEXT NOT NULL,
		error TEXT
	)`,

	`CREATE VIRTUAL TABLE IF NOT EXISTS sessions_fts USING fts5(
		title, summary, project_path,
		content='sessions',
		content_rowid='rowid'
	)`,

	`CREATE VIRTUAL TABLE IF NOT EXISTS events_fts USING fts5(
		content, tool_name, tool_output,
		content='session_events',
		content_rowid='rowid'
	)`,

	`CREATE TRIGGER IF NOT EXISTS sessions_ai AFTER INSERT ON sessions BEGIN
		INSERT INTO sessions_fts(rowid, title, summary, project_path) VALUES (new.rowid, new.title, new.summary, new.project_path);
	END`,

	`CREATE TRIGGER IF NOT EXISTS sessions_au AFTER UPDATE ON sessions BEGIN
		INSERT INTO sessions_fts(sessions_fts, rowid, title, summary, project_path) VALUES('delete', old.rowid, old.title, old.summary, old.project_path);
		INSERT INTO sessions_fts(rowid, title, summary, project_path) VALUES (new.rowid, new.title, new.summary, new.project_path);
	END`,

	`CREATE TRIGGER IF NOT EXISTS events_ai AFTER INSERT ON session_events BEGIN
		INSERT INTO events_fts(rowid, content, tool_name, tool_output) VALUES (new.rowid, new.content, new.tool_name, new.tool_output);
	END`,

	// events_fts is external-content; without a delete trigger, deleting a session_event
	// (e.g. before a full reparse on a parser-version bump) would orphan its FTS row.
	`CREATE TRIGGER IF NOT EXISTS events_ad AFTER DELETE ON session_events BEGIN
		INSERT INTO events_fts(events_fts, rowid, content, tool_name, tool_output) VALUES('delete', old.rowid, old.content, old.tool_name, old.tool_output);
	END`,

	`CREATE INDEX IF NOT EXISTS idx_sessions_agent ON sessions(agent_id)`,
	`CREATE INDEX IF NOT EXISTS idx_sessions_updated ON sessions(updated_at DESC)`,
	`CREATE INDEX IF NOT EXISTS idx_events_session ON session_events(session_id, sequence)`,
	`CREATE INDEX IF NOT EXISTS idx_ingestion_agent ON ingestion_state(agent_id)`,

	`CREATE TABLE IF NOT EXISTS memory_docs (
		id TEXT PRIMARY KEY,
		agent_id TEXT NOT NULL REFERENCES agents(id),
		source_path TEXT NOT NULL,
		project_path TEXT,
		title TEXT,
		content TEXT,
		size_bytes INTEGER NOT NULL DEFAULT 0,
		mtime TEXT NOT NULL,
		checksum TEXT NOT NULL,
		metadata_json TEXT NOT NULL DEFAULT '{}',
		UNIQUE(agent_id, source_path)
	)`,

	`CREATE TABLE IF NOT EXISTS timeline_items (
		id TEXT PRIMARY KEY,
		timestamp TEXT NOT NULL,
		agent_id TEXT NOT NULL,
		session_id TEXT,
		memory_doc_id TEXT,
		kind TEXT NOT NULL,
		title TEXT NOT NULL,
		body TEXT,
		metadata_json TEXT NOT NULL DEFAULT '{}'
	)`,

	`CREATE VIRTUAL TABLE IF NOT EXISTS memory_fts USING fts5(
		title, content, source_path,
		content='memory_docs',
		content_rowid='rowid'
	)`,

	`CREATE TRIGGER IF NOT EXISTS memory_ai AFTER INSERT ON memory_docs BEGIN
		INSERT INTO memory_fts(rowid, title, content, source_path) VALUES (new.rowid, new.title, new.content, new.source_path);
	END`,

	`CREATE TRIGGER IF NOT EXISTS memory_au AFTER UPDATE ON memory_docs BEGIN
		INSERT INTO memory_fts(memory_fts, rowid, title, content, source_path) VALUES('delete', old.rowid, old.title, old.content, old.source_path);
		INSERT INTO memory_fts(rowid, title, content, source_path) VALUES (new.rowid, new.title, new.content, new.source_path);
	END`,

	`CREATE INDEX IF NOT EXISTS idx_memory_agent ON memory_docs(agent_id)`,
	`CREATE INDEX IF NOT EXISTS idx_timeline_ts ON timeline_items(timestamp DESC)`,
	`CREATE INDEX IF NOT EXISTS idx_timeline_agent ON timeline_items(agent_id)`,
	`CREATE INDEX IF NOT EXISTS idx_timeline_kind ON timeline_items(kind)`,

	// Correlation spine — session-level lineage (Stage 2). session_lineage holds spawn
	// edges; deterministic edges (source != 'heuristic') build session_closure, heuristic
	// candidates do not. The partial-unique index caps one primary parent per child, which
	// keeps the deterministic graph a forest (so tree thread-distance is well-defined).
	`CREATE TABLE IF NOT EXISTS session_lineage (
		parent_session_id TEXT NOT NULL,
		child_session_id TEXT NOT NULL,
		relation TEXT NOT NULL,
		source TEXT NOT NULL DEFAULT 'native',
		spawn_event_id TEXT NOT NULL DEFAULT '',
		lag_ms INTEGER NOT NULL DEFAULT 0,
		confidence REAL NOT NULL DEFAULT 1.0,
		evidence_json TEXT NOT NULL DEFAULT '{}',
		trace_id TEXT NOT NULL DEFAULT '',
		UNIQUE(parent_session_id, child_session_id, relation, source)
	)`,
	`CREATE UNIQUE INDEX IF NOT EXISTS idx_lineage_primary_child ON session_lineage(child_session_id) WHERE source != 'heuristic'`,
	`CREATE INDEX IF NOT EXISTS idx_lineage_parent ON session_lineage(parent_session_id)`,
	`CREATE INDEX IF NOT EXISTS idx_lineage_child ON session_lineage(child_session_id)`,

	`CREATE TABLE IF NOT EXISTS session_closure (
		ancestor TEXT NOT NULL,
		descendant TEXT NOT NULL,
		depth INTEGER NOT NULL,
		trace_id TEXT NOT NULL DEFAULT '',
		PRIMARY KEY(ancestor, descendant)
	)`,
	`CREATE INDEX IF NOT EXISTS idx_closure_descendant ON session_closure(descendant)`,
}

func RunMigrations(ctx context.Context, db *sql.DB) error {
	for i, m := range migrations {
		if _, err := db.ExecContext(ctx, m); err != nil {
			return fmt.Errorf("migration %d failed: %w", i, err)
		}
	}
	if err := ensureColumns(ctx, db); err != nil {
		return fmt.Errorf("ensure columns: %w", err)
	}
	return nil
}

// ensureColumns adds the correlation-spine columns idempotently. SQLite rejects
// `ALTER TABLE ... ADD COLUMN IF NOT EXISTS`, and this repo has no migration-version
// table (RunMigrations reruns an idempotent string list on every open), so we inspect
// PRAGMA table_info and ALTER only the columns that are missing. TEXT columns use
// `NOT NULL DEFAULT ”` so existing rows backfill cleanly and Go scans never hit a NULL
// string; the unix-nano columns stay nullable (0/unknown is stored as NULL, never the
// time.Time{} sentinel). Indexes on the new columns are created here, after the ALTERs.
func ensureColumns(ctx context.Context, db *sql.DB) error {
	type colDef struct{ table, name, ddl string }
	additions := []colDef{
		{"session_events", "trace_id", "TEXT NOT NULL DEFAULT ''"},
		{"session_events", "span_id", "TEXT NOT NULL DEFAULT ''"},
		{"session_events", "parent_span_id", "TEXT NOT NULL DEFAULT ''"},
		{"session_events", "ts_unix_nano", "INTEGER"},
		{"session_events", "observed_ts_unix_nano", "INTEGER"},
		{"session_events", "event_name", "TEXT NOT NULL DEFAULT ''"},
		{"sessions", "trace_id", "TEXT NOT NULL DEFAULT ''"},
		{"sessions", "root_span_id", "TEXT NOT NULL DEFAULT ''"},
		{"sessions", "parent_session_id", "TEXT NOT NULL DEFAULT ''"},
		{"sessions", "spawn_event_id", "TEXT NOT NULL DEFAULT ''"},
		{"sessions", "spawn_kind", "TEXT NOT NULL DEFAULT 'root'"},
		{"sessions", "depth", "INTEGER NOT NULL DEFAULT 0"},
		{"sessions", "conversation_id", "TEXT NOT NULL DEFAULT ''"},
	}

	cache := map[string]map[string]bool{}
	columnsOf := func(table string) (map[string]bool, error) {
		if m, ok := cache[table]; ok {
			return m, nil
		}
		rows, err := db.QueryContext(ctx, "PRAGMA table_info("+table+")")
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		m := map[string]bool{}
		for rows.Next() {
			var cid, notnull, pk int
			var name, ctype string
			var dflt sql.NullString
			if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
				return nil, err
			}
			m[name] = true
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		cache[table] = m
		return m, nil
	}

	for _, c := range additions {
		have, err := columnsOf(c.table)
		if err != nil {
			return err
		}
		if have[c.name] {
			continue
		}
		if _, err := db.ExecContext(ctx, fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", c.table, c.name, c.ddl)); err != nil {
			return fmt.Errorf("add column %s.%s: %w", c.table, c.name, err)
		}
		have[c.name] = true
	}

	indexes := []string{
		`CREATE INDEX IF NOT EXISTS idx_events_trace ON session_events(trace_id)`,
		`CREATE INDEX IF NOT EXISTS idx_events_trace_ts ON session_events(trace_id, ts_unix_nano)`,
		`CREATE INDEX IF NOT EXISTS idx_events_span ON session_events(span_id)`,
		`CREATE INDEX IF NOT EXISTS idx_events_parent_span ON session_events(parent_span_id)`,
		`CREATE INDEX IF NOT EXISTS idx_sessions_trace ON sessions(trace_id)`,
		`CREATE INDEX IF NOT EXISTS idx_sessions_parent ON sessions(parent_session_id)`,
	}
	for _, idx := range indexes {
		if _, err := db.ExecContext(ctx, idx); err != nil {
			return fmt.Errorf("create index: %w", err)
		}
	}
	return nil
}
