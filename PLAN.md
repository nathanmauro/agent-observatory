# Agent Observatory — Plan

## Current Phase

**Phase 7: Memory Graph + Mobile** — read-only graph API over indexed data plus a native Android tree browser

## Status: In progress on `feature/phase-7-graph-mobile` (ships Phase 6 titles + Phase 7 graph/mobile together)

## What's Done

- [x] Phase 0: format discovery (all 4 agents documented)
- [x] SPEC.md written and reviewed (4-agent orchestrated review, corrections applied)
- [x] Claude Code skill installed (~/.claude/skills/agent-observatory/)
- [x] Repo bootstrapped (github.com/nathanmauro/agent-observatory, public)
- [x] Stack decision: Go + SolidJS (intentional learning project)

### Phase 1 MVP (merged)

- [x] Go backend with SQLite + FTS5, Claude Code JSONL parser, REST API
- [x] SolidJS dashboard with session list/detail/search, dark theme
- [x] Single binary with embedded frontend

### Phase 2 Live Runtime (merged)

- [x] WebSocket broker for real-time updates
- [x] Recursive fsnotify file watcher
- [x] Process monitor for running agent detection

### Phase 3 Multi-Agent Adapters (merged)

- [x] Shared Source interface, refactored indexer
- [x] Codex CLI, Augment/Auggie, and Cursor adapters
- [x] All 4 agents indexed from real data (600 sessions, 52k events)

### Phase 4 Product UI (merged)

- [x] Multi-page routing, agent filter chips, memory browser, timeline, unified search
- [x] All 5 pages verified in headless browser with real data

### Phase 5 Hardening (merged)

#### Tests
- [x] Redacted fixture files per agent (Claude JSONL, Codex JSONL, Augment JSON, Cursor JSONL)
- [x] Parser golden tests: Claude (3 tests), Codex (2), Augment (3), Cursor (4)
- [x] DB tests: migrations, agent/session/event CRUD, pagination, FTS search, memory, timeline, ingestion state, stats (10 tests)
- [x] API smoke tests: all endpoints including 404s, search validation, limit clamping (14 tests)
- [x] 35 tests total, all passing

#### Benchmarks
- [x] Parser throughput: Claude 57 MB/s, Codex 62 MB/s, Augment 132 MB/s, Cursor 45 MB/s
- [x] FTS search latency: 215μs/op (100 sessions)

#### Config
- [x] JSON config file support (~/.config/agent-observatory/config.json)
- [x] Per-agent enable/disable, addr, db_path
- [x] CLI flags override config file values

#### Packaging
- [x] Makefile targets: build, dev, test, bench, install, clean
- [x] README with quickstart, commands, configuration, architecture, privacy

### Phase 6 Session Titles (complete — ships with Phase 7)

- [x] Shared title normalization for prompt-derived titles
- [x] Claude fallback to first user prompt when `ai-title` is absent
- [x] Non-GUID fallback titles from project + agent + session kind
- [x] Session upsert conflict fixed on stable session id
- [x] Verify refreshed local dashboard after full reindex

### Phase 7 Memory Graph + Mobile

Provenance: scaffolded in Codex session `019e6e5d-3f06-7143-b5e3-3a674ed4a7fd` (2026-05-28).
Intent: blend Agent Observatory (data spine) with a native mobile interface — tap nodes
to expand like a tree. V1 is a read-only *memory graph*, not a session-trace UI. The
recovered design north star is the "Tree of Souls" / Mycelium idea (branches, leaves,
"thinking up" = expanding upward from raw records into topics, projects, sessions, and
memory clusters); drag-to-recombine and live local-model generation are deferred.

Backend (Go) — read-only graph projection, **no DB migration**, schema-free (node IDs
encode what they point at; expansions read existing sessions, events, memory docs, FTS):

- [x] `GET /api/v1/graph/root` — agents as top-level nodes
- [x] `GET /api/v1/graph/nodes/{id}/children` — lazy single-node expansion, cursor paging
- [x] `GET /api/v1/graph/search?q=` — node search
- [x] Public models: `GraphNode`, `GraphEdge`, `GraphExpansion` (`internal/models/models.go`)
- [x] Projection logic in `internal/db/graph.go`; handlers in `internal/api/api.go`
- [x] Go tests: root/agent/memory expansion, search, requires-query (`internal/api/api_test.go`)

Android client (`mobile/android`) — Kotlin, Jetpack Compose, Material 3, OkHttp, AGP 9:

- [x] Setup screen (editable base URL), expandable tree browser, node detail sheet, search sheet, recent nodes
- [x] Consumes the three graph endpoints; server stays localhost-only by default
- [x] Default dev URL `http://10.0.2.2:3284` (emulator) or `adb reverse tcp:3284 tcp:3284` (device)
- [ ] **Not yet compiled** — `:app:compileDebugKotlin` blocked on missing Android SDK / `ANDROID_HOME`. `gradle -p mobile/android tasks` resolves; install the Android SDK to build/run.

PR workflow:

- [ ] Push branch, open PR, squash merge, and peel next local handoff branch from `origin/main`

## What's Next

- Finish Phase 7 PR workflow using `~/.claude/skills/git-branch-pr-merge/SKILL.md`.
- Install the Android SDK / set `ANDROID_HOME`, then compile and run the Compose app against a live server to verify the graph browser end-to-end (only `go test` + `gradle tasks` have passed so far).
- Deferred mobile phases: drag-to-recombine graph, live local-model generation when a dragged branch crosses a threshold, and agentseq resume/launch actions.
- Deferred product idea: recap-backed dynamic titles/summaries as a separate derived job, so session list rendering stays cheap.
- Deferred product idea: session context editor that can inspect available tool calls, show hidden metadata on demand, and preview/replay what a tool call would add before execution.
- Future hardening ideas: Playwright E2E tests, goreleaser, Homebrew tap.

## Blockers

None.

## Session Log

| Date | Branch | Status | Summary |
|------|--------|--------|---------|
| 2026-05-27 | main | handed-off | Spec written (Codex gpt-5.5 enhanced), skill installed, repo bootstrapped, 4-agent orchestrated plan review, spec corrections applied. Ready for Phase 1 build. |
| 2026-05-27 | feature/phase-1-mvp | merged | Phase 1 MVP complete. Go backend parsing real Claude Code JSONL, SolidJS dashboard. |
| 2026-05-27 | feature/phase-2-live | merged | Phase 2: WebSocket broker, file watcher, process monitor. |
| 2026-05-27 | feature/phase-3-multi-agent | merged | Phase 3: Source interface, Codex/Augment/Cursor adapters. All 4 agents indexed from real data. |
| 2026-05-27 | feature/phase-4-product-ui | merged | Phase 4: Multi-page routing, agent chips, memory browser (523 files), timeline, unified search, stats dashboard. |
| 2026-05-27 | feature/phase-5-hardening | merged | Phase 5: 35 tests + 5 benchmarks, config file, README, Makefile targets. All pages verified in headless browser. |
| 2026-05-28 | feature/phase-6-session-titles | folded into phase 7 | Phase 6: shared compact title normalizer, Claude prompt fallback, non-GUID fallback labels, session upsert fix. |
| 2026-05-28 | feature/phase-7-graph-mobile | in progress | Phase 7: read-only memory graph API (no migration) + Android Compose tree browser. Scaffolded in Codex session 019e6e5d. Go tests pass; Android not yet compiled (no SDK). Phase 6 titles ship in the same commit. |
