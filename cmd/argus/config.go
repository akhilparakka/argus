package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// Config holds all settings needed to run argus.
type Config struct {
	FalkorDBAddr string `json:"falkordb_addr"`
	GraphName    string `json:"graph_name"`
	TEIURL       string `json:"tei_url"`
	EmbeddingDim int    `json:"embedding_dim"`
	WorkspaceID  string `json:"workspace_id"`
	CodebasePath string `json:"codebase_path"`
	RerankURL    string `json:"rerank_url"`
	RerankToken  string `json:"rerank_token"`
}

func configDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ".argus"
	}
	return filepath.Join(home, ".argus")
}

func configPath() string {
	return filepath.Join(configDir(), "config.json")
}

func loadConfig() (*Config, error) {
	data, err := os.ReadFile(configPath())
	if err != nil {
		return nil, fmt.Errorf("no config found: %w", err)
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("invalid config: %w", err)
	}
	if cfg.CodebasePath == "" {
		return nil, fmt.Errorf("config missing codebase_path")
	}
	return &cfg, nil
}

func (c *Config) save() error {
	if err := os.MkdirAll(configDir(), 0755); err != nil {
		return fmt.Errorf("create config dir: %w", err)
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}
	return os.WriteFile(configPath(), data, 0644)
}
