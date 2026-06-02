package codex

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"time"

	"github.com/nathanmauro/agent-observatory/internal/models"
	"github.com/nathanmauro/agent-observatory/internal/sources"
)

// codex-v5 reclaims native tool-call lineage (call_id -> shared tool span) and switches
// event ids from random uuids to deterministic offset-addressed ids. The version bump
// forces a full reparse so the new columns backfill (see indexer delete-before-reparse).
const ParserVersion = "codex-v5"

type rawRecord struct {
	Timestamp string          `json:"timestamp"`
	Type      string          `json:"type"`
	Payload   json.RawMessage `json:"payload"`
}

type sessionMeta struct {
	ID         string `json:"id"`
	Cwd        string `json:"cwd"`
	Originator string `json:"originator"`
	CLIVersion string `json:"cli_version"`
	Source     string `json:"source"`
}

type eventMsg struct {
	Type    string `json:"type"`
	Message string `json:"message"`
	Phase   string `json:"phase"`
}

type responseItem struct {
	Type    string          `json:"type"`
	Role    string          `json:"role"`
	Name    string          `json:"name"`
	CallID  string          `json:"call_id"`
	Content json.RawMessage `json:"content"`
	Output  string          `json:"output"`
}

type contentBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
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
	var projectPath string
	var firstUserMsg string

	for {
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
		case "session_meta":
			var meta sessionMeta
			if json.Unmarshal(rec.Payload, &meta) == nil {
				if result.SessionID == "" && meta.ID != "" {
					result.SessionID = meta.ID
				}
				if meta.Cwd != "" {
					projectPath = meta.Cwd
				}
			}

		case "event_msg":
			var msg eventMsg
			if json.Unmarshal(rec.Payload, &msg) == nil {
				switch msg.Type {
				case "user_message":
					result.UserMsgCount++
					if firstUserMsg == "" && msg.Message != "" {
						firstUserMsg = msg.Message
					}
					seq++
					result.Events = append(result.Events, models.SessionEvent{
						ID:          sources.EventID(agentID, sourcePath, lineStart, 0),
						AgentID:     agentID,
						Sequence:    seq,
						Timestamp:   ts,
						Role:        "user",
						Kind:        models.EventMessage,
						Content:     truncate(msg.Message, 10000),
						ContentHash: lineHash,
						TraceID:     codexTraceID(result.SessionID),
						SpanID:      codexItemSpanID(result.SessionID, lineStart),
						EventName:   sources.EventName(models.EventMessage, "user"),
					})
				case "agent_message":
					seq++
					result.Events = append(result.Events, models.SessionEvent{
						ID:          sources.EventID(agentID, sourcePath, lineStart, 0),
						AgentID:     agentID,
						Sequence:    seq,
						Timestamp:   ts,
						Role:        "assistant",
						Kind:        models.EventMessage,
						Content:     truncate(msg.Message, 10000),
						ContentHash: lineHash,
						TraceID:     codexTraceID(result.SessionID),
						SpanID:      codexItemSpanID(result.SessionID, lineStart),
						EventName:   sources.EventName(models.EventMessage, "assistant"),
					})
				case "task_started":
					seq++
					result.Events = append(result.Events, models.SessionEvent{
						ID:          sources.EventID(agentID, sourcePath, lineStart, 0),
						AgentID:     agentID,
						Sequence:    seq,
						Timestamp:   ts,
						Role:        "system",
						Kind:        models.EventMeta,
						Content:     "task_started",
						ContentHash: lineHash,
						TraceID:     codexTraceID(result.SessionID),
						SpanID:      codexItemSpanID(result.SessionID, lineStart),
						EventName:   sources.EventName(models.EventMeta, "system"),
					})
				case "task_complete":
					seq++
					result.Events = append(result.Events, models.SessionEvent{
						ID:          sources.EventID(agentID, sourcePath, lineStart, 0),
						AgentID:     agentID,
						Sequence:    seq,
						Timestamp:   ts,
						Role:        "system",
						Kind:        models.EventMeta,
						Content:     "task_complete",
						ContentHash: lineHash,
						TraceID:     codexTraceID(result.SessionID),
						SpanID:      codexItemSpanID(result.SessionID, lineStart),
						EventName:   sources.EventName(models.EventMeta, "system"),
					})
				}
			}

		case "response_item":
			var item responseItem
			if json.Unmarshal(rec.Payload, &item) == nil {
				switch item.Type {
				case "message":
					text := extractResponseText(item.Content)
					if text != "" {
						seq++
						role := roleOrDefault(item.Role, "assistant")
						result.Events = append(result.Events, models.SessionEvent{
							ID:          sources.EventID(agentID, sourcePath, lineStart, 0),
							AgentID:     agentID,
							Sequence:    seq,
							Timestamp:   ts,
							Role:        role,
							Kind:        models.EventMessage,
							Content:     truncate(text, 10000),
							ContentHash: lineHash,
							TraceID:     codexTraceID(result.SessionID),
							SpanID:      codexItemSpanID(result.SessionID, lineStart),
							EventName:   sources.EventName(models.EventMessage, role),
						})
					}
				case "function_call":
					// Pair the call with its output via call_id: both get the same tool span.
					seq++
					result.Events = append(result.Events, models.SessionEvent{
						ID:            sources.EventID(agentID, sourcePath, lineStart, 0),
						AgentID:       agentID,
						Sequence:      seq,
						Timestamp:     ts,
						Role:          "assistant",
						Kind:          models.EventToolUse,
						ToolName:      item.Name,
						ToolInputJSON: truncate(string(item.Content), 50000),
						ContentHash:   fmt.Sprintf("%s:fc", lineHash),
						TraceID:       codexTraceID(result.SessionID),
						SpanID:        codexToolSpanID(result.SessionID, item.CallID, lineStart),
						EventName:     sources.EventName(models.EventToolUse, "assistant"),
					})
				case "function_call_output":
					seq++
					result.Events = append(result.Events, models.SessionEvent{
						ID:          sources.EventID(agentID, sourcePath, lineStart, 0),
						AgentID:     agentID,
						Sequence:    seq,
						Timestamp:   ts,
						Role:        "tool",
						Kind:        models.EventToolResult,
						ToolName:    item.CallID,
						ToolOutput:  truncate(item.Output, 50000),
						ContentHash: fmt.Sprintf("%s:fco", lineHash),
						TraceID:     codexTraceID(result.SessionID),
						SpanID:      codexToolSpanID(result.SessionID, item.CallID, lineStart),
						EventName:   sources.EventName(models.EventToolResult, "tool"),
					})
				case "reasoning":
					continue
				}
			}
		}

		if readErr != nil {
			break
		}
	}

	if projectPath != "" {
		result.ProjectPath = projectPath
	}
	if firstUserMsg != "" {
		result.Title = sources.PromptTitle(firstUserMsg)
	}

	return result, nil
}

func extractResponseText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	if raw[0] == '[' {
		var blocks []contentBlock
		if json.Unmarshal(raw, &blocks) == nil {
			for _, b := range blocks {
				if b.Type == "output_text" && b.Text != "" {
					return b.Text
				}
			}
		}
	}
	if raw[0] == '"' {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			return s
		}
	}
	return ""
}

func roleOrDefault(role, def string) string {
	if role == "" {
		return def
	}
	return role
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

func codexTraceID(sessionID string) string {
	if sessionID == "" {
		return ""
	}
	return "codex:" + sessionID
}

// codexItemSpanID names a non-tool span by its byte offset (Codex events carry no native
// span id). codexToolSpanID pairs a function_call with its function_call_output via
// call_id so they share one tool span; if call_id is absent it falls back to the offset
// so the span id stays unique and non-empty.
func codexItemSpanID(sessionID string, lineStart int64) string {
	if sessionID == "" {
		return ""
	}
	return "codex:" + sessionID + ":item:" + strconv.FormatInt(lineStart, 10)
}

func codexToolSpanID(sessionID, callID string, lineStart int64) string {
	if sessionID == "" {
		return ""
	}
	if callID == "" {
		return "codex:" + sessionID + ":item:" + strconv.FormatInt(lineStart, 10)
	}
	return "codex:" + sessionID + ":call:" + callID
}

func trimLineEnd(b []byte) []byte {
	b = bytes.TrimSuffix(b, []byte("\n"))
	b = bytes.TrimSuffix(b, []byte("\r"))
	return b
}
