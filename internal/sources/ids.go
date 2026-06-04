package sources

import (
	"crypto/sha256"
	"fmt"
	"strconv"

	"github.com/nathanmauro/agent-observatory/internal/models"
)

// EventID derives a stable, content-position-addressed id for a parsed event:
// sha256("event:v1:" + agent + ":" + source + ":" + lineStart + ":" + blockIdx).
// It depends only on the file path and the byte offset of the line plus the
// content-block index, so a full reparse from offset 0 reproduces the exact same
// ids — which is what makes re-ingest idempotent and keeps span/lineage joins
// stable. (Replaces the previous random uuid.New() ids; see Codex correction #6.)
func EventID(agentID, sourcePath string, lineStart int64, blockIdx int) string {
	seed := "event:v1:" + agentID + ":" + sourcePath + ":" +
		strconv.FormatInt(lineStart, 10) + ":" + strconv.Itoa(blockIdx)
	h := sha256.Sum256([]byte(seed))
	return fmt.Sprintf("%x", h[:16])
}

// EventName maps a parsed event to an OTel GenAI semantic-conventions event name.
// Keeping the vocabulary OTel-aligned is forward-compatible with Tempo/Jaeger at
// zero cost; unknown shapes return "" and are parked rather than guessed.
func EventName(kind models.EventKind, role string) string {
	switch kind {
	case models.EventMessage:
		switch role {
		case "user":
			return "gen_ai.user.message"
		case "assistant":
			return "gen_ai.assistant.message"
		case "system":
			return "gen_ai.system.message"
		default:
			return "gen_ai.choice"
		}
	case models.EventThinking:
		return "gen_ai.assistant.reasoning"
	case models.EventToolUse:
		return "gen_ai.tool.call"
	case models.EventToolResult:
		return "gen_ai.tool.message"
	case models.EventSystem:
		return "gen_ai.system.message"
	case models.EventMeta:
		return "session.meta"
	}
	return ""
}
