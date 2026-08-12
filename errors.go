package argus

import (
	"fmt"
	"time"
)

// ── Connection / Service Errors ───────────────────────────────────────────

// ErrFalkorDBUnavailable is returned when FalkorDB cannot be reached.
type ErrFalkorDBUnavailable struct {
	Addr string
	Err  error
}

func (e ErrFalkorDBUnavailable) Error() string {
	return fmt.Sprintf("FalkorDB at %s is unavailable: %v", e.Addr, e.Err)
}

func (e ErrFalkorDBUnavailable) Unwrap() error { return e.Err }

// ErrTEIUnavailable is returned when the Text Embeddings Inference service cannot be reached.
type ErrTEIUnavailable struct {
	URL string
	Err error
}

func (e ErrTEIUnavailable) Error() string {
	return fmt.Sprintf("TEI at %s is unavailable: %v", e.URL, e.Err)
}

func (e ErrTEIUnavailable) Unwrap() error { return e.Err }

// ErrLLMUnavailable is returned when the LLM provider cannot be reached.
type ErrLLMUnavailable struct {
	BaseURL string
	Err     error
}

func (e ErrLLMUnavailable) Error() string {
	return fmt.Sprintf("LLM at %s is unavailable: %v", e.BaseURL, e.Err)
}

func (e ErrLLMUnavailable) Unwrap() error { return e.Err }

// ── Query / Data Errors ──────────────────────────────────────────────────

// ErrEmbeddingFailed is returned when text-to-vector conversion fails.
type ErrEmbeddingFailed struct {
	Cause error
}

func (e ErrEmbeddingFailed) Error() string {
	return fmt.Sprintf("embedding failed: %v", e.Cause)
}

func (e ErrEmbeddingFailed) Unwrap() error { return e.Cause }

// ErrRetrievalTimeout is returned when the retrieval pipeline exceeds its deadline.
type ErrRetrievalTimeout struct {
	Duration time.Duration
}

func (e ErrRetrievalTimeout) Error() string {
	return fmt.Sprintf("retrieval timed out after %v", e.Duration)
}

// ErrWorkspaceNotFound is returned when a workspace has no indexed code.
type ErrWorkspaceNotFound struct {
	WorkspaceID string
}

func (e ErrWorkspaceNotFound) Error() string {
	return fmt.Sprintf("workspace %q has no indexed code", e.WorkspaceID)
}

// ErrSymbolNotFound is returned when a specific symbol cannot be located.
type ErrSymbolNotFound struct {
	QualifiedName string
}

func (e ErrSymbolNotFound) Error() string {
	return fmt.Sprintf("symbol %q not found", e.QualifiedName)
}

// ErrInvalidQuery is returned when the query is empty or too short.
type ErrInvalidQuery struct {
	Query string
}

func (e ErrInvalidQuery) Error() string {
	return fmt.Sprintf("query %q is invalid (empty or too short)", e.Query)
}
