package ui

import (
	"fmt"
	"os"

	"github.com/charmbracelet/huh"
)

// SetupResult holds the config values collected from the interactive setup form.
type SetupResult struct {
	FalkorDBAddr string
	GraphName    string
	TEIURL       string
	EmbeddingDim int
	WorkspaceID  string
	CodebasePath string
	RerankURL    string
	RerankToken  string
}

// RunSetup runs the interactive huh form and returns collected config values.
func RunSetup() (*SetupResult, error) {
	cfg := &SetupResult{
		FalkorDBAddr: "localhost:6379",
		GraphName:    "argus",
		EmbeddingDim: 768,
		WorkspaceID:  "default",
	}

	if cwd, err := os.Getwd(); err == nil {
		cfg.CodebasePath = cwd
	}

	dimStr := "768"

	form := huh.NewForm(
		huh.NewGroup(
			huh.NewInput().
				Title("FalkorDB Address").
				Description("host:port for FalkorDB").
				Value(&cfg.FalkorDBAddr),
			huh.NewInput().
				Title("Graph Name").
				Description("Name of the graph in FalkorDB").
				Value(&cfg.GraphName),
		).Title("Database"),

		huh.NewGroup(
			huh.NewInput().
				Title("TEI URL").
				Description("Text Embeddings Inference endpoint (leave empty to disable semantic search)").
				Value(&cfg.TEIURL),
			huh.NewInput().
				Title("Embedding Dimension").
				Description("Vector dimension (768 for bge-base)").
				Value(&dimStr),
		).Title("Embeddings"),

		huh.NewGroup(
			huh.NewInput().
				Title("Codebase Path").
				Description("Path to the codebase to index").
				Validate(func(s string) error {
					if s == "" {
						return fmt.Errorf("codebase path is required")
					}
					info, err := os.Stat(s)
					if err != nil {
						return fmt.Errorf("path does not exist: %s", s)
					}
					if !info.IsDir() {
						return fmt.Errorf("not a directory: %s", s)
					}
					return nil
				}).
				Value(&cfg.CodebasePath),
			huh.NewInput().
				Title("Workspace ID").
				Description("Identifier for this workspace").
				Value(&cfg.WorkspaceID),
		).Title("Project"),

		huh.NewGroup(
			huh.NewInput().
				Title("Rerank URL").
				Description("Cross-encoder reranking endpoint (optional)").
				Value(&cfg.RerankURL),
			huh.NewInput().
				Title("Rerank Token").
				Description("Bearer token for rerank service (optional)").
				Value(&cfg.RerankToken),
		).Title("Reranking (Optional)"),
	)

	if err := form.Run(); err != nil {
		return nil, err
	}

	dim := 768
	if _, err := fmt.Sscanf(dimStr, "%d", &dim); err == nil {
		cfg.EmbeddingDim = dim
	}

	return cfg, nil
}
