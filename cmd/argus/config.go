package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// Default service URLs matching docker-compose.yml.
const (
	DefaultFalkorDBAddr = "localhost:6382"
	DefaultGraphName    = "argus"
	DefaultTEIURL       = "http://localhost:8085"
	DefaultRerankURL    = "http://localhost:8086"
	DefaultWorkspaceID  = "default"
)

// Config holds user-specific settings persisted to disk.
type Config struct {
	CodebasePath string `json:"codebase_path"`
	LLMBaseURL   string `json:"llm_base_url"`
	LLMModel     string `json:"llm_model"`
	LLMAPIKey    string `json:"llm_api_key"`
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
