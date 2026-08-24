package argus

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
)

// Config holds all service configuration and tuning parameters for the Argus engine.
type Config struct {
	// Service URLs (required)
	FalkorDBAddr string // e.g. "localhost:6382"
	TEIURL       string // e.g. "http://localhost:8085"

	// Graph name (default: "argus")
	GraphName string

	// Reranker (optional)
	RerankURL   string
	RerankToken string

	// LLM (optional — only for chat synthesis and component enrichment)
	LLMBaseURL string
	LLMModel   string
	LLMAPIKey  string

	// Tuning
	Workers        int // Indexer workers (default 8)
	RRFK           int // RRF k parameter (default 60)
	SemanticLimit  int // Semantic search result limit (default 20)
	BM25Limit      int // BM25 search result limit (default 20)
	CallGraphDepth int // BFS expansion depth (default 2)
	ResultCap      int // Final result cap (default 30)

	// WorkspaceRoot enables text-level verification (dead-code scan) and
	// import-corroborated component dependencies. Empty = legacy behavior.
	WorkspaceRoot string

	// Optional logger for indexer and retrieval diagnostics.
	// If nil, both run silent.
	Logger *slog.Logger
}

// Engine is the fully wired Argus engine with indexing, retrieval, and chat.
type Engine struct {
	Client      *FalkorClient
	Embedder    Embedder
	Indexer     *Indexer
	builder     *CodeContextBuilder // hoisted: one builder, not one per Ask
	llmProvider LLMProvider         // nil unless Config.LLMBaseURL is set
	Config      Config
}

// New creates a fully wired Engine from the given Config.
//
// Construction order matters: the TEI embedder is created first so its
// auto-detected embedding dimension can size the FalkorDB vector index.
// Creating the client first would hardcode the dimension and break every
// embedding write against non-768 TEI models (e.g. bge-m3).
func New(cfg Config) (*Engine, error) {
	if cfg.FalkorDBAddr == "" {
		return nil, fmt.Errorf("argus.Config.FalkorDBAddr is required")
	}
	if cfg.TEIURL == "" {
		return nil, fmt.Errorf("argus.Config.TEIURL is required")
	}
	if cfg.GraphName == "" {
		cfg.GraphName = "argus"
	}
	if cfg.Workers <= 0 {
		cfg.Workers = 8
	}

	embedder, err := NewTEIEmbedderAuto(cfg.TEIURL)
	if err != nil {
		return nil, fmt.Errorf("create TEI embedder: %w", err)
	}

	client, err := NewFalkorClientDim(cfg.FalkorDBAddr, cfg.GraphName, embedder.Dimension())
	if err != nil {
		return nil, fmt.Errorf("connect to FalkorDB: %w", err)
	}

	var idxOpts []IndexerOption
	if cfg.Logger != nil {
		idxOpts = append(idxOpts, WithLogger(cfg.Logger))
	}

	var llmProvider LLMProvider
	if cfg.LLMBaseURL != "" {
		llmProvider = NewOllamaProvider(cfg.LLMBaseURL, cfg.LLMModel, cfg.LLMAPIKey)
		idxOpts = append(idxOpts, WithProvider(llmProvider))
	}

	indexer, err := NewIndexer(client, embedder, cfg.Workers, idxOpts...)
	if err != nil {
		return nil, fmt.Errorf("create indexer: %w", err)
	}

	var builderOpts []BuilderOption
	if cfg.Logger != nil {
		builderOpts = append(builderOpts, WithBuilderLogger(cfg.Logger))
	}
	if cfg.WorkspaceRoot != "" {
		builderOpts = append(builderOpts, WithWorkspaceRoot(cfg.WorkspaceRoot))
	}
	builder := NewCodeContextBuilder(client, embedder, cfg.RerankURL, cfg.RerankToken, builderOpts...)

	return &Engine{
		Client:      client,
		Embedder:    embedder,
		Indexer:     indexer,
		builder:     builder,
		llmProvider: llmProvider,
		Config:      cfg,
	}, nil
}

// Close cleans up all resources held by the Engine.
func (e *Engine) Close() error {
	var errs []string
	if closer, ok := e.Embedder.(interface{ Close() error }); ok {
		if err := closer.Close(); err != nil {
			errs = append(errs, fmt.Sprintf("embedder: %v", err))
		}
	}
	if err := e.Client.Close(); err != nil {
		errs = append(errs, fmt.Sprintf("client: %v", err))
	}
	if len(errs) > 0 {
		return fmt.Errorf("engine close: %s", strings.Join(errs, "; "))
	}
	return nil
}

// CodeChatResult is the output of a single code-chat query.
type CodeChatResult struct {
	Query   string
	Context string // raw context sent to the LLM
	Answer  string // LLM-synthesized answer (or context if no LLM)
	Sources []CodeNode
	Error   string

	// ScopeResolved is false when a ComponentScope was requested but matched
	// no component in the graph (stale name after re-enrichment, typo, or
	// removed directory). Results are then empty for that reason — UIs should
	// refresh their component list instead of showing "not enough context".
	ScopeResolved bool
}

// Ask runs the code retrieval pipeline and optionally calls the LLM to synthesize an answer.
// If no LLM is configured, it returns the raw formatted context as the answer.
// An optional ComponentScope restricts retrieval to symbols belonging to the named component.
func (e *Engine) Ask(ctx context.Context, query string, scope ...*ComponentScope) (CodeChatResult, error) {
	params := CodeContextBuilderParams{
		Query: query,
	}
	if len(scope) > 0 && scope[0] != nil {
		params.Scope = scope[0]
	}

	ctxResult, err := e.builder.Build(ctx, params)
	if err != nil {
		return CodeChatResult{}, fmt.Errorf("retrieval: %w", err)
	}

	result := CodeChatResult{
		Query:         query,
		Context:       ctxResult.Content,
		Sources:       ctxResult.Nodes,
		ScopeResolved: ctxResult.ScopeResolved,
	}

	if e.llmProvider == nil {
		result.Answer = ctxResult.Content
		return result, nil
	}

	userMsg := fmt.Sprintf("%s\n\n---\n\nUser question: %s", ctxResult.Content, query)

	temp := float64(0.3)
	stream, err := e.llmProvider.Stream(ctx, LLMParams{
		Messages: []LLMMessage{
			{Role: "system", Content: CodeChatSystemPrompt},
			{Role: "user", Content: userMsg},
		},
		Temperature: &temp,
	})
	if err != nil {
		return CodeChatResult{}, fmt.Errorf("llm stream: %w", err)
	}

	var answer strings.Builder
	for event := range stream {
		if event.Type == LLMEventTextDelta {
			answer.WriteString(event.Delta)
		}
		if event.Type == LLMEventError {
			return CodeChatResult{}, fmt.Errorf("llm event error: %w", event.Error)
		}
	}

	result.Answer = answer.String()
	return result, nil
}

// CodeChatSystemPrompt instructs the synthesis LLM to answer strictly from
// retrieved code context. Exported so downstream chat implementations
// (TUI, Terminalator) share one prompt instead of drifting copies.
const CodeChatSystemPrompt = `You are a Code Intelligence assistant. Answer questions about the codebase using ONLY the provided CODE CONTEXT.

Rules:
- Be concise. Prefer short answers over long explanations.
- Cite file paths and line numbers when available.
- If the context doesn't contain enough information to answer, say "Not enough context to answer" and stop.
- Do not speculate, infer, or fabricate information not present in the context.`
