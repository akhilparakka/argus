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

const (
	defaultTEIEmbedBatchSize = 32
	defaultTEIHTTPTimeout    = 30 * time.Second
)

// TEIEmbedder calls a Text Embeddings Inference (TEI) service.
type TEIEmbedder struct {
	baseURL    string
	dimension  int
	httpClient *http.Client
}

// NewTEIEmbedder creates a TEI embedder with the given endpoint and dimension.
// dimension must match the model loaded in TEI and the FalkorDB vector index.
func NewTEIEmbedder(baseURL string, dimension int) (*TEIEmbedder, error) {
	if baseURL == "" {
		return nil, ErrTEIUnavailable{URL: "", Err: fmt.Errorf("baseURL is empty")}
	}
	if dimension <= 0 {
		return nil, ErrTEIUnavailable{URL: baseURL, Err: fmt.Errorf("dimension must be > 0, got %d", dimension)}
	}
	return &TEIEmbedder{
		baseURL:   baseURL,
		dimension: dimension,
		httpClient: &http.Client{
			Timeout: defaultTEIHTTPTimeout,
		},
	}, nil
}

// NewTEIEmbedderAuto queries TEI for its model dimension and creates an embedder automatically.
func NewTEIEmbedderAuto(baseURL string) (*TEIEmbedder, error) {
	dim, err := FetchTEIDimension(baseURL)
	if err != nil {
		return nil, fmt.Errorf("auto-detect TEI dimension: %w", err)
	}
	return NewTEIEmbedder(baseURL, dim)
}

// PingTEI sends a lightweight request to verify the TEI endpoint is alive.
func PingTEI(baseURL string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", baseURL+"/health", nil)
	if err != nil {
		return fmt.Errorf("create health request: %w", err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("TEI at %s unreachable: %w", baseURL, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("TEI at %s returned status %d", baseURL, resp.StatusCode)
	}
	return nil
}

// Embed generates vectors for the given texts. It batches internally.
func (e *TEIEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	if len(texts) == 0 {
		return nil, nil
	}

	for i, t := range texts {
		if t == "" {
			return nil, fmt.Errorf("text at index %d is empty", i)
		}
	}

	var all [][]float32
	for i := 0; i < len(texts); i += defaultTEIEmbedBatchSize {
		end := i + defaultTEIEmbedBatchSize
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

// Close closes the HTTP client used by this embedder.
func (e *TEIEmbedder) Close() error {
	if e.httpClient != nil {
		e.httpClient.CloseIdleConnections()
	}
	return nil
}

// FetchTEIDimension discovers the model's embedding dimension by sending a
// single probe embedding request and measuring the returned vector length.
func FetchTEIDimension(baseURL string) (int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	payload, err := json.Marshal(struct {
		Inputs string `json:"inputs"`
	}{Inputs: "dimension probe"})
	if err != nil {
		return 0, fmt.Errorf("marshal probe request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, "POST", baseURL+"/embed", bytes.NewReader(payload))
	if err != nil {
		return 0, fmt.Errorf("create probe request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, fmt.Errorf("TEI at %s unreachable: %w", baseURL, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		return 0, fmt.Errorf("TEI at %s returned status %d: %s", baseURL, resp.StatusCode, b)
	}

	var result [][]float64
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return 0, fmt.Errorf("decode probe response: %w", err)
	}
	if len(result) == 0 || len(result[0]) == 0 {
		return 0, fmt.Errorf("TEI returned empty embedding")
	}
	return len(result[0]), nil
}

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
