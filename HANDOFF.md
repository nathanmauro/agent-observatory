# Handoff - Agent Observatory

## Current state

The project is a working local Go + SolidJS dashboard for indexing and browsing Claude Code, Codex CLI, Augment/Auggie, and Cursor sessions.

Current branch:

```bash
feature/correlation-substrate
```

This branch ships the correlation spine (Stages 0-2) on top of the merged Phase
7 memory graph/mobile work.

Correlation spine:

- Claude `uuid`/`parentUuid` and Codex `call_id` are persisted as stable
  `span_id`/`parent_span_id` values. Codex tool call + tool output events share
  the same tool span.
- Event IDs are deterministic and line-offset based, so full re-ingest is
  idempotent rather than duplicate-producing.
- `session_lineage` records session parent/child edges. Deterministic edges build
  `session_closure`; heuristic candidates are stored with provenance but do not
  affect closure distance.
- `ThreadDistance`, `Ancestors`, `Descendants`, and `LineageEdges` live in
  `internal/db/closure.go`.
- The feature is committed as `fdcb7ed Add correlation spine: native lineage +
  session closure (Stages 0-2)` and PR #6 is open.

Previously merged Phase 7 context:

Phase 6 — session title quality:

- Shared compact title normalization lives in `internal/sources/title.go`.
- Claude now falls back to the first user prompt when no `ai-title` record exists.
- Codex, Cursor, and Augment use the same prompt-title normalizer for derived titles.
- Opaque UUID/GUID titles are replaced with project + agent fallback labels.
- Session upsert now conflicts on stable session id, which should stop duplicate primary-key log spam during watcher reindex.

Phase 7 — memory graph + mobile (scaffolded in Codex session `019e6e5d-3f06-7143-b5e3-3a674ed4a7fd`, 2026-05-28):

- Read-only graph projection over existing sessions, events, memory docs, and FTS — **no DB migration**. Node IDs encode what they point at; expansions are computed at request time.
- New endpoints: `GET /api/v1/graph/root`, `GET /api/v1/graph/nodes/{id}/children` (lazy, cursor-paged), `GET /api/v1/graph/search?q=`.
- New public models in `internal/models/models.go`: `GraphNode`, `GraphEdge`, `GraphExpansion`. Projection logic in `internal/db/graph.go`; handlers in `internal/api/api.go`; tests in `internal/api/api_test.go`.
- Native Android client under `mobile/android` (Kotlin, Jetpack Compose, Material 3, OkHttp, AGP 9): setup screen, expandable tree browser, node detail sheet, search sheet, recent nodes. Tap a node to expand it like a tree. Server stays localhost-only by default.
- **The Android app is not yet compiled.** `go test ./...` and `gradle -p mobile/android tasks` pass, but `:app:compileDebugKotlin` is blocked on a missing Android SDK / `ANDROID_HOME`. Install the SDK to build and run it.

## Start here

```bash
cd ~/Developer/proj/agent-observatory
git status --short --branch
go test ./... -count=1
make dev
```

Open the dashboard at:

```text
http://127.0.0.1:3284
```

## Skills to use

Use `~/.claude/skills/agent-observatory/SKILL.md` for repo implementation work.

Use `~/.claude/skills/git-branch-pr-merge/SKILL.md` for the branch lifecycle:

1. Work on `feature/phase-N-name`.
2. Update `PLAN.md` if phase scope changed.
3. Commit and push the feature branch.
4. Create a PR with `gh pr create --body-file`.
5. Squash merge with `gh pr merge --squash --delete-branch`.
6. Fetch `origin/main`.
7. Create or refresh the next local handoff branch from `origin/main`.

Suggested command shape after a successful merge:

```bash
git fetch origin
git switch main
git rebase origin/main
git switch -c feature/phase-7-recaps origin/main
```

## Verify before merge

- `go test ./... -count=1`
- Restart `make dev` after code changes so parser versions force a reindex.
- Check `/sessions` for Claude and Codex rows that previously showed GUIDs.
- Watch server logs for absence of repeated `UNIQUE constraint failed: sessions.id` during steady-state indexing.
- Smoke the graph API against the live server: `curl -s 127.0.0.1:3284/api/v1/graph/root | jq`, then expand one returned child id via `/api/v1/graph/nodes/{id}/children`.
- Android is verified only as far as `gradle -p mobile/android tasks`. Building/running the app needs the Android SDK; do not claim the mobile client works until it has been compiled and run against a live server.

## Deferred

- Recap-backed dynamic titles should be a separate derived-title job. It should not block session list rendering or require an LLM call during normal indexing.
- Mobile follow-ups from the Phase 7 plan: drag-to-recombine graph, live local-model generation when a dragged branch crosses a threshold, and agentseq resume/launch actions. V1 is read-only browse-and-expand only.
