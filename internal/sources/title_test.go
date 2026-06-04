package sources

import "testing"

func TestPromptTitleUsesInjectedRequestBody(t *testing.T) {
	got := PromptTitle(`# In app browser:
- Current URL: http://127.0.0.1:3284/sessions

## My request for Codex:
ok so sessions.. why are claude sessions named the guid.. but codex shows the titles`)
	want := "Sessions Claude Sessions Named Guid Codex Shows"
	if got != want {
		t.Fatalf("PromptTitle() = %q, want %q", got, want)
	}
}

func TestPromptTitleStripsInstructionBlocks(t *testing.T) {
	got := PromptTitle(`<INSTRUCTIONS>
Do not use this text as a title.
</INSTRUCTIONS>

i need to check branches and proceed from main`)
	want := "Check Branches Proceed Main"
	if got != want {
		t.Fatalf("PromptTitle() = %q, want %q", got, want)
	}
}

func TestProviderTitleRejectsOpaqueID(t *testing.T) {
	got := ProviderTitle("70cdffa5-9676-4a16-882f-323155d1a6b4")
	if got != "" {
		t.Fatalf("ProviderTitle() = %q, want empty", got)
	}
}

func TestFallbackTitleAvoidsIDs(t *testing.T) {
	got := FallbackTitle("Claude Code", "/Users/nathan/Developer/proj/agent-observatory", "/Users/nathan/.claude/projects/proj/70cdffa5-9676-4a16-882f-323155d1a6b4/subagents/agent-a.jsonl")
	want := "Agent Observatory Claude Code Subagent"
	if got != want {
		t.Fatalf("FallbackTitle() = %q, want %q", got, want)
	}
}
