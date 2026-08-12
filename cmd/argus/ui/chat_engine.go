package ui

import (
	"context"
	"fmt"
	"strings"

	argus "github.com/akhilparakka/argus"
)

const codeChatSystemPrompt = `You are a Code Intelligence assistant. Answer questions about the codebase based ONLY on the provided CODE CONTEXT.

Rules:
- Use the code symbols (functions, structs, methods, interfaces) and their doc comments to answer.
- Cite specific file paths and line numbers when relevant.
- Be concise but thorough.
- If the context doesn't contain enough information, say so honestly.`

// ChatEngine runs the full code-chat pipeline: retrieve context → ask LLM → return answer.
type ChatEngine struct {
	builder  *argus.CodeContextBuilder
	provider argus.LLMProvider
}

// NewChatEngine creates a chat engine backed by the given context builder and LLM provider.
// If provider is nil, the engine returns raw retrieval results without LLM synthesis.
func NewChatEngine(builder *argus.CodeContextBuilder, provider argus.LLMProvider) *ChatEngine {
	return &ChatEngine{builder: builder, provider: provider}
}

// ChatResult is the output of a single chat query.
type ChatResult struct {
	Query   string
	Answer  string
	Sources []argus.CodeNode
	Error   string
}

// Ask runs retrieval and optionally calls the LLM to synthesize an answer.
// If no LLM provider is configured, it returns the raw formatted context as the answer.
func (e *ChatEngine) Ask(ctx context.Context, query string, workspaceID string) (ChatResult, error) {
	// 1. Retrieve relevant code context.
	ctxResult, err := e.builder.Build(ctx, argus.CodeContextBuilderParams{
		Query:       query,
		WorkspaceID: workspaceID,
	})
	if err != nil {
		return ChatResult{}, fmt.Errorf("retrieval: %w", err)
	}

	result := ChatResult{
		Query:   query,
		Sources: ctxResult.Nodes,
	}

	// 2. If no LLM, return raw context.
	if e.provider == nil {
		result.Answer = ctxResult.Content
		return result, nil
	}

	// 3. Call LLM with system prompt + context + query.
	userMsg := fmt.Sprintf("%s\n\n---\n\nUser question: %s", ctxResult.Content, query)

	temp := float64(0.3)
	stream, err := e.provider.Stream(ctx, argus.LLMParams{
		Messages: []argus.LLMMessage{
			{Role: "system", Content: codeChatSystemPrompt},
			{Role: "user", Content: userMsg},
		},
		Temperature: &temp,
	})
	if err != nil {
		return ChatResult{}, fmt.Errorf("llm stream: %w", err)
	}

	var answer strings.Builder
	for event := range stream {
		if event.Type == argus.LLMEventTextDelta {
			answer.WriteString(event.Delta)
		}
		if event.Type == argus.LLMEventError {
			return ChatResult{}, fmt.Errorf("llm event error: %w", event.Error)
		}
	}

	result.Answer = answer.String()
	return result, nil
}
