package argus

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"iter"
	"net/http"
	"strings"
	"time"
)

// OllamaProvider implements LLMProvider using Ollama's native /api/chat endpoint.
type OllamaProvider struct {
	baseURL string
	model   string
	apiKey  string
	client  *http.Client
}

// normalizeOllamaBaseURL strips common API path suffixes from a user-pasted URL.
func normalizeOllamaBaseURL(u string) string {
	u = strings.TrimSuffix(u, "/")
	for _, suffix := range []string{"/api/chat", "/v1/chat/completions", "/v1"} {
		if strings.HasSuffix(u, suffix) {
			u = strings.TrimSuffix(u, suffix)
		}
	}
	return strings.TrimSuffix(u, "/")
}

// NewOllamaProvider creates an Ollama provider.
// baseURL: e.g. "http://localhost:11434" or Ollama Cloud URL.
// model: e.g. "qwen2.5-coder:14b".
// apiKey: optional Bearer token for authenticated endpoints.
func NewOllamaProvider(baseURL, model, apiKey string) *OllamaProvider {
	return &OllamaProvider{
		baseURL: normalizeOllamaBaseURL(baseURL),
		model:   model,
		apiKey:  apiKey,
		client: &http.Client{
			Timeout: 5 * time.Minute,
			Transport: &http.Transport{DisableKeepAlives: true},
		},
	}
}

// ollamaChatRequest is the JSON body for /api/chat.
type ollamaChatRequest struct {
	Model    string             `json:"model"`
	Messages []ollamaMessage    `json:"messages"`
	Stream   bool               `json:"stream"`
	Options  *ollamaChatOptions `json:"options,omitempty"`
}

type ollamaMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type ollamaChatOptions struct {
	Temperature *float64 `json:"temperature,omitempty"`
	Seed        *int     `json:"seed,omitempty"`
}

// ollamaChatResponse is a single streaming line from /api/chat.
type ollamaChatResponse struct {
	Model     string `json:"model"`
	Message   struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	} `json:"message"`
	Done       bool   `json:"done"`
	DoneReason string `json:"done_reason,omitempty"`
}

// Stream sends a chat request to Ollama and yields text-delta events.
func (p *OllamaProvider) Stream(ctx context.Context, params LLMParams) (iter.Seq[*LLMEvent], error) {
	messages := make([]ollamaMessage, 0, len(params.Messages))
	for _, m := range params.Messages {
		messages = append(messages, ollamaMessage{
			Role:    m.Role,
			Content: m.Content,
		})
	}

	reqBody := ollamaChatRequest{
		Model:    p.model,
		Messages: messages,
		Stream:   true,
	}
	if params.Temperature != nil || params.Seed != nil {
		reqBody.Options = &ollamaChatOptions{
			Temperature: params.Temperature,
			Seed:        params.Seed,
		}
	}

	jsonBody, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, "POST", p.baseURL+"/api/chat", bytes.NewReader(jsonBody))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if p.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+p.apiKey)
	}

	resp, err := p.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("do request: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return nil, fmt.Errorf("unexpected status %d: %s", resp.StatusCode, string(body))
	}

	return func(yield func(*LLMEvent) bool) {
		defer resp.Body.Close()
		reader := bufio.NewReader(resp.Body)

		for {
			line, err := reader.ReadString('\n')
			line = strings.TrimRight(line, "\r\n")
			if line == "" {
				if err != nil {
					break
				}
				continue
			}

			var oResp ollamaChatResponse
			if err := json.Unmarshal([]byte(line), &oResp); err != nil {
				if !yield(&LLMEvent{Type: LLMEventError, Error: fmt.Errorf("unmarshal: %w", err)}) {
					return
				}
				continue
			}

			if oResp.Done {
				reason := oResp.DoneReason
				if reason == "" {
					reason = "stop"
				}
				if !yield(&LLMEvent{Type: LLMEventFinish, Delta: reason}) {
					return
				}
				return
			}

			if oResp.Message.Content != "" {
				if !yield(&LLMEvent{Type: LLMEventTextDelta, Delta: oResp.Message.Content}) {
					return
				}
			}

			if err != nil {
				break
			}
		}

		if err != nil && err != io.EOF {
			yield(&LLMEvent{Type: LLMEventError, Error: fmt.Errorf("read: %w", err)})
		}
	}, nil
}

// PingOllama verifies the Ollama endpoint is reachable.
// It checks the /api/tags endpoint (local) or simply that the base URL responds.
// Model availability is checked at runtime when the user actually sends a chat request.
func PingOllama(baseURL, apiKey string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// Build ping URL: normalize then append /api/tags for Ollama instances.
	url := normalizeOllamaBaseURL(baseURL) + "/api/tags"

	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("Ollama at %s unreachable: %w", baseURL, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("Ollama at %s returned %d: %s", baseURL, resp.StatusCode, string(body))
	}
	return nil
}
