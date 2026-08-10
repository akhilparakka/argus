package argus

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

// TEIEmbedder calls a Text Embeddings Inference (TEI) service.
type TEIEmbedder struct {
	baseURL    string
	dimension  int
	batchSize  int
	httpClient *http.Client
	timeout    time.Duration
}

// NewTEIEmbedder creates a TEI embedder with the given endpoint and dimension.
// dimension must match the model loaded in TEI and the FalkorDB vector index.
func NewTEIEmbedder(baseURL string, dimension int) *TEIEmbedder {
	if baseURL == "" {
		baseURL = "http://localhost:8081"
	}
	if dimension <= 0 {
		dimension = 768 // BAAI/bge-base-en-v1.5 default
	}
	return &TEIEmbedder{
		baseURL:   baseURL,
		dimension: dimension,
		batchSize: 32,
		httpClient: &http.Client{
			Timeout: 30 * time.Second,
		},
		timeout: 30 * time.Second,
	}
}

// Embed generates vectors for the given texts.  It batches internally.
func (e *TEIEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	if len(texts) == 0 {
		return nil, nil
	}

	// Validate all texts are non-empty
	for i, t := range texts {
		if t == "" {
			return nil, fmt.Errorf("text at index %d is empty", i)
		}
	}

	// Batch into chunks
	var all [][]float32
	for i := 0; i < len(texts); i += e.batchSize {
		end := i + e.batchSize
		if end > len(texts) {
			end = len(texts)
		}
		chunk := texts[i:end]

		vecs, err := e.embedChunk(ctx, chunk)
		if err != nil {
			return nil, fmt.Errorf("embed batch %d-%d: %w", i, end, err)
		}
		all = append(all, vecs...)
	}

	return all, nil
}

// Dimension returns the vector dimension this embedder produces.
func (e *TEIEmbedder) Dimension() int { return e.dimension }

// embedChunk sends one batch to TEI.
func (e *TEIEmbedder) embedChunk(ctx context.Context, texts []string) ([][]float32, error) {
	payload := struct {
		Inputs  []string `json:"inputs"`
		Options struct {
			Truncate bool `json:"truncate"`
		} `json:"options"`
	}{
		Inputs: texts,
	}
	payload.Options.Truncate = true

	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("marshal payload: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, "POST", e.baseURL+"/embed", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := e.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("POST %s: %w", e.baseURL+"/embed", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("TEI returned %d: %s", resp.StatusCode, string(b))
	}

	var result [][]float64
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("decode TEI response: %w", err)
	}

	if len(result) != len(texts) {
		return nil, fmt.Errorf("expected %d embeddings, got %d", len(texts), len(result))
	}

	// Convert float64 → float32
	out := make([][]float32, len(result))
	for i, vec := range result {
		if len(vec) != e.dimension {
			return nil, fmt.Errorf("embedding %d has dimension %d, expected %d", i, len(vec), e.dimension)
		}
		f32 := make([]float32, len(vec))
		for j, v := range vec {
			f32[j] = float32(v)
		}
		out[i] = f32
	}
	return out, nil
}

// NullEmbedder returns zero vectors. Useful for tests or when semantic
// search is not needed.
type NullEmbedder struct {
	dimension int
}

// NewNullEmbedder creates a no-op embedder that produces zero vectors.
func NewNullEmbedder(dimension int) *NullEmbedder {
	if dimension <= 0 {
		dimension = 768
	}
	return &NullEmbedder{dimension: dimension}
}

// Embed returns zero vectors for every input.
func (e *NullEmbedder) Embed(_ context.Context, texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i := range out {
		out[i] = make([]float32, e.dimension)
	}
	return out, nil
}

// Dimension returns the vector dimension this embedder produces.
func (e *NullEmbedder) Dimension() int { return e.dimension }
