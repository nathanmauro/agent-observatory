package rag

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSearchFallsBackToBM25WhenEmbeddingUnavailable(t *testing.T) {
	var sawKNN bool
	es := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "_search") {
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if _, ok := body["knn"]; ok {
				sawKNN = true
			}
			writeJSON(t, w, map[string]any{
				"hits": map[string]any{"hits": []map[string]any{{
					"_id": "doc-1",
					"_source": map[string]any{
						"corpus": "codex", "sourcePath": "/x.jsonl", "title": "Ask history",
						"text": "Ollama was down but lexical retrieval still worked.",
					},
				}}},
			})
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer es.Close()

	ollama := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "embedder down", http.StatusServiceUnavailable)
	}))
	defer ollama.Close()

	service := NewService(Config{ESURL: es.URL, IndexName: "agent-memory", OllamaURL: ollama.URL, EmbedModel: "nomic-embed-text", ChatModel: "local-chat"})
	results, err := service.Search(t.Context(), "history", 5)
	if err != nil {
		t.Fatal(err)
	}
	if sawKNN {
		t.Fatal("kNN search should be skipped when embedding fails")
	}
	if len(results) != 1 || results[0].Title != "Ask history" {
		t.Fatalf("results = %#v", results)
	}
}

func TestAskReturnsDontKnowWithoutCallingChatWhenNoHits(t *testing.T) {
	es := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, map[string]any{"hits": map[string]any{"hits": []any{}}})
	}))
	defer es.Close()

	var chatCalled bool
	ollama := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/api/chat") {
			chatCalled = true
		}
		http.Error(w, "no model", http.StatusServiceUnavailable)
	}))
	defer ollama.Close()

	service := NewService(Config{ESURL: es.URL, IndexName: "agent-memory", OllamaURL: ollama.URL, EmbedModel: "nomic-embed-text", ChatModel: "local-chat"})
	answer, err := service.Ask(t.Context(), AskRequest{Question: "missing thing", Limit: 3})
	if err != nil {
		t.Fatal(err)
	}
	if chatCalled {
		t.Fatal("chat should not be called when retrieval returns no hits")
	}
	if answer.Answer != DontKnow || len(answer.Citations) != 0 {
		t.Fatalf("answer = %#v", answer)
	}
}

func writeJSON(t *testing.T, w http.ResponseWriter, value any) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(value); err != nil {
		t.Fatal(err)
	}
}
