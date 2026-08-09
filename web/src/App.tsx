import { createSignal, onMount } from "solid-js";
import { A } from "@solidjs/router";
import AgentChips from "./components/AgentChips";
import { connectionStatus, loadAgents } from "./lib/stores";
import { api } from "./lib/api";

export default function App(props: { children?: any }) {
  const [reindexing, setReindexing] = createSignal(false);

  onMount(() => {
    loadAgents();
  });

  const handleReindex = async () => {
    setReindexing(true);
    try {
      await api.reindex();
    } finally {
      setTimeout(() => setReindexing(false), 2000);
    }
  };

  const statusColor = () => {
    switch (connectionStatus()) {
      case "connected": return "var(--green)";
      case "connecting": return "var(--yellow)";
      default: return "var(--red)";
    }
  };

  return (
    <div class="app">
      <header class="app-header">
        <div class="header-left">
          <A href="/" class="logo">Agent Observatory</A>
          <nav class="header-nav">
            <A href="/" end class="nav-link">Overview</A>
            <A href="/sessions" class="nav-link">Sessions</A>
            <A href="/timeline" class="nav-link">Timeline</A>
            <A href="/memory" class="nav-link">Memory</A>
            <A href="/search" class="nav-link">Hybrid RAG</A>
          </nav>
        </div>
        <div class="header-right">
          <AgentChips />
          <span class="conn-status" title={connectionStatus()}>
            <span class="conn-dot" style={{ background: statusColor() }} />
          </span>
          <button class="btn-sm" onClick={handleReindex} disabled={reindexing()}>
            {reindexing() ? "Reindexing..." : "Reindex"}
          </button>
        </div>
      </header>
      <main class="app-body">
        {props.children}
      </main>
    </div>
  );
}
