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

	// Connect to FalkorDB (constant from docker-compose)
	client, err := argus.NewFalkorClient(DefaultFalkorDBAddr, DefaultGraphName)
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to connect to FalkorDB at %s: %v\n", DefaultFalkorDBAddr, err)
		fmt.Fprintln(os.Stderr, "\nHint: Is docker compose running? Try: docker compose up -d")
		os.Exit(1)
	}
	defer client.Close()

	// Create embedder — auto-detect dimension from TEI (constant from docker-compose)
	embedder, err := argus.NewTEIEmbedderAuto(DefaultTEIURL)
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to create embedder: %v\n", err)
		fmt.Fprintln(os.Stderr, "\nHint: Is the TEI container running? Try: docker compose up -d")
		os.Exit(1)
	}

	// Launch TUI — services are constants, only LLM + codebase are user config
	tuiCfg := ui.TUIConfig{
		CodebasePath:    cfg.CodebasePath,
		WorkspaceID:     DefaultWorkspaceID,
		LLMBaseURL:      cfg.LLMBaseURL,
		LLMModel:        cfg.LLMModel,
		LLMAPIKey:       cfg.LLMAPIKey,
		RerankURL:       DefaultRerankURL,
		RerankToken:     "",
	}
	m := ui.NewTUIModel(tuiCfg, client, embedder)
	p := tea.NewProgram(m, tea.WithAltScreen())
	if _, err := p.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "TUI error: %v\n", err)
		os.Exit(1)
	}
}

// runSetup runs the interactive form, validates LLM connectivity, and saves the config.
func runSetup() (*Config, error) {
	result, err := ui.RunSetup()
	if err != nil {
		return nil, err
	}

	cfg := &Config{
		CodebasePath: result.CodebasePath,
		LLMBaseURL:   result.LLMBaseURL,
		LLMModel:     result.LLMModel,
		LLMAPIKey:    result.LLMAPIKey,
	}

	// Validate LLM connectivity if configured
	if cfg.LLMBaseURL != "" {
		fmt.Printf("\nChecking LLM connectivity to %s...\n", cfg.LLMBaseURL)
		if err := argus.PingOllama(cfg.LLMBaseURL, cfg.LLMAPIKey); err != nil {
			return nil, fmt.Errorf("LLM ping failed (fix or clear LLM fields and retry): %w", err)
		}
		fmt.Println("✓ LLM endpoint reachable.")
	}

	if err := cfg.save(); err != nil {
		return nil, fmt.Errorf("save config: %w", err)
	}

	return cfg, nil
}
