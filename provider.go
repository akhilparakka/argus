package argus

import (
	"context"
	"iter"
)

// LLMProvider is the interface for LLM backends used during component enrichment.
// Implement this with Ollama, OpenAI, Anthropic, or any other provider.
type LLMProvider interface {
	Stream(ctx context.Context, params LLMParams) (iter.Seq[*LLMEvent], error)
}

// LLMParams configures an LLM completion request.
type LLMParams struct {
	Messages    []LLMMessage
	Temperature *float64
	Seed        *int
}

// LLMMessage is a single message in an LLM conversation.
type LLMMessage struct {
	Role    string // "user", "assistant", "system"
	Content string
}

// LLMEventType identifies the kind of streaming event.
type LLMEventType string

const (
	LLMEventTextDelta LLMEventType = "text_delta"
	LLMEventFinish    LLMEventType = "finish"
	LLMEventError     LLMEventType = "error"
)

// LLMEvent is a single streaming event from an LLM provider.
type LLMEvent struct {
	Type  LLMEventType
	Delta string
	Error error
}
