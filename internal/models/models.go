package models

import "time"

type AgentType string

const (
	AgentClaude AgentType = "claude"
	AgentCodex  AgentType = "codex"
	AgentAuggie AgentType = "auggie"
	AgentCursor AgentType = "cursor"
)

type Agent struct {
	ID           string    `json:"id"`
	Type         AgentType `json:"type"`
	Name         string    `json:"name"`
	RootPath     string    `json:"root_path"`
	Enabled      bool      `json:"enabled"`
	MetadataJSON string    `json:"-"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

type Session struct {
	ID           string    `json:"id"`
	AgentID      string    `json:"agent_id"`
	ExternalID   string    `json:"external_id,omitempty"`
	SourcePath   string    `json:"source_path,omitempty"`
	ProjectPath  string    `json:"project_path,omitempty"`
	Title        string    `json:"title,omitempty"`
	Status       string    `json:"status,omitempty"`
	StartedAt    time.Time `json:"started_at"`
	UpdatedAt    time.Time `json:"updated_at"`
	MessageCount int       `json:"message_count"`
	Summary      string    `json:"summary,omitempty"`
	MetadataJSON string    `json:"-"`

	// Correlation spine (OTel GenAI semantic conventions; see internal/db/closure.go).
	// TraceID groups all spans of one logical run; RootSpanID is the session's first span.
	// ParentSessionID/SpawnEventID/SpawnKind/Depth are denormalized hints maintained from
	// session_lineage/session_closure (the source of truth for lineage distance).
	TraceID         string `json:"trace_id,omitempty"`
	RootSpanID      string `json:"root_span_id,omitempty"`
	ParentSessionID string `json:"parent_session_id,omitempty"`
	SpawnEventID    string `json:"spawn_event_id,omitempty"`
	SpawnKind       string `json:"spawn_kind,omitempty"` // root|subagent|resume|fork|handoff
	Depth           int    `json:"depth"`
	ConversationID  string `json:"conversation_id,omitempty"`
}

type EventKind string

const (
	EventMessage    EventKind = "message"
	EventToolUse    EventKind = "tool_use"
	EventToolResult EventKind = "tool_result"
	EventThinking   EventKind = "thinking"
	EventSystem     EventKind = "system"
	EventMeta       EventKind = "meta"
)

const EncryptedReasoningContent = "[encrypted reasoning]"

type SessionEvent struct {
	ID            string    `json:"id"`
	SessionID     string    `json:"session_id"`
	AgentID       string    `json:"agent_id"`
	Sequence      int       `json:"sequence"`
	Timestamp     time.Time `json:"timestamp"`
	Role          string    `json:"role,omitempty"`
	Kind          EventKind `json:"kind"`
	Content       string    `json:"content,omitempty"`
	ToolName      string    `json:"tool_name,omitempty"`
	ToolInputJSON string    `json:"tool_input,omitempty"`
	ToolOutput    string    `json:"tool_output,omitempty"`
	FilesJSON     string    `json:"-"`
	RawJSON       string    `json:"-"`
	ContentHash   string    `json:"-"`

	// Correlation spine. SpanID/ParentSpanID are derived from native agent lineage
	// (Claude uuid/parentUuid; Codex call_id) and are stable across re-ingest.
	// TsUnixNano/ObservedTsUnixNano are 0 when unknown (persisted as NULL, never the
	// time.Time{} sentinel). EventName follows OTel GenAI conventions.
	TraceID            string `json:"trace_id,omitempty"`
	SpanID             string `json:"span_id,omitempty"`
	ParentSpanID       string `json:"parent_span_id,omitempty"`
	TsUnixNano         int64  `json:"ts_unix_nano,omitempty"`
	ObservedTsUnixNano int64  `json:"observed_ts_unix_nano,omitempty"`
	EventName          string `json:"event_name,omitempty"`
}

type IngestionState struct {
	SourcePath     string    `json:"source_path"`
	AgentID        string    `json:"agent_id"`
	ParserVersion  string    `json:"parser_version"`
	SizeBytes      int64     `json:"size_bytes"`
	Mtime          time.Time `json:"mtime"`
	Checksum       string    `json:"checksum,omitempty"`
	OffsetBytes    int64     `json:"offset_bytes,omitempty"`
	LastIngestedAt time.Time `json:"last_ingested_at"`
	Error          string    `json:"error,omitempty"`
}

// LineageEdge is one parent->child spawn relationship between sessions.
// Source distinguishes deterministic edges (which build session_closure) from
// heuristic candidates (source="heuristic", never fed into the primary closure).
type LineageEdge struct {
	ParentSessionID string  `json:"parent_session_id"`
	ChildSessionID  string  `json:"child_session_id"`
	Relation        string  `json:"relation"` // subagent|resume|fork|handoff
	Source          string  `json:"source"`   // native|heuristic
	SpawnEventID    string  `json:"spawn_event_id,omitempty"`
	LagMS           int64   `json:"lag_ms,omitempty"`
	Confidence      float64 `json:"confidence,omitempty"`
	EvidenceJSON    string  `json:"evidence_json,omitempty"`
	TraceID         string  `json:"trace_id,omitempty"`
}

// ThreadDistanceResult is the tree distance between two sessions over the
// deterministic lineage forest: min over shared ancestors of (depth(anc,a)+depth(anc,b)).
type ThreadDistanceResult struct {
	SessionA string `json:"session_a"`
	SessionB string `json:"session_b"`
	Distance int    `json:"distance"`
	Related  bool   `json:"related"`
}

type SearchResult struct {
	Type      string  `json:"type"`
	ID        string  `json:"id"`
	AgentType string  `json:"agent_type,omitempty"`
	Title     string  `json:"title"`
	Path      string  `json:"path,omitempty"`
	Project   string  `json:"project,omitempty"`
	Snippet   string  `json:"snippet,omitempty"`
	Rank      float64 `json:"rank,omitempty"`
	Timestamp string  `json:"timestamp,omitempty"`
}

type SearchField struct {
	Name         string `json:"name"`
	Type         string `json:"type"`
	Searchable   bool   `json:"searchable"`
	Aggregatable bool   `json:"aggregatable"`
}

type GraphNode struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	Label       string `json:"label"`
	Subtitle    string `json:"subtitle,omitempty"`
	Preview     string `json:"preview,omitempty"`
	AgentID     string `json:"agent_id,omitempty"`
	AgentType   string `json:"agent_type,omitempty"`
	SourcePath  string `json:"source_path,omitempty"`
	TargetID    string `json:"target_id,omitempty"`
	UpdatedAt   string `json:"updated_at,omitempty"`
	HasChildren bool   `json:"has_children"`
}

type GraphEdge struct {
	From     string  `json:"from"`
	To       string  `json:"to"`
	Relation string  `json:"relation"`
	Weight   float64 `json:"weight,omitempty"`
}

type GraphChild struct {
	Node GraphNode `json:"node"`
	Edge GraphEdge `json:"edge"`
}

type GraphExpansion struct {
	Root       GraphNode    `json:"root"`
	Children   []GraphChild `json:"children"`
	NextCursor string       `json:"next_cursor,omitempty"`
}

type Process struct {
	PID        int       `json:"pid"`
	PPID       int       `json:"ppid"`
	Name       string    `json:"name"`
	AgentType  AgentType `json:"agent_type"`
	Command    string    `json:"command"`
	CPUPercent float64   `json:"cpu_percent"`
	RSSBytes   int64     `json:"rss_bytes"`
	StartTime  time.Time `json:"start_time,omitempty"`
	Status     string    `json:"status"`
}

type WSMessage struct {
	Seq           uint64 `json:"seq"`
	SchemaVersion int    `json:"schema_version"`
	Type          string `json:"type"`
	Topic         string `json:"topic"`
	SentAt        string `json:"sent_at"`
	Data          any    `json:"data"`
}

type WSClientMessage struct {
	Type    string   `json:"type"`
	LastSeq uint64   `json:"last_seq,omitempty"`
	Topics  []string `json:"topics,omitempty"`
}

type MemoryDoc struct {
	ID           string    `json:"id"`
	AgentID      string    `json:"agent_id"`
	SourcePath   string    `json:"source_path"`
	ProjectPath  string    `json:"project_path,omitempty"`
	Title        string    `json:"title"`
	Content      string    `json:"content,omitempty"`
	SizeBytes    int64     `json:"size_bytes"`
	Mtime        time.Time `json:"mtime"`
	Checksum     string    `json:"-"`
	MetadataJSON string    `json:"-"`
}

type TimelineItem struct {
	ID           string    `json:"id"`
	Timestamp    time.Time `json:"timestamp"`
	AgentID      string    `json:"agent_id"`
	AgentType    string    `json:"agent_type,omitempty"`
	SessionID    string    `json:"session_id,omitempty"`
	MemoryDocID  string    `json:"memory_doc_id,omitempty"`
	Kind         string    `json:"kind"`
	Title        string    `json:"title"`
	Body         string    `json:"body,omitempty"`
	MetadataJSON string    `json:"-"`
}

type Stats struct {
	TotalSessions int            `json:"total_sessions"`
	TotalEvents   int            `json:"total_events"`
	TotalMemory   int            `json:"total_memory_docs"`
	AgentCounts   map[string]int `json:"agent_counts"`
}

type Pagination struct {
	Cursor string `json:"cursor,omitempty"`
	Limit  int    `json:"limit"`
}

type PagedResponse[T any] struct {
	Data       []T    `json:"data"`
	NextCursor string `json:"next_cursor,omitempty"`
	Total      int    `json:"total,omitempty"`
}
