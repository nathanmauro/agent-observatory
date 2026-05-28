package sources

import (
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
)

const maxTitleWords = 7
const maxProviderTitleLen = 80

var opaqueIDPattern = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$|^[0-9a-f]{32}$`)

var titleStopwords = map[string]bool{
	"a": true, "an": true, "and": true, "are": true, "as": true, "at": true,
	"be": true, "but": true, "by": true, "can": true, "could": true, "do": true,
	"does": true, "for": true, "from": true, "has": true, "have": true,
	"here": true, "how": true, "i": true, "in": true, "into": true, "is": true,
	"it": true, "its": true, "just": true, "let": true, "lets": true, "me": true,
	"my": true, "need": true, "of": true, "ok": true, "on": true, "or": true,
	"please": true, "should": true, "so": true, "tell": true, "that": true,
	"the": true, "this": true, "to": true, "want": true, "we": true, "were": true,
	"what": true, "when": true, "where": true, "why": true, "with": true,
	"you": true, "your": true,
}

var titleAcronyms = map[string]string{
	"api": "API", "cli": "CLI", "db": "DB", "fts": "FTS", "gcp": "GCP",
	"github": "GitHub", "go": "Go", "json": "JSON", "jsonl": "JSONL",
	"llm": "LLM", "mcp": "MCP", "macos": "macOS", "pr": "PR",
	"sba": "SBA", "sdk": "SDK", "solidjs": "SolidJS", "sql": "SQL",
	"sqlite": "SQLite", "ui": "UI", "ux": "UX",
}

// ProviderTitle normalizes explicit titles already emitted by the agent.
func ProviderTitle(s string) string {
	s = strings.TrimSpace(collapseSpace(s))
	if LooksLikeOpaqueID(s) {
		return ""
	}
	return truncateRunes(s, maxProviderTitleLen)
}

// PromptTitle derives a compact, label-like title from a user prompt.
func PromptTitle(s string) string {
	s = promptBody(s)
	s = stripLeadingTaggedBlocks(s)
	s = firstMeaningfulLine(s)
	s = stripLeadingPromptPhrases(s)
	words := titleWords(s, true)
	if len(words) == 0 {
		words = titleWords(s, false)
	}
	if len(words) > maxTitleWords {
		words = words[:maxTitleWords]
	}
	return strings.Join(titleCaseWords(words), " ")
}

// FallbackTitle returns a stable non-opaque label when no prompt/title exists.
func FallbackTitle(agentName, projectPath, sourcePath string) string {
	project := humanizePathBase(projectPath)
	sessionKind := "Session"
	if strings.Contains(sourcePath, string(filepath.Separator)+"subagents"+string(filepath.Separator)) {
		sessionKind = "Subagent"
	}
	agent := ProviderTitle(agentName)
	if agent == "" {
		agent = "Agent"
	}
	if project == "" {
		return agent + " " + sessionKind
	}
	return project + " " + agent + " " + sessionKind
}

func LooksLikeOpaqueID(s string) bool {
	return opaqueIDPattern.MatchString(strings.TrimSpace(s))
}

func promptBody(s string) string {
	markers := []string{
		"## My request for Codex:",
		"## My request for Claude:",
		"## My request:",
	}
	lower := strings.ToLower(s)
	for _, marker := range markers {
		if idx := strings.Index(lower, strings.ToLower(marker)); idx != -1 {
			return strings.TrimSpace(s[idx+len(marker):])
		}
	}
	return s
}

func stripLeadingTaggedBlocks(s string) string {
	for {
		s = strings.TrimSpace(s)
		if !strings.HasPrefix(s, "<") {
			return s
		}
		end := strings.Index(s, ">")
		if end == -1 {
			return s
		}
		tag := strings.TrimSpace(s[1:end])
		if tag == "" || strings.HasPrefix(tag, "/") {
			return s
		}
		tagName := strings.FieldsFunc(tag, func(r rune) bool {
			return unicode.IsSpace(r) || r == '/'
		})
		if len(tagName) == 0 {
			return s
		}
		closeTag := "</" + tagName[0] + ">"
		bodyStart := end + 1
		if idx := strings.Index(strings.ToLower(s[bodyStart:]), strings.ToLower(closeTag)); idx != -1 {
			s = s[bodyStart+idx+len(closeTag):]
			continue
		}
		s = s[bodyStart:]
	}
}

func firstMeaningfulLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		line = strings.TrimLeft(line, "#> -*\t")
		line = strings.TrimSpace(line)
		if line == "" || !hasLetterOrDigit(line) {
			continue
		}
		lower := strings.ToLower(line)
		if strings.HasPrefix(lower, "current url:") || strings.HasPrefix(lower, "the user has ") {
			continue
		}
		return line
	}
	return strings.TrimSpace(s)
}

func stripLeadingPromptPhrases(s string) string {
	s = strings.TrimSpace(s)
	prefixes := []string{
		"ok so ", "ok ", "so ", "please ", "can you ", "could you ",
		"i need you to ", "i need to ", "i want to ", "lets ", "let's ",
		"where are we with ", "what is the current ", "what's the current ",
	}
	lower := strings.ToLower(s)
	for _, prefix := range prefixes {
		if strings.HasPrefix(lower, prefix) {
			return strings.TrimSpace(s[len(prefix):])
		}
	}
	return s
}

func titleWords(s string, skipStopwords bool) []string {
	fields := strings.FieldsFunc(s, func(r rune) bool {
		return !(unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_')
	})
	words := make([]string, 0, len(fields))
	for _, f := range fields {
		f = strings.Trim(strings.ToLower(f), "-_")
		if f == "" || LooksLikeOpaqueID(f) {
			continue
		}
		parts := strings.FieldsFunc(f, func(r rune) bool { return r == '-' || r == '_' })
		for _, part := range parts {
			if part == "" || (skipStopwords && titleStopwords[part]) {
				continue
			}
			words = append(words, part)
		}
	}
	return words
}

func titleCaseWords(words []string) []string {
	out := make([]string, 0, len(words))
	for _, word := range words {
		if acronym, ok := titleAcronyms[word]; ok {
			out = append(out, acronym)
			continue
		}
		rs := []rune(word)
		if len(rs) == 0 {
			continue
		}
		rs[0] = unicode.ToUpper(rs[0])
		out = append(out, string(rs))
	}
	return out
}

func humanizePathBase(path string) string {
	base := strings.TrimSpace(filepath.Base(path))
	if base == "" || base == "." || LooksLikeOpaqueID(base) || allDigits(base) {
		return ""
	}
	words := titleWords(base, false)
	if len(words) > maxTitleWords {
		words = words[:maxTitleWords]
	}
	return strings.Join(titleCaseWords(words), " ")
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

func collapseSpace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func hasLetterOrDigit(s string) bool {
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return true
		}
	}
	return false
}

func truncateRunes(s string, max int) string {
	rs := []rune(s)
	if len(rs) <= max {
		return s
	}
	return string(rs[:max])
}
