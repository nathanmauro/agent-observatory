package db

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/nathanmauro/agent-observatory/internal/models"
)

var ErrGraphNodeNotFound = errors.New("graph node not found")

const graphRootID = "root"

func (d *DB) GraphRoot(ctx context.Context, limit int) (*models.GraphExpansion, error) {
	if limit <= 0 {
		limit = 50
	}

	agents, err := d.ListAgents(ctx)
	if err != nil {
		return nil, err
	}
	if len(agents) > limit {
		agents = agents[:limit]
	}

	root := models.GraphNode{
		ID:          graphRootID,
		Kind:        "root",
		Label:       "Agent Observatory",
		Subtitle:    "Read-only memory graph",
		HasChildren: len(agents) > 0,
	}
	children := make([]models.GraphChild, 0, len(agents))
	for _, agent := range agents {
		node := graphAgentNode(agent)
		children = append(children, graphChild(root.ID, node, "agent", 1))
	}
	return graphExpansion(root, children, ""), nil
}

func (d *DB) GraphChildren(ctx context.Context, id string, limit int, cursor string) (*models.GraphExpansion, error) {
	if id == "" {
		return nil, ErrGraphNodeNotFound
	}
	if limit <= 0 {
		limit = 50
	}

	if id == graphRootID {
		return d.GraphRoot(ctx, limit)
	}
	if target, ok := strings.CutPrefix(id, "agent:"); ok {
		return d.graphAgentChildren(ctx, target)
	}
	if rest, ok := strings.CutPrefix(id, "group:"); ok {
		parts := strings.SplitN(rest, ":", 2)
		if len(parts) != 2 {
			return nil, ErrGraphNodeNotFound
		}
		return d.graphGroupChildren(ctx, parts[0], parts[1], limit, cursor)
	}
	if target, ok := strings.CutPrefix(id, "memory:"); ok {
		return d.graphMemoryChildren(ctx, target, limit)
	}
	if target, ok := strings.CutPrefix(id, "session:"); ok {
		return d.graphSessionChildren(ctx, target, limit, cursor)
	}
	if encoded, ok := strings.CutPrefix(id, "topic:"); ok {
		return d.graphTopicChildren(ctx, encoded, limit, cursor)
	}
	return nil, ErrGraphNodeNotFound
}

func (d *DB) GraphSearch(ctx context.Context, query string, limit int) ([]models.GraphNode, error) {
	if limit <= 0 {
		limit = 20
	}

	ftsQuery := graphFTSQuery(query)
	var results []models.SearchResult
	var err error
	if ftsQuery != "" {
		results, err = d.Search(ctx, ftsQuery, limit*2)
		if err != nil {
			results = nil
		}
	}

	nodes := make([]models.GraphNode, 0, len(results))
	seen := make(map[string]bool)
	for _, result := range results {
		node := graphNodeFromSearchResult(result)
		if node.ID == "" || seen[node.ID] {
			continue
		}
		seen[node.ID] = true
		nodes = append(nodes, node)
		if len(nodes) >= limit {
			return nodes, nil
		}
	}

	if len(nodes) >= limit {
		return nodes, nil
	}

	fallback, fallbackErr := d.graphLikeSearch(ctx, query, limit-len(nodes), seen)
	if fallbackErr != nil && err != nil {
		return nil, err
	}
	if fallbackErr != nil {
		return nodes, nil
	}
	nodes = append(nodes, fallback...)
	return nodes, nil
}

func (d *DB) graphAgentChildren(ctx context.Context, agentID string) (*models.GraphExpansion, error) {
	agent, err := d.graphAgent(ctx, agentID)
	if err != nil {
		return nil, err
	}
	if agent == nil {
		return nil, ErrGraphNodeNotFound
	}

	root := graphAgentNode(*agent)
	memory := models.GraphNode{
		ID:          graphGroupID(agent.ID, "memory"),
		Kind:        "group",
		Label:       "Memory",
		Subtitle:    "CLAUDE.md, AGENTS.md, and local notes",
		AgentID:     agent.ID,
		AgentType:   string(agent.Type),
		TargetID:    "memory",
		HasChildren: true,
	}
	sessions := models.GraphNode{
		ID:          graphGroupID(agent.ID, "sessions"),
		Kind:        "group",
		Label:       "Sessions",
		Subtitle:    "Conversation history and event traces",
		AgentID:     agent.ID,
		AgentType:   string(agent.Type),
		TargetID:    "sessions",
		HasChildren: true,
	}

	children := []models.GraphChild{
		graphChild(root.ID, memory, "contains", 1),
		graphChild(root.ID, sessions, "contains", 1),
	}
	return graphExpansion(root, children, ""), nil
}

func (d *DB) graphGroupChildren(ctx context.Context, agentID, group string, limit int, cursor string) (*models.GraphExpansion, error) {
	agent, err := d.graphAgent(ctx, agentID)
	if err != nil {
		return nil, err
	}
	if agent == nil {
		return nil, ErrGraphNodeNotFound
	}

	switch group {
	case "memory":
		root := graphGroupNode(*agent, group)
		resp, err := d.ListMemoryDocs(ctx, agentID, "", "", limit, cursor)
		if err != nil {
			return nil, err
		}
		children := make([]models.GraphChild, 0, len(resp.Data))
		for _, doc := range resp.Data {
			children = append(children, graphChild(root.ID, graphMemoryNode(doc), "contains", 1))
		}
		return graphExpansion(root, children, resp.NextCursor), nil
	case "sessions":
		root := graphGroupNode(*agent, group)
		resp, err := d.ListSessions(ctx, agentID, "", "", limit, cursor)
		if err != nil {
			return nil, err
		}
		children := make([]models.GraphChild, 0, len(resp.Data))
		for _, session := range resp.Data {
			children = append(children, graphChild(root.ID, graphSessionNode(session, ""), "contains", 1))
		}
		return graphExpansion(root, children, resp.NextCursor), nil
	default:
		return nil, ErrGraphNodeNotFound
	}
}

func (d *DB) graphMemoryChildren(ctx context.Context, docID string, limit int) (*models.GraphExpansion, error) {
	doc, err := d.GetMemoryDoc(ctx, docID)
	if err != nil {
		return nil, err
	}
	if doc == nil {
		return nil, ErrGraphNodeNotFound
	}

	root := graphMemoryNode(*doc)
	children := make([]models.GraphChild, 0, limit)
	for _, heading := range graphHeadings(doc.Content, limit) {
		node := graphTopicNode(heading, "Heading in "+doc.Title)
		children = append(children, graphChild(root.ID, node, "heading", 1))
		if len(children) >= limit {
			return graphExpansion(root, children, ""), nil
		}
	}

	sessions, err := d.graphRelatedSessions(ctx, *doc, limit-len(children))
	if err != nil {
		return nil, err
	}
	for _, session := range sessions {
		node := graphSessionNode(session, "")
		children = append(children, graphChild(root.ID, node, "related", 0.7))
		if len(children) >= limit {
			break
		}
	}

	return graphExpansion(root, children, ""), nil
}

func (d *DB) graphSessionChildren(ctx context.Context, sessionID string, limit int, cursor string) (*models.GraphExpansion, error) {
	session, err := d.GetSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if session == nil {
		return nil, ErrGraphNodeNotFound
	}

	root := graphSessionNode(*session, "")
	resp, err := d.GetSessionEvents(ctx, sessionID, limit, cursor)
	if err != nil {
		return nil, err
	}
	children := make([]models.GraphChild, 0, len(resp.Data))
	for _, event := range resp.Data {
		children = append(children, graphChild(root.ID, graphEventNode(event), "event", 1))
	}
	return graphExpansion(root, children, resp.NextCursor), nil
}

func (d *DB) graphTopicChildren(ctx context.Context, encoded string, limit int, cursor string) (*models.GraphExpansion, error) {
	label, err := graphDecodeTopic(encoded)
	if err != nil || label == "" {
		return nil, ErrGraphNodeNotFound
	}
	root := graphTopicNode(label, "Memory docs containing this heading or phrase")

	resp, err := d.graphMemoryDocsLike(ctx, label, limit, cursor)
	if err != nil {
		return nil, err
	}
	children := make([]models.GraphChild, 0, len(resp.Data))
	for _, doc := range resp.Data {
		children = append(children, graphChild(root.ID, graphMemoryNode(doc), "mentioned_in", 1))
	}
	return graphExpansion(root, children, resp.NextCursor), nil
}

func (d *DB) graphAgent(ctx context.Context, id string) (*models.Agent, error) {
	row := d.sql.QueryRowContext(ctx, `SELECT id, type, name, root_path, enabled, metadata_json, created_at, updated_at FROM agents WHERE id = ?`, id)
	var agent models.Agent
	var enabled int
	var createdStr, updatedStr string
	err := row.Scan(&agent.ID, &agent.Type, &agent.Name, &agent.RootPath, &enabled, &agent.MetadataJSON, &createdStr, &updatedStr)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	agent.Enabled = enabled != 0
	agent.CreatedAt, _ = time.Parse(time.RFC3339, createdStr)
	agent.UpdatedAt, _ = time.Parse(time.RFC3339, updatedStr)
	return &agent, nil
}

func (d *DB) graphRelatedSessions(ctx context.Context, doc models.MemoryDoc, limit int) ([]models.Session, error) {
	if limit <= 0 {
		return nil, nil
	}

	resp, err := d.ListSessions(ctx, doc.AgentID, "", "", 200, "")
	if err != nil {
		return nil, err
	}

	content := doc.Content + "\n" + doc.ProjectPath + "\n" + doc.SourcePath
	seen := make(map[string]bool)
	var sessions []models.Session
	for _, session := range resp.Data {
		if graphSessionMatchesMemory(content, doc.ProjectPath, session) {
			sessions = append(sessions, session)
			seen[session.ID] = true
			if len(sessions) >= limit {
				return sessions, nil
			}
		}
	}

	if doc.ProjectPath == "" {
		return sessions, nil
	}

	projectResp, err := d.ListSessions(ctx, doc.AgentID, doc.ProjectPath, "", limit, "")
	if err != nil {
		return nil, err
	}
	for _, session := range projectResp.Data {
		if seen[session.ID] {
			continue
		}
		sessions = append(sessions, session)
		if len(sessions) >= limit {
			break
		}
	}
	return sessions, nil
}

func (d *DB) graphMemoryDocsLike(ctx context.Context, phrase string, limit int, cursor string) (*models.PagedResponse[models.MemoryDoc], error) {
	if limit <= 0 {
		limit = 50
	}

	q := `SELECT id, agent_id, source_path, project_path, title, content, size_bytes, mtime, checksum, metadata_json
		FROM memory_docs
		WHERE (title LIKE ? OR content LIKE ?)`
	args := []any{"%" + phrase + "%", "%" + phrase + "%"}
	if cursor != "" {
		q += " AND mtime < ?"
		args = append(args, cursor)
	}
	q += " ORDER BY mtime DESC LIMIT ?"
	args = append(args, limit+1)

	rows, err := d.sql.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var docs []models.MemoryDoc
	for rows.Next() {
		var doc models.MemoryDoc
		var mtimeStr string
		if err := rows.Scan(
			&doc.ID, &doc.AgentID, &doc.SourcePath, &doc.ProjectPath,
			&doc.Title, &doc.Content, &doc.SizeBytes, &mtimeStr,
			&doc.Checksum, &doc.MetadataJSON,
		); err != nil {
			return nil, err
		}
		doc.Mtime, _ = time.Parse(time.RFC3339, mtimeStr)
		docs = append(docs, doc)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	resp := &models.PagedResponse[models.MemoryDoc]{Data: docs}
	if len(docs) > limit {
		resp.Data = docs[:limit]
		resp.NextCursor = docs[limit-1].Mtime.Format(time.RFC3339)
	}
	return resp, nil
}

func (d *DB) graphLikeSearch(ctx context.Context, query string, limit int, seen map[string]bool) ([]models.GraphNode, error) {
	if limit <= 0 || strings.TrimSpace(query) == "" {
		return nil, nil
	}

	like := "%" + strings.TrimSpace(query) + "%"
	rows, err := d.sql.QueryContext(ctx, `SELECT id, agent_id, source_path, project_path, title, content, size_bytes, mtime, checksum, metadata_json
		FROM memory_docs
		WHERE title LIKE ? OR content LIKE ? OR source_path LIKE ?
		ORDER BY mtime DESC
		LIMIT ?`, like, like, like, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	nodes := make([]models.GraphNode, 0, limit)
	for rows.Next() {
		var doc models.MemoryDoc
		var mtimeStr string
		if err := rows.Scan(
			&doc.ID, &doc.AgentID, &doc.SourcePath, &doc.ProjectPath,
			&doc.Title, &doc.Content, &doc.SizeBytes, &mtimeStr,
			&doc.Checksum, &doc.MetadataJSON,
		); err != nil {
			return nil, err
		}
		doc.Mtime, _ = time.Parse(time.RFC3339, mtimeStr)
		node := graphMemoryNode(doc)
		if seen[node.ID] {
			continue
		}
		seen[node.ID] = true
		nodes = append(nodes, node)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return nodes, nil
}

func graphExpansion(root models.GraphNode, children []models.GraphChild, nextCursor string) *models.GraphExpansion {
	if children == nil {
		children = []models.GraphChild{}
	}
	root.HasChildren = len(children) > 0 || root.HasChildren
	return &models.GraphExpansion{
		Root:       root,
		Children:   children,
		NextCursor: nextCursor,
	}
}

func graphChild(from string, node models.GraphNode, relation string, weight float64) models.GraphChild {
	return models.GraphChild{
		Node: node,
		Edge: models.GraphEdge{
			From:     from,
			To:       node.ID,
			Relation: relation,
			Weight:   weight,
		},
	}
}

func graphAgentNode(agent models.Agent) models.GraphNode {
	label := agent.Name
	if label == "" {
		label = agent.ID
	}
	return models.GraphNode{
		ID:          "agent:" + agent.ID,
		Kind:        "agent",
		Label:       label,
		Subtitle:    string(agent.Type),
		AgentID:     agent.ID,
		AgentType:   string(agent.Type),
		SourcePath:  agent.RootPath,
		TargetID:    agent.ID,
		UpdatedAt:   agent.UpdatedAt.Format(time.RFC3339),
		HasChildren: true,
	}
}

func graphGroupNode(agent models.Agent, group string) models.GraphNode {
	label := "Memory"
	subtitle := "CLAUDE.md, AGENTS.md, and local notes"
	if group == "sessions" {
		label = "Sessions"
		subtitle = "Conversation history and event traces"
	}
	return models.GraphNode{
		ID:          graphGroupID(agent.ID, group),
		Kind:        "group",
		Label:       label,
		Subtitle:    subtitle,
		AgentID:     agent.ID,
		AgentType:   string(agent.Type),
		TargetID:    group,
		HasChildren: true,
	}
}

func graphGroupID(agentID, group string) string {
	return "group:" + agentID + ":" + group
}

func graphMemoryNode(doc models.MemoryDoc) models.GraphNode {
	label := doc.Title
	if label == "" {
		label = filepath.Base(doc.SourcePath)
	}
	subtitle := doc.ProjectPath
	if subtitle == "" {
		subtitle = doc.SourcePath
	}
	return models.GraphNode{
		ID:          "memory:" + doc.ID,
		Kind:        "memory",
		Label:       label,
		Subtitle:    subtitle,
		Preview:     graphPreview(doc.Content, 180),
		AgentID:     doc.AgentID,
		SourcePath:  doc.SourcePath,
		TargetID:    doc.ID,
		UpdatedAt:   doc.Mtime.Format(time.RFC3339),
		HasChildren: strings.TrimSpace(doc.Content) != "",
	}
}

func graphSessionNode(session models.Session, preview string) models.GraphNode {
	label := session.Title
	if label == "" {
		label = session.ExternalID
	}
	if label == "" {
		label = filepath.Base(session.SourcePath)
	}
	if label == "" {
		label = session.ID
	}
	if preview == "" {
		preview = session.Summary
	}
	return models.GraphNode{
		ID:          "session:" + session.ID,
		Kind:        "session",
		Label:       label,
		Subtitle:    session.ProjectPath,
		Preview:     graphPreview(preview, 180),
		AgentID:     session.AgentID,
		SourcePath:  session.SourcePath,
		TargetID:    session.ID,
		UpdatedAt:   session.UpdatedAt.Format(time.RFC3339),
		HasChildren: session.MessageCount > 0,
	}
}

func graphEventNode(event models.SessionEvent) models.GraphNode {
	label := string(event.Kind)
	if event.ToolName != "" {
		label = event.ToolName
	}
	if event.Role != "" {
		label = event.Role + " " + label
	}
	preview := event.Content
	if preview == "" {
		preview = event.ToolOutput
	}
	return models.GraphNode{
		ID:          "event:" + event.ID,
		Kind:        "event",
		Label:       label,
		Subtitle:    event.Timestamp.Format(time.RFC3339),
		Preview:     graphPreview(preview, 180),
		AgentID:     event.AgentID,
		TargetID:    event.ID,
		UpdatedAt:   event.Timestamp.Format(time.RFC3339),
		HasChildren: false,
	}
}

func graphTopicNode(label, subtitle string) models.GraphNode {
	return models.GraphNode{
		ID:          "topic:" + graphEncodeTopic(label),
		Kind:        "topic",
		Label:       label,
		Subtitle:    subtitle,
		TargetID:    label,
		HasChildren: true,
	}
}

func graphNodeFromSearchResult(result models.SearchResult) models.GraphNode {
	switch result.Type {
	case "memory":
		label := result.Title
		if label == "" {
			label = filepath.Base(result.Path)
		}
		subtitle := result.Project
		if subtitle == "" {
			subtitle = result.Path
		}
		return models.GraphNode{
			ID:          "memory:" + result.ID,
			Kind:        "memory",
			Label:       label,
			Subtitle:    subtitle,
			SourcePath:  result.Path,
			TargetID:    result.ID,
			AgentType:   result.AgentType,
			UpdatedAt:   result.Timestamp,
			HasChildren: true,
		}
	case "session", "event":
		label := result.Title
		if label == "" {
			label = "Session match"
		}
		return models.GraphNode{
			ID:          "session:" + result.ID,
			Kind:        "session",
			Label:       label,
			Subtitle:    result.Project,
			Preview:     graphPreview(result.Snippet, 180),
			TargetID:    result.ID,
			AgentType:   result.AgentType,
			UpdatedAt:   result.Timestamp,
			HasChildren: true,
		}
	default:
		return models.GraphNode{}
	}
}

func graphHeadings(content string, limit int) []string {
	if limit <= 0 {
		return nil
	}
	seen := make(map[string]bool)
	var headings []string
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "#") {
			continue
		}
		heading := strings.TrimSpace(strings.TrimLeft(trimmed, "#"))
		if heading == "" || seen[strings.ToLower(heading)] {
			continue
		}
		seen[strings.ToLower(heading)] = true
		headings = append(headings, heading)
		if len(headings) >= limit {
			break
		}
	}
	return headings
}

func graphSessionMatchesMemory(content, projectPath string, session models.Session) bool {
	if session.ID != "" && strings.Contains(content, session.ID) {
		return true
	}
	if session.ExternalID != "" && strings.Contains(content, session.ExternalID) {
		return true
	}
	if session.SourcePath != "" && strings.Contains(content, session.SourcePath) {
		return true
	}
	if session.ProjectPath != "" && strings.Contains(content, session.ProjectPath) {
		return true
	}
	return projectPath != "" && projectPath == session.ProjectPath
}

var graphTokenRE = regexp.MustCompile(`[A-Za-z0-9_]+`)

func graphFTSQuery(query string) string {
	terms := graphTokenRE.FindAllString(query, 8)
	if len(terms) == 0 {
		return ""
	}
	return strings.Join(terms, " ")
}

func graphPreview(content string, maxRunes int) string {
	content = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return ' '
		}
		return r
	}, content))
	if maxRunes <= 0 || len([]rune(content)) <= maxRunes {
		return content
	}
	runes := []rune(content)
	return strings.TrimSpace(string(runes[:maxRunes])) + "..."
}

func graphEncodeTopic(label string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(label))
}

func graphDecodeTopic(encoded string) (string, error) {
	bytes, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return "", err
	}
	return string(bytes), nil
}
