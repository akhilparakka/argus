package main

import (
	"fmt"
	"os"

	tea "github.com/charmbracelet/bubbletea"

	argus "github.com/akhilparakka/argus"
	"github.com/akhilparakka/argus/cmd/argus/ui"
)

func main() {
	// Subcommand: "argus init" forces re-run of setup
	if len(os.Args) > 1 && os.Args[1] == "init" {
		cfg, err := runSetup()
		if err != nil {
			fmt.Fprintf(os.Stderr, "setup failed: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("\nConfig saved to %s\n", configPath())
		fmt.Printf("Codebase: %s\n", cfg.CodebasePath)
		fmt.Println("Run 'argus' to start indexing and querying.")
		return
	}

	// Load or create config
	cfg, err := loadConfig()
	if err != nil {
		fmt.Println("No config found. Running interactive setup...")
		fmt.Println()
		cfg, err = runSetup()
		if err != nil {
			fmt.Fprintf(os.Stderr, "setup failed: %v\n", err)
			os.Exit(1)
		}
	}

	// Connect to FalkorDB
	client, err := argus.NewFalkorClient(cfg.FalkorDBAddr, cfg.GraphName)
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to connect to FalkorDB at %s: %v\n", cfg.FalkorDBAddr, err)
		os.Exit(1)
	}
	defer client.Close()

	// Create embedder
	var embedder argus.Embedder
	nullEmbed := false
	if cfg.TEIURL == "" {
		embedder = argus.NewNullEmbedder(cfg.EmbeddingDim)
		nullEmbed = true
	} else {
		embedder = argus.NewTEIEmbedder(cfg.TEIURL, cfg.EmbeddingDim)
	}

	// Set rerank env vars (retrieval.go reads from os.Getenv)
	if cfg.RerankURL != "" {
		os.Setenv("RERANK_URL", cfg.RerankURL)
	}
	if cfg.RerankToken != "" {
		os.Setenv("RERANK_TOKEN", cfg.RerankToken)
	}

	// Launch TUI
	tuiCfg := ui.TUIConfig{
		CodebasePath: cfg.CodebasePath,
		WorkspaceID:  cfg.WorkspaceID,
		NullEmbed:    nullEmbed,
	}
	m := ui.NewTUIModel(tuiCfg, client, embedder)
	p := tea.NewProgram(m, tea.WithAltScreen())
	if _, err := p.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "TUI error: %v\n", err)
		os.Exit(1)
	}
}

// runSetup runs the interactive form and saves the config.
func runSetup() (*Config, error) {
	result, err := ui.RunSetup()
	if err != nil {
		return nil, err
	}

	cfg := &Config{
		FalkorDBAddr: result.FalkorDBAddr,
		GraphName:    result.GraphName,
		TEIURL:       result.TEIURL,
		EmbeddingDim: result.EmbeddingDim,
		WorkspaceID:  result.WorkspaceID,
		CodebasePath: result.CodebasePath,
		RerankURL:    result.RerankURL,
		RerankToken:  result.RerankToken,
	}

	if err := cfg.save(); err != nil {
		return nil, fmt.Errorf("save config: %w", err)
	}

	return cfg, nil
}
