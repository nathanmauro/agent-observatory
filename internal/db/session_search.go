package db

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"

	"github.com/nathanmauro/agent-observatory/internal/models"
	"github.com/nathanmauro/agent-observatory/internal/searchquery"
)

const sessionSearchMaxLimit = 100

func SessionSearchFields() []models.SearchField {
	return []models.SearchField{
		keywordField("agent"),
		textField("title"),
		textField("content"),
		keywordField("tool_name"),
		keywordField("kind"),
		keywordField("role"),
		keywordField("project"),
		keywordField("session_id"),
		keywordField("external_id"),
		keywordField("status"),
		keywordField("source_path"),
		keywordField("trace_id"),
		keywordField("span_id"),
		keywordField("parent_span_id"),
		keywordField("event_name"),
		keywordField("conversation_id"),
		keywordField("spawn_kind"),
	}
}

func keywordField(name string) models.SearchField {
	return models.SearchField{Name: name, Type: "keyword", Searchable: true, Aggregatable: true}
}

func textField(name string) models.SearchField {
	return models.SearchField{Name: name, Type: "text", Searchable: true, Aggregatable: false}
}

func (d *DB) SearchSessions(ctx context.Context, query string, limit int) ([]models.SearchResult, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return []models.SearchResult{}, nil
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > sessionSearchMaxLimit {
		limit = sessionSearchMaxLimit
	}
	parsed, err := searchquery.Parse(query)
	if err != nil {
		return nil, err
	}

	sessionWhere, sessionArgs := sessionSearchSQL(parsed.Root, "session")
	eventWhere, eventArgs := sessionSearchSQL(parsed.Root, "event")
	results := make([]models.SearchResult, 0, limit)

	sessionSQL := `SELECT s.id, COALESCE(a.type, ''), COALESCE(s.title, ''), COALESCE(s.source_path, ''),
			COALESCE(s.project_path, ''), COALESCE(s.summary, ''), COALESCE(s.updated_at, '')
		FROM sessions s
		LEFT JOIN agents a ON s.agent_id = a.id
		WHERE ` + sessionWhere + `
		ORDER BY s.updated_at DESC
		LIMIT ?`
	sRows, err := d.sql.QueryContext(ctx, sessionSQL, append(sessionArgs, limit)...)
	if err != nil {
		return nil, fmt.Errorf("search sessions: %w", err)
	}
	for sRows.Next() {
		var r models.SearchResult
		if err := sRows.Scan(&r.ID, &r.AgentType, &r.Title, &r.Path, &r.Project, &r.Snippet, &r.Timestamp); err != nil {
			sRows.Close()
			return nil, err
		}
		r.Type = "session"
		results = append(results, r)
	}
	if err := sRows.Close(); err != nil {
		return nil, err
	}

	eventSQL := `SELECT e.session_id, COALESCE(a.type, ''), COALESCE(NULLIF(e.tool_name, ''), NULLIF(s.title, ''), e.kind),
			COALESCE(s.source_path, ''), COALESCE(s.project_path, ''),
			COALESCE(NULLIF(e.content, ''), NULLIF(e.tool_output, ''), e.tool_input_json, ''),
			COALESCE(e.timestamp, '')
		FROM session_events e
			JOIN sessions s ON e.session_id = s.id
			LEFT JOIN agents a ON e.agent_id = a.id
			WHERE ` + eventWhere + `
				AND NOT (
					e.kind = ?
					AND (
						e.content IS NULL
						OR TRIM(e.content, char(9) || char(10) || char(11) || char(12) || char(13) || char(32)) IN ('', ?)
					)
				)
			ORDER BY e.timestamp DESC
			LIMIT ?`
	eventArgs = append(eventArgs, models.EventThinking, models.EncryptedReasoningContent, limit)
	eRows, err := d.sql.QueryContext(ctx, eventSQL, eventArgs...)
	if err != nil {
		return nil, fmt.Errorf("search events: %w", err)
	}
	for eRows.Next() {
		var r models.SearchResult
		if err := eRows.Scan(&r.ID, &r.AgentType, &r.Title, &r.Path, &r.Project, &r.Snippet, &r.Timestamp); err != nil {
			eRows.Close()
			return nil, err
		}
		r.Type = "event"
		results = append(results, r)
	}
	if err := eRows.Close(); err != nil {
		return nil, err
	}

	sort.SliceStable(results, func(i, j int) bool {
		return results[i].Timestamp > results[j].Timestamp
	})
	if len(results) > limit {
		results = results[:limit]
	}
	return results, nil
}

func (d *DB) SessionSearchValues(ctx context.Context, field, prefix string, limit int) ([]string, error) {
	field = normalizeSessionSearchField(field)
	if field == "" {
		return []string{}, nil
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 50 {
		limit = 50
	}
	queries := valueQueries(field)
	if len(queries) == 0 {
		return []string{}, nil
	}

	sqlText := `SELECT DISTINCT value FROM (` + strings.Join(queries, " UNION ALL ") + `)
		WHERE value IS NOT NULL AND value != '' AND lower(value) LIKE lower(?)
		ORDER BY value
		LIMIT ?`
	rows, err := d.sql.QueryContext(ctx, sqlText, prefix+"%", limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	values := []string{}
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return values, rows.Err()
}

type sqlCond struct {
	sql  string
	args []any
}

func sessionSearchSQL(node searchquery.Node, target string) (string, []any) {
	cond := buildCond(node, target)
	if cond.sql == "" {
		return "0=1", nil
	}
	return cond.sql, cond.args
}

func buildCond(node searchquery.Node, target string) sqlCond {
	switch n := node.(type) {
	case *searchquery.Term:
		return termCond(n, target)
	case *searchquery.Binary:
		left := buildCond(n.Left, target)
		right := buildCond(n.Right, target)
		if left.sql == "" || right.sql == "" {
			return sqlCond{sql: "0=1"}
		}
		return sqlCond{
			sql:  "(" + left.sql + " " + n.Op + " " + right.sql + ")",
			args: append(left.args, right.args...),
		}
	case *searchquery.Not:
		child := buildCond(n.Child, target)
		if child.sql == "" {
			return sqlCond{sql: "1=1"}
		}
		return sqlCond{sql: "(NOT (" + child.sql + "))", args: child.args}
	default:
		return sqlCond{sql: "0=1"}
	}
}

func termCond(term *searchquery.Term, target string) sqlCond {
	columns := columnsForField(term.Field, target)
	if len(columns) == 0 {
		return sqlCond{sql: "0=1"}
	}
	if term.Wildcard && term.Value == "*" {
		parts := make([]string, 0, len(columns))
		for _, column := range columns {
			parts = append(parts, "NULLIF("+column+", '') IS NOT NULL")
		}
		return sqlCond{sql: "(" + strings.Join(parts, " OR ") + ")"}
	}

	pattern := "%" + strings.ToLower(term.Value) + "%"
	if term.Wildcard {
		pattern = strings.ToLower(strings.ReplaceAll(term.Value, "*", "%"))
	}
	parts := make([]string, 0, len(columns))
	args := make([]any, 0, len(columns))
	for _, column := range columns {
		parts = append(parts, "lower(COALESCE("+column+", '')) LIKE ?")
		args = append(args, pattern)
	}
	return sqlCond{sql: "(" + strings.Join(parts, " OR ") + ")", args: args}
}

func columnsForField(field, target string) []string {
	field = normalizeSessionSearchField(field)
	if field == "" {
		if target == "session" {
			return []string{"s.title", "s.summary", "s.project_path", "s.source_path", "s.external_id", "s.status", "s.trace_id", "s.conversation_id", "a.type"}
		}
		return []string{"e.content", "e.tool_name", "e.tool_output", "e.tool_input_json", "e.role", "e.kind", "e.event_name", "s.title", "s.project_path", "a.type"}
	}
	switch field {
	case "agent":
		return []string{"a.type", "s.agent_id"}
	case "title":
		return []string{"s.title"}
	case "content":
		if target == "session" {
			return []string{"s.title", "s.summary"}
		}
		return []string{"e.content", "e.tool_output", "e.tool_input_json"}
	case "tool_name":
		if target == "event" {
			return []string{"e.tool_name"}
		}
	case "kind":
		if target == "event" {
			return []string{"e.kind"}
		}
		return []string{"s.spawn_kind", "s.status"}
	case "role":
		if target == "event" {
			return []string{"e.role"}
		}
	case "project":
		return []string{"s.project_path"}
	case "session_id":
		return []string{"s.id", "s.external_id"}
	case "external_id":
		return []string{"s.external_id"}
	case "status":
		return []string{"s.status"}
	case "source_path":
		return []string{"s.source_path"}
	case "trace_id":
		if target == "event" {
			return []string{"e.trace_id", "s.trace_id"}
		}
		return []string{"s.trace_id"}
	case "span_id":
		if target == "event" {
			return []string{"e.span_id"}
		}
	case "parent_span_id":
		if target == "event" {
			return []string{"e.parent_span_id"}
		}
	case "event_name":
		if target == "event" {
			return []string{"e.event_name"}
		}
	case "conversation_id":
		return []string{"s.conversation_id"}
	case "spawn_kind":
		return []string{"s.spawn_kind"}
	}
	return []string{}
}

func normalizeSessionSearchField(field string) string {
	switch strings.ToLower(strings.TrimSpace(field)) {
	case "", "all":
		return ""
	case "source":
		return "agent"
	case "text":
		return "content"
	case "tool", "toolname":
		return "tool_name"
	case "event_type", "type":
		return "kind"
	case "project_path", "cwd":
		return "project"
	case "session", "sessionid":
		return "session_id"
	case "path":
		return "source_path"
	default:
		return strings.ToLower(strings.TrimSpace(field))
	}
}

func valueQueries(field string) []string {
	switch normalizeSessionSearchField(field) {
	case "agent":
		return []string{
			`SELECT a.type AS value FROM sessions s LEFT JOIN agents a ON s.agent_id = a.id`,
			`SELECT a.type AS value FROM session_events e LEFT JOIN agents a ON e.agent_id = a.id`,
		}
	case "tool_name":
		return []string{`SELECT e.tool_name AS value FROM session_events e`}
	case "kind":
		return []string{
			`SELECT e.kind AS value FROM session_events e`,
			`SELECT s.spawn_kind AS value FROM sessions s`,
		}
	case "role":
		return []string{`SELECT e.role AS value FROM session_events e`}
	case "project":
		return []string{`SELECT s.project_path AS value FROM sessions s`}
	case "session_id":
		return []string{
			`SELECT s.id AS value FROM sessions s`,
			`SELECT s.external_id AS value FROM sessions s`,
		}
	case "external_id":
		return []string{`SELECT s.external_id AS value FROM sessions s`}
	case "status":
		return []string{`SELECT s.status AS value FROM sessions s`}
	case "source_path":
		return []string{`SELECT s.source_path AS value FROM sessions s`}
	case "trace_id":
		return []string{
			`SELECT s.trace_id AS value FROM sessions s`,
			`SELECT e.trace_id AS value FROM session_events e`,
		}
	case "span_id":
		return []string{`SELECT e.span_id AS value FROM session_events e`}
	case "parent_span_id":
		return []string{`SELECT e.parent_span_id AS value FROM session_events e`}
	case "event_name":
		return []string{`SELECT e.event_name AS value FROM session_events e`}
	case "conversation_id":
		return []string{`SELECT s.conversation_id AS value FROM sessions s`}
	case "spawn_kind":
		return []string{`SELECT s.spawn_kind AS value FROM sessions s`}
	default:
		return nil
	}
}

func nullStringValue(v sql.NullString) string {
	if v.Valid {
		return v.String
	}
	return ""
}
