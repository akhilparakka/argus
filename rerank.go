package argus

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
)

// RerankClient calls a TEI (text-embeddings-inference) cross-encoder /rerank
// endpoint. A cross-encoder scores each (query, text) pair jointly, giving far
// sharper relevance than the bi-encoder cosine used for the candidate search —
// so it pulls the answer-bearing facts to the top, letting us safely keep a
// focused top-K instead of dumping the full RRF tail.
type RerankClient struct {
	client *http.Client
	url    string
	token  string // optional Bearer token (e.g. HF Inference Endpoint)
}

// NewRerankClient creates a client for a TEI cross-encoder reranking endpoint.
// The token is optional and used for authenticated endpoints (e.g. Hugging Face Inference).
func NewRerankClient(url, token string) *RerankClient {
	return &RerankClient{client: &http.Client{}, url: url, token: token}
}

type rerankResult struct {
	Index int     `json:"index"`
	Score float64 `json:"score"`
}

// Rerank returns the input text indices reordered by descending cross-encoder
// relevance to the query. The returned slice indexes into the original texts.
func (r *RerankClient) Rerank(ctx context.Context, query string, texts []string) ([]int, error) {
	if len(texts) == 0 {
		return nil, nil
	}
	body, err := json.Marshal(map[string]any{"query": query, "texts": texts})
	if err != nil {
		return nil, fmt.Errorf("marshal rerank: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, "POST", r.url, bytes.NewBuffer(body))
	if err != nil {
		return nil, fmt.Errorf("create rerank request: %w", err)
	}
	req.Header.Add("Content-Type", "application/json")
	if r.token != "" {
		req.Header.Add("Authorization", "Bearer "+r.token)
	}

	res, err := r.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("rerank request: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("rerank service returned status %d", res.StatusCode)
	}

	var out []rerankResult
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("decode rerank response: %w", err)
	}
	order := make([]int, 0, len(out))
	for _, o := range out {
		order = append(order, o.Index)
	}
	return order, nil
}
