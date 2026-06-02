package claude

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/nathanmauro/agent-observatory/internal/models"
	"github.com/nathanmauro/agent-observatory/internal/sources"
)

// claude-v4 reclaims native lineage (uuid/parentUuid -> span/parent_span) and switches
// event ids from random uuids to deterministic offset-addressed ids. The version bump
// forces a full reparse so the new columns backfill (see indexer delete-before-reparse).
const ParserVersion = "claude-v4"

type rawRecord struct {
	Type        string          `json:"type"`
	SessionID   string          `json:"sessionId"`
	UUID        string          `json:"uuid"`
	ParentUUID  json.RawMessage `json:"parentUuid"`
	Timestamp   string          `json:"timestamp"`
	Message     json.RawMessage `json:"message"`
	AITitle     string          `json:"aiTitle"`
	IsSidechain bool            `json:"isSidechain"`
	Cwd         string          `json:"cwd"`
	Version     string          `json:"version"`
	GitBranch   string          `json:"gitBranch"`
}

type messageEnvelope struct {
	Role       string          `json:"role"`
	Content    json.RawMessage `json:"content"`
	Model      string          `json:"model"`
	Usage      json.RawMessage `json:"usage"`
	StopReason *string         `json:"stop_reason"`
}

type contentBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	Name      string          `json:"name"`
	ID        string          `json:"id"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
}

func ParseSession(r io.Reader, agentID string, sourcePath string, startOffset int64) (*sources.ParseResult, error) {
	result := &sources.ParseResult{
		OffsetBytes: startOffset,
	}

	if startOffset > 0 {
		if seeker, ok := r.(io.Seeker); ok {
			if _, err := seeker.Seek(startOffset, io.SeekStart); err != nil {
				return nil, fmt.Errorf("seek to offset %d: %w", startOffset, err)
			}
		} else {
			if _, err := io.CopyN(io.Discard, r, startOffset); err != nil {
				return nil, fmt.Errorf("skip to offset %d: %w", startOffset, err)
			}
		}
	}

	reader := bufio.NewReaderSize(r, 1024*1024)

	seq := 0
	if startOffset > 0 {
		seq = -1 // incremental events are renumbered by the indexer past the existing max
	}
	var firstUserMsg string

	for {
		// lineStart is the absolute byte offset of this line's first byte. OffsetBytes is
		// seeded to startOffset, so it stays absolute on incremental parses; advancing by
		// len(chunk) (delimiter included when present) keeps it exact even when the final
		// line lacks a trailing newline.
		lineStart := result.OffsetBytes
		chunk, readErr := reader.ReadBytes('\n')
		result.OffsetBytes += int64(len(chunk))
		line := trimLineEnd(chunk)

		// A real (non-EOF) read error must propagate, not be mistaken for end-of-input —
		// otherwise the tail is silently dropped and the indexer commits the advanced
		// offset, permanently skipping it. io.EOF is the normal terminal case.
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return result, fmt.Errorf("read %s: %w", sourcePath, readErr)
		}

		if len(line) == 0 {
			if readErr != nil {
				break
			}
			continue
		}

		var rec rawRecord
		if err := json.Unmarshal(line, &rec); err != nil {
			if readErr != nil {
				break
			}
			continue
		}

		if result.SessionID == "" && rec.SessionID != "" {
			result.SessionID = rec.SessionID
		}

		ts := parseTimestamp(rec.Timestamp)
		if !ts.IsZero() {
			if result.StartedAt.IsZero() || ts.Before(result.StartedAt) {
				result.StartedAt = ts
			}
			if ts.After(result.UpdatedAt) {
				result.UpdatedAt = ts
			}
		}

		lineHash := hashLine(line)

		switch rec.Type {
		case "ai-title":
			if rec.AITitle != "" {
				result.Title = sources.ProviderTitle(rec.AITitle)
			}

		case "user", "assistant":
			if rec.Message == nil {
				continue
			}
			var msg messageEnvelope
			if err := json.Unmarshal(rec.Message, &msg); err != nil {
				continue
			}

			role := msg.Role
			if role == "" {
				role = rec.Type
			}
			if role == "user" {
				result.UserMsgCount++
			}

			events := extractEvents(msg, role, rec, agentID, lineHash, ts, sourcePath, lineStart)
			if role == "user" && firstUserMsg == "" {
				for _, ev := range events {
					if ev.Kind == models.EventMessage && strings.TrimSpace(ev.Content) != "" {
						firstUserMsg = ev.Content
						break
					}
				}
			}
			for i := range events {
				seq++
				events[i].Sequence = seq
			}
			result.Events = append(result.Events, events...)

		case "system":
			seq++
			result.Events = append(result.Events, models.SessionEvent{
				ID:           sources.EventID(agentID, sourcePath, lineStart, 0),
				AgentID:      agentID,
				Sequence:     seq,
				Timestamp:    ts,
				Role:         "system",
				Kind:         models.EventSystem,
				Content:      truncate(string(line), 10000),
				ContentHash:  lineHash,
				TraceID:      claudeTraceID(rec.SessionID),
				SpanID:       claudeSpanID(rec.SessionID, rec.UUID),
				ParentSpanID: claudeSpanID(rec.SessionID, parentUUID(rec.ParentUUID)),
				EventName:    sources.EventName(models.EventSystem, "system"),
			})
		}

		if readErr != nil {
			break
		}
	}
	if result.Title == "" && firstUserMsg != "" {
		result.Title = sources.PromptTitle(firstUserMsg)
	}

	return result, nil
}

func extractEvents(msg messageEnvelope, role string, rec rawRecord, agentID, lineHash string, ts time.Time, sourcePath string, lineStart int64) []models.SessionEvent {
	var blocks []contentBlock
	if len(msg.Content) > 0 && msg.Content[0] == '[' {
		if err := json.Unmarshal(msg.Content, &blocks); err != nil {
			return nil
		}
	} else if len(msg.Content) > 0 && msg.Content[0] == '"' {
		var text string
		if err := json.Unmarshal(msg.Content, &text); err != nil {
			return nil
		}
		blocks = []contentBlock{{Type: "text", Text: text}}
	} else {
		return nil
	}

	// All content blocks of one message line share the message's span (Claude's native
	// span unit is the message keyed by uuid); event ids stay distinct per block index.
	// This is the OTel span:log-records = 1:N relationship.
	traceID := claudeTraceID(rec.SessionID)
	spanID := claudeSpanID(rec.SessionID, rec.UUID)
	parentSpanID := claudeSpanID(rec.SessionID, parentUUID(rec.ParentUUID))

	var events []models.SessionEvent
	for i, block := range blocks {
		blockHash := fmt.Sprintf("%s:%d", lineHash, i)
		ev := models.SessionEvent{
			ID:           sources.EventID(agentID, sourcePath, lineStart, i),
			AgentID:      agentID,
			Timestamp:    ts,
			Role:         role,
			ContentHash:  blockHash,
			TraceID:      traceID,
			SpanID:       spanID,
			ParentSpanID: parentSpanID,
		}

		if rec.IsSidechain {
			ev.FilesJSON = `{"sidechain":true}`
		}

		switch block.Type {
		case "text":
			ev.Kind = models.EventMessage
			ev.Content = block.Text
		case "thinking":
			ev.Kind = models.EventThinking
			ev.Content = block.Thinking
		case "tool_use":
			ev.Kind = models.EventToolUse
			ev.ToolName = block.Name
			if block.Input != nil {
				ev.ToolInputJSON = truncate(string(block.Input), 50000)
			}
		case "tool_result":
			ev.Kind = models.EventToolResult
			ev.ToolName = block.ToolUseID
			ev.ToolOutput = extractToolResultContent(block.Content)
		default:
			continue
		}

		ev.EventName = sources.EventName(ev.Kind, role)
		events = append(events, ev)
	}

	return events
}

// claudeTraceID / claudeSpanID derive correlation ids from Claude's native lineage.
// rec.SessionID is present on every record (not just the first line), so these are
// stable even on incremental parses. Empty inputs yield "" (no native span).
func claudeTraceID(sessionID string) string {
	if sessionID == "" {
		return ""
	}
	return "claude:" + sessionID
}

func claudeSpanID(sessionID, uuid string) string {
	if sessionID == "" || uuid == "" {
		return ""
	}
	return "claude:" + sessionID + ":" + uuid
}

// parentUUID decodes the parentUuid RawMessage: a JSON string is the parent's uuid;
// a missing field, JSON null, or non-string is treated as "no parent" (root).
func parentUUID(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	return ""
}

// trimLineEnd strips a single trailing newline (and an optional preceding CR) from a
// line read with bufio.Reader.ReadBytes, without disturbing byte-offset accounting.
func trimLineEnd(b []byte) []byte {
	b = bytes.TrimSuffix(b, []byte("\n"))
	b = bytes.TrimSuffix(b, []byte("\r"))
	return b
}

func extractToolResultContent(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	if raw[0] == '"' {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			return truncate(s, 50000)
		}
	}
	if raw[0] == '[' {
		var blocks []contentBlock
		if json.Unmarshal(raw, &blocks) == nil {
			var parts []string
			for _, b := range blocks {
				if b.Text != "" {
					parts = append(parts, b.Text)
				}
			}
			return truncate(strings.Join(parts, "\n"), 50000)
		}
	}
	return truncate(string(raw), 50000)
}

func parseTimestamp(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		t, _ = time.Parse(time.RFC3339, s)
	}
	return t
}

func hashLine(line []byte) string {
	h := sha256.Sum256(line)
	return fmt.Sprintf("%x", h[:16])
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max]
}
