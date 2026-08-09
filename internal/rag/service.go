package rag

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"
)

const (
	defaultESURL      = "http://localhost:9200"
	defaultIndexName  = "agent-memory"
	defaultOllamaURL  = "http://localhost:11434"
	defaultEmbedModel = "nomic-embed-text"
	defaultChatModel  = "qwen3:30b-a3b"
	queryPrefix       = "search_query: "
	DontKnow          = "I don't know — I couldn't find that in your history."
)

type Config struct {
	ESURL      string
	IndexName  string
	OllamaURL  string
	EmbedModel string
	ChatModel  string
}

func DefaultConfig() Config {
	return Config{
		ESURL:      envOr("ES_URL", defaultESURL),
		IndexName:  envOr("AGENT_MEMORY_INDEX", defaultIndexName),
		OllamaURL:  envOr("OLLAMA_URL", defaultOllamaURL),
		EmbedModel: envOr("EMBED_MODEL", defaultEmbedModel),
		ChatModel:  envOr("RAG_MODEL", defaultChatModel),
	}
}

type Service struct {
	cfg    Config
	client *http.Client
}

func NewService(cfg Config) *Service {
	if cfg.ESURL == "" {
		cfg.ESURL = defaultESURL
	}
	if cfg.IndexName == "" {
		cfg.IndexName = defaultIndexName
	}
	if cfg.OllamaURL == "" {
		cfg.OllamaURL = defaultOllamaURL
	}
	if cfg.EmbedModel == "" {
		cfg.EmbedModel = defaultEmbedModel
	}
	if cfg.ChatModel == "" {
		cfg.ChatModel = defaultChatModel
	}
	cfg.ESURL = strings.TrimRight(cfg.ESURL, "/")
	cfg.OllamaURL = strings.TrimRight(cfg.OllamaURL, "/")
	return &Service{cfg: cfg, client: &http.Client{Timeout: 60 * time.Second}}
}

type Status struct {
	IndexName string `json:"index_name"`
	ESURL     string `json:"es_url"`
	OllamaURL string `json:"ollama_url"`
	ES        Probe  `json:"elasticsearch"`
	Ollama    Probe  `json:"ollama"`
}

type Probe struct {
	Reachable bool   `json:"reachable"`
	Message   string `json:"message,omitempty"`
}

type Result struct {
	Score      float64 `json:"score"`
	Corpus     string  `json:"corpus,omitempty"`
	SourcePath string  `json:"source_path"`
	SessionID  string  `json:"session_id,omitempty"`
	Timestamp  string  `json:"timestamp,omitempty"`
	Title      string  `json:"title,omitempty"`
	Snippet    string  `json:"snippet"`
}

type AskRequest struct {
	Question string `json:"question"`
	Limit    int    `json:"limit,omitempty"`
	Model    string `json:"model,omitempty"`
}

type AskResult struct {
	Answer    string   `json:"answer"`
	Citations []Result `json:"citations"`
	Model     string   `json:"model"`
}

func (s *Service) Status(ctx context.Context) Status {
	status := Status{
		IndexName: s.cfg.IndexName,
		ESURL:     s.cfg.ESURL,
		OllamaURL: s.cfg.OllamaURL,
	}
	status.ES = s.probe(ctx, http.MethodGet, s.cfg.ESURL+"/"+s.cfg.IndexName+"/_count")
	status.Ollama = s.probe(ctx, http.MethodGet, s.cfg.OllamaURL+"/api/tags")
	return status
}

func (s *Service) Search(ctx context.Context, question string, limit int) ([]Result, error) {
	question = strings.TrimSpace(question)
	if question == "" {
		return []Result{}, nil
	}
	if limit <= 0 {
		limit = 10
	}
	if limit > 50 {
		limit = 50
	}

	vector, hasVector := s.embed(ctx, question)
	bm25Hits, err := s.searchES(ctx, bm25Body(question, max(limit*4, 20)))
	if err != nil {
		return nil, err
	}
	var knnHits []hit
	if hasVector {
		if hits, err := s.searchES(ctx, knnBody(vector, max(limit*4, 20))); err == nil {
			knnHits = hits
		}
	}
	return fusedResults([][]hit{bm25Hits, knnHits}, limit), nil
}

func (s *Service) Ask(ctx context.Context, req AskRequest) (AskResult, error) {
	model := req.Model
	if model == "" {
		model = s.cfg.ChatModel
	}
	limit := req.Limit
	if limit <= 0 {
		limit = 6
	}
	hits, err := s.Search(ctx, req.Question, limit)
	if err != nil {
		return AskResult{}, err
	}
	if len(hits) == 0 {
		return AskResult{Answer: DontKnow, Citations: []Result{}, Model: model}, nil
	}

	answer, err := s.chat(ctx, model, req.Question, hits)
	if err != nil {
		return AskResult{}, err
	}
	return AskResult{Answer: answer, Citations: hits, Model: model}, nil
}

func (s *Service) probe(ctx context.Context, method, url string) Probe {
	ctx, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, url, nil)
	if err != nil {
		return Probe{Message: err.Error()}
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return Probe{Message: err.Error()}
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return Probe{Reachable: true, Message: "reachable"}
	}
	return Probe{Message: resp.Status}
}

func (s *Service) embed(ctx context.Context, question string) ([]float64, bool) {
	var body struct {
		Embedding []float64 `json:"embedding"`
	}
	err := s.post(ctx, s.cfg.OllamaURL+"/api/embeddings", map[string]any{
		"model":  s.cfg.EmbedModel,
		"prompt": queryPrefix + question,
	}, &body)
	if err != nil || len(body.Embedding) == 0 {
		return nil, false
	}
	return body.Embedding, true
}

func (s *Service) searchES(ctx context.Context, body map[string]any) ([]hit, error) {
	var resp searchResponse
	if err := s.post(ctx, s.cfg.ESURL+"/"+s.cfg.IndexName+"/_search", body, &resp); err != nil {
		return nil, err
	}
	return resp.Hits.Hits, nil
}

func (s *Service) chat(ctx context.Context, model, question string, hits []Result) (string, error) {
	var resp struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	}
	err := s.post(ctx, s.cfg.OllamaURL+"/api/chat", map[string]any{
		"model":  model,
		"stream": false,
		"messages": []map[string]string{
			{"role": "system", "content": systemPrompt()},
			{"role": "user", "content": userPrompt(question, hits)},
		},
	}, &resp)
	if err != nil {
		return "", err
	}
	answer := stripThink(resp.Message.Content)
	if answer == "" {
		answer = DontKnow
	}
	return answer, nil
}

func (s *Service) post(ctx context.Context, url string, body any, out any) error {
	data, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("%s returned %s", url, resp.Status)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func bm25Body(question string, size int) map[string]any {
	return map[string]any{
		"size": size,
		"query": map[string]any{
			"bool": map[string]any{
				"must": []any{map[string]any{
					"multi_match": map[string]any{
						"query":  question,
						"type":   "best_fields",
						"fields": []string{"text^4", "title^3"},
					},
				}},
				"should": []any{map[string]any{
					"match_phrase": map[string]any{"text": map[string]any{"query": question, "boost": 2}},
				}},
			},
		},
		"_source": []string{"corpus", "project", "sessionId", "sourcePath", "ts", "title", "text"},
		"highlight": map[string]any{
			"pre_tags":  []string{""},
			"post_tags": []string{""},
			"fields":    map[string]any{"text": map[string]any{"fragment_size": 220, "number_of_fragments": 1}},
		},
	}
}

func knnBody(vector []float64, size int) map[string]any {
	return map[string]any{
		"size": size,
		"knn": map[string]any{
			"field":          "vector",
			"query_vector":   vector,
			"k":              size,
			"num_candidates": max(size*4, 200),
		},
		"_source": []string{"corpus", "project", "sessionId", "sourcePath", "ts", "title", "text"},
	}
}

type searchResponse struct {
	Hits struct {
		Hits []hit `json:"hits"`
	} `json:"hits"`
}

type hit struct {
	ID        string              `json:"_id"`
	Score     float64             `json:"_score"`
	Source    sourceDoc           `json:"_source"`
	Highlight map[string][]string `json:"highlight"`
}

type sourceDoc struct {
	Corpus     string `json:"corpus"`
	Project    string `json:"project"`
	SessionID  string `json:"sessionId"`
	SourcePath string `json:"sourcePath"`
	Timestamp  string `json:"ts"`
	Title      string `json:"title"`
	Text       string `json:"text"`
}

func fusedResults(lists [][]hit, limit int) []Result {
	type fused struct {
		hit   hit
		score float64
	}
	byID := map[string]fused{}
	for _, list := range lists {
		for i, h := range list {
			if h.ID == "" {
				continue
			}
			contribution := 1 / float64(60+i+1)
			existing := byID[h.ID]
			if existing.hit.ID == "" {
				existing.hit = h
			}
			if len(existing.hit.Highlight) == 0 && len(h.Highlight) > 0 {
				existing.hit.Highlight = h.Highlight
			}
			if existing.hit.Source.SourcePath == "" && h.Source.SourcePath != "" {
				existing.hit.Source = h.Source
			}
			existing.score += contribution
			byID[h.ID] = existing
		}
	}
	fusedHits := make([]fused, 0, len(byID))
	for _, h := range byID {
		fusedHits = append(fusedHits, h)
	}
	sort.Slice(fusedHits, func(i, j int) bool {
		if fusedHits[i].score == fusedHits[j].score {
			return fusedHits[i].hit.ID < fusedHits[j].hit.ID
		}
		return fusedHits[i].score > fusedHits[j].score
	})
	if len(fusedHits) > limit {
		fusedHits = fusedHits[:limit]
	}
	out := make([]Result, 0, len(fusedHits))
	for _, f := range fusedHits {
		out = append(out, resultFromHit(f.hit, f.score))
	}
	return out
}

func resultFromHit(h hit, score float64) Result {
	snippet := ""
	if text, ok := h.Highlight["text"]; ok && len(text) > 0 {
		snippet = text[0]
	}
	if snippet == "" {
		snippet = h.Source.Text
	}
	return Result{
		Score:      score,
		Corpus:     h.Source.Corpus,
		SourcePath: h.Source.SourcePath,
		SessionID:  h.Source.SessionID,
		Timestamp:  h.Source.Timestamp,
		Title:      h.Source.Title,
		Snippet:    clamp(snippet, 220),
	}
}

func systemPrompt() string {
	return strings.Join([]string{
		"You answer questions about Nathan's local agent memory.",
		"Use only the numbered context passages.",
		"Cite passages by bracket number, for example [1] or [2][3].",
		`If the context does not contain the answer, reply exactly: "` + DontKnow + `"`,
		"Be concise and direct.",
	}, "\n")
}

func userPrompt(question string, hits []Result) string {
	var b strings.Builder
	b.WriteString("Question: ")
	b.WriteString(question)
	b.WriteString("\n\nContext:\n")
	for i, hit := range hits {
		fmt.Fprintf(&b, "[%d] (%s) %s %s\nTitle: %s\n%s\n\n", i+1, hit.Corpus, hit.SourcePath, hit.Timestamp, hit.Title, hit.Snippet)
	}
	b.WriteString("Answer using only the context above.")
	return b.String()
}

func clamp(text string, n int) string {
	text = strings.Join(strings.Fields(text), " ")
	if len(text) <= n {
		return text
	}
	return text[:n] + "..."
}

func stripThink(text string) string {
	for {
		start := strings.Index(strings.ToLower(text), "<think>")
		end := strings.Index(strings.ToLower(text), "</think>")
		if start < 0 || end < start {
			return strings.TrimSpace(text)
		}
		text = text[:start] + text[end+len("</think>"):]
	}
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
