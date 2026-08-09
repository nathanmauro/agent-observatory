import { createSignal, For, onMount, Show } from "solid-js";
import { A, useSearchParams } from "@solidjs/router";
import { api, type RagAskResult, type RagResult, type RagStatus, type SearchField, type SearchResult } from "../lib/api";
import { timeAgo, shortPath } from "../lib/format";

const TYPE_LABELS: Record<string, string> = {
  session: "Session",
  event: "Event",
  memory: "Memory",
};

export default function SearchPage() {
  const [searchParams, setSearchParams] = useSearchParams();
  const initialMode = searchParams.mode === "session" ? "session" : "rag";
  const [mode, setMode] = createSignal<"rag" | "session">(initialMode);
  const initParam = typeof searchParams.q === "string" ? searchParams.q : "";
  const [question, setQuestion] = createSignal(initParam);
  const [sessionQuery, setSessionQuery] = createSignal(initParam);

  const [ragStatus, setRagStatus] = createSignal<RagStatus | null>(null);
  const [ragAnswer, setRagAnswer] = createSignal<RagAskResult | null>(null);
  const [ragResults, setRagResults] = createSignal<RagResult[]>([]);
  const [ragLoading, setRagLoading] = createSignal(false);
  const [ragError, setRagError] = createSignal("");

  const [sessionResults, setSessionResults] = createSignal<SearchResult[]>([]);
  const [sessionLoading, setSessionLoading] = createSignal(false);
  const [sessionError, setSessionError] = createSignal("");
  const [sessionSearched, setSessionSearched] = createSignal(false);
  const [fields, setFields] = createSignal<SearchField[]>([]);
  const [suggestions, setSuggestions] = createSignal<string[]>([]);
  const [suggestionKind, setSuggestionKind] = createSignal<"field" | "value">("field");
  let suggestionRun = 0;

  onMount(() => {
    api.ragStatus().then(setRagStatus).catch(() => undefined);
    api.sessionSearchFields().then(setFields).catch(() => setFields([]));
    if (initParam) {
      if (initialMode === "session") doSessionSearch(initParam);
      else doAsk(initParam);
    }
  });

  const switchMode = (next: "rag" | "session") => {
    setMode(next);
    setSearchParams({ mode: next, q: next === "rag" ? question() : sessionQuery() });
  };

  const doAsk = async (q: string) => {
    if (!q.trim()) return;
    setQuestion(q);
    setSearchParams({ mode: "rag", q });
    setRagLoading(true);
    setRagError("");
    try {
      const answer = await api.ragAsk(q, { limit: 6 });
      setRagAnswer(answer);
      setRagResults(answer.citations);
    } catch (err) {
      setRagError(err instanceof Error ? err.message : String(err));
    } finally {
      setRagLoading(false);
    }
  };

  const doRetrieve = async (q: string) => {
    if (!q.trim()) return;
    setQuestion(q);
    setSearchParams({ mode: "rag", q });
    setRagLoading(true);
    setRagError("");
    try {
      setRagAnswer(null);
      setRagResults(await api.ragSearch(q, { limit: 10 }));
    } catch (err) {
      setRagError(err instanceof Error ? err.message : String(err));
    } finally {
      setRagLoading(false);
    }
  };

  const doSessionSearch = async (q: string) => {
    if (!q.trim()) return;
    setSessionQuery(q);
    setSearchParams({ mode: "session", q });
    setSessionLoading(true);
    setSessionError("");
    setSessionSearched(true);
    try {
      setSessionResults(await api.sessionSearch(q, { limit: 100 }));
    } catch (err) {
      setSessionError(err instanceof Error ? err.message : String(err));
      setSessionResults([]);
    } finally {
      setSessionLoading(false);
    }
  };

  const resultsByType = () => {
    const grouped: Record<string, SearchResult[]> = {};
    for (const r of sessionResults()) {
      if (!grouped[r.type]) grouped[r.type] = [];
      grouped[r.type].push(r);
    }
    return grouped;
  };

  const updateSessionSuggestions = async (value: string) => {
    setSessionQuery(value);
    const run = ++suggestionRun;
    const ctx = suggestionContext(value);
    if (!ctx) {
      setSuggestions([]);
      return;
    }
    if (ctx.kind === "field") {
      setSuggestionKind("field");
      const prefix = ctx.prefix.toLowerCase();
      setSuggestions(fields().map(f => f.name).filter(name => name.startsWith(prefix)).slice(0, 8));
      return;
    }
    setSuggestionKind("value");
    const field = fields().find(f => f.name === ctx.field);
    if (!field?.aggregatable) {
      setSuggestions([]);
      return;
    }
    try {
      const values = await api.sessionSearchValues(ctx.field, ctx.prefix, 8);
      if (run === suggestionRun) setSuggestions(values);
    } catch {
      if (run === suggestionRun) setSuggestions([]);
    }
  };

  const acceptSuggestion = (suggestion: string) => {
    const parts = sessionQuery().split(/\s+/);
    const current = parts[parts.length - 1] ?? "";
    if (suggestionKind() === "field") {
      parts[parts.length - 1] = `${suggestion}:`;
    } else {
      const [field] = current.split(":", 1);
      const value = /\s/.test(suggestion) ? `"${suggestion}"` : suggestion;
      parts[parts.length - 1] = `${field}:${value}`;
    }
    const next = parts.join(" ");
    setSessionQuery(next);
    setSuggestions([]);
  };

  return (
    <div class="search-page">
      <div class="page-header">
        <h2>Hybrid RAG</h2>
        <Show when={ragStatus()}>
          {(status) => (
            <div class="rag-status">
              <span class={status().elasticsearch.reachable ? "status-ok" : "status-bad"}>ES</span>
              <span>{status().index_name}</span>
              <span class={status().ollama.reachable ? "status-ok" : "status-bad"}>Ollama</span>
            </div>
          )}
        </Show>
      </div>

      <div class="mode-tabs">
        <button class={mode() === "rag" ? "active" : ""} onClick={() => switchMode("rag")}>Ask Memory</button>
        <button class={mode() === "session" ? "active" : ""} onClick={() => switchMode("session")}>Session Search</button>
      </div>

      <Show when={mode() === "rag"} fallback={
        <section class="search-panel">
          <form class="search-form search-form-wide" onSubmit={(e) => { e.preventDefault(); doSessionSearch(sessionQuery()); }}>
            <div class="querybox">
              <input
                type="text"
                class="search-input-lg"
                value={sessionQuery()}
                onInput={(e) => updateSessionSuggestions(e.currentTarget.value)}
                placeholder='agent:codex AND "ask history"'
                autofocus
              />
              <Show when={suggestions().length > 0}>
                <div class="suggestion-popover">
                  <For each={suggestions()}>
                    {(item) => <button type="button" onClick={() => acceptSuggestion(item)}>{item}</button>}
                  </For>
                </div>
              </Show>
            </div>
            <button type="submit" class="btn-primary">Search</button>
          </form>

          <Show when={sessionLoading()}>
            <div class="loading-sm">Searching...</div>
          </Show>
          <Show when={sessionError()}>
            <div class="error-line">{sessionError()}</div>
          </Show>
          <Show when={!sessionLoading() && sessionSearched()}>
            <Show when={sessionResults().length > 0} fallback={<div class="empty-inline">No results found for "{sessionQuery()}"</div>}>
              <div class="search-results">
                <div class="result-summary">{sessionResults().length} results for "{sessionQuery()}"</div>
                <For each={Object.entries(resultsByType())}>
                  {([type, items]) => (
                    <div class="result-group">
                      <h3 class="result-group-label">{TYPE_LABELS[type] || type}s ({items.length})</h3>
                      <For each={items}>
                        {(r) => <ResultRow result={r} />}
                      </For>
                    </div>
                  )}
                </For>
              </div>
            </Show>
          </Show>
        </section>
      }>
        <section class="search-panel">
          <form class="rag-form" onSubmit={(e) => { e.preventDefault(); doAsk(question()); }}>
            <textarea
              value={question()}
              onInput={(e) => setQuestion(e.currentTarget.value)}
              placeholder="Ask a memory question..."
              rows={3}
              autofocus
            />
            <div class="rag-actions">
              <button type="submit" class="btn-primary">Ask</button>
              <button type="button" class="btn-sm" onClick={() => doRetrieve(question())}>Retrieve</button>
            </div>
          </form>

          <Show when={ragLoading()}>
            <div class="loading-sm">Working...</div>
          </Show>
          <Show when={ragError()}>
            <div class="error-line">{ragError()}</div>
          </Show>
          <Show when={ragAnswer()}>
            {(answer) => (
              <div class="answer-panel">
                <div class="answer-meta">Model {answer().model}</div>
                <div class="answer-text">{answer().answer}</div>
              </div>
            )}
          </Show>
          <Show when={ragResults().length > 0}>
            <div class="rag-results">
              <div class="result-summary">{ragResults().length} citations</div>
              <For each={ragResults()}>
                {(r, i) => <RagResultRow result={r} index={i() + 1} />}
              </For>
            </div>
          </Show>
        </section>
      </Show>
    </div>
  );
}

function suggestionContext(value: string): { kind: "field"; prefix: string } | { kind: "value"; field: string; prefix: string } | null {
  const last = value.split(/\s+/).at(-1) ?? "";
  if (!last || ["AND", "OR", "NOT"].includes(last.toUpperCase())) return null;
  const colon = last.indexOf(":");
  if (colon >= 0) {
    return { kind: "value", field: last.slice(0, colon), prefix: last.slice(colon + 1).replace(/^"/, "") };
  }
  if (/^[a-zA-Z_]*$/.test(last)) return { kind: "field", prefix: last };
  return null;
}

function RagResultRow(props: { result: RagResult; index: number }) {
  const r = () => props.result;
  const href = () => r().session_id ? `/sessions/${r().session_id}` : undefined;
  const body = (
    <>
      <div class="result-header">
        <span class="result-type result-type-memory">[{props.index}]</span>
        <span class="agent-badge agent-codex">{r().corpus || "memory"}</span>
        <span class="result-title">{r().title || "Untitled"}</span>
        <Show when={r().timestamp}>
          <span class="result-time">{timeAgo(r().timestamp!)}</span>
        </Show>
      </div>
      <div class="result-snippet">{r().snippet}</div>
      <div class="result-path">{shortPath(r().source_path)}</div>
    </>
  );
  return (
    <Show when={href()} fallback={<div class="result-row">{body}</div>}>
      {(url) => <A href={url()} class="result-row">{body}</A>}
    </Show>
  );
}

function ResultRow(props: { result: SearchResult }) {
  const r = () => props.result;

  const href = () => {
    switch (r().type) {
      case "session": return `/sessions/${r().id}`;
      case "memory": return `/memory/${r().id}`;
      case "event": return `/sessions/${r().id}`;
      default: return undefined;
    }
  };

  return (
    <A href={href() || "#"} class="result-row">
      <div class="result-header">
        <span class={`result-type result-type-${r().type}`}>{r().type}</span>
        <Show when={r().agent_type}>
          <span class={`agent-badge agent-${r().agent_type}`}>{r().agent_type}</span>
        </Show>
        <span class="result-title">{r().title || "Untitled"}</span>
        <Show when={r().timestamp}>
          <span class="result-time">{timeAgo(r().timestamp!)}</span>
        </Show>
      </div>
      <Show when={r().snippet}>
        <div class="result-snippet">{r().snippet}</div>
      </Show>
      <Show when={r().project || r().path}>
        <div class="result-path">{shortPath(r().project || r().path || "")}</div>
      </Show>
    </A>
  );
}
