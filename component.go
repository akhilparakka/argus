package argus

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
)

// Component enrichment tuning constants.
const (
	defaultComponentEnrichmentBatchSize = 40
	defaultMaxSymbolsPerComponent       = 20
)

// DetectComponents groups symbols by directory into component CodeNodes.
// Each unique directory becomes a component. The name is set to the relative
// directory path; if an LLM provider is configured the indexer overwrites it
// with a human-readable name via EnrichComponents.
func DetectComponents(nodes []CodeNode, rootPath string) []CodeNode {
	dirSymbols := make(map[string][]string)
	for _, n := range nodes {
		if n.Kind == "file" || n.Kind == "component" {
			continue
		}
		dir := filepath.Dir(n.FilePath)
		if dir == "" || dir == "." {
			dir = rootPath
		}
		dirSymbols[dir] = append(dirSymbols[dir], n.QualifiedName)
	}

	var components []CodeNode
	for dir := range dirSymbols {
		rel, err := filepath.Rel(rootPath, dir)
		if err != nil || rel == "." {
			rel = filepath.Base(dir)
		}
		name := filepath.ToSlash(rel)

		components = append(components, CodeNode{
			Name:          name,
			QualifiedName: "component:" + name,
			Kind:          "component",
			FilePath:      dir,
		})
	}
	return components
}

// EnrichComponents calls the LLM once with a batched prompt to generate
// human-readable names, roles, and descriptions for each component.
// Returns a map from directory path → enrichment. On failure the caller
// should keep the path-based names.
func EnrichComponents(
	ctx context.Context,
	p LLMProvider,
	components []CodeNode,
	symbolSummaries map[string][]string,
) (map[string]ComponentEnrichment, error) {
	if len(components) == 0 {
		return nil, nil
	}

	const batchSize = defaultComponentEnrichmentBatchSize
	result := make(map[string]ComponentEnrichment, len(components))

	for i := 0; i < len(components); i += batchSize {
		end := i + batchSize
		if end > len(components) {
			end = len(components)
		}
		batch := components[i:end]

		enrichments, err := enrichBatch(ctx, p, batch, symbolSummaries)
		if err != nil {
			return nil, fmt.Errorf("batch %d-%d: %w", i, end, err)
		}
		for k, v := range enrichments {
			result[k] = v
		}
	}

	return result, nil
}

func enrichBatch(
	ctx context.Context,
	p LLMProvider,
	components []CodeNode,
	symbolSummaries map[string][]string,
) (map[string]ComponentEnrichment, error) {
	prompt := buildEnrichmentPrompt(components, symbolSummaries)

	temp, seed := deterministicParams()
	stream, err := p.Stream(ctx, LLMParams{
		Messages: []LLMMessage{{
			Role:    "user",
			Content: prompt,
		}},
		Temperature: temp,
		Seed:        seed,
	})
	if err != nil {
		return nil, fmt.Errorf("stream: %w", err)
	}

	var sb strings.Builder
	for event := range stream {
		if event.Type == LLMEventTextDelta {
			sb.WriteString(event.Delta)
		}
	}

	raw := cleanLLMOutput(sb.String())
	if raw == "" || raw == "[]" {
		return nil, fmt.Errorf("empty LLM response")
	}

	var enrichments []ComponentEnrichment
	if err := json.Unmarshal([]byte(raw), &enrichments); err != nil {
		return nil, fmt.Errorf("parse LLM response: %w (raw: %.200s)", err, raw)
	}

	// Build lookup by directory path
	result := make(map[string]ComponentEnrichment, len(enrichments))
	for _, e := range enrichments {
		if e.Dir == "" || e.Name == "" {
			continue
		}
		// Match against component FilePath — the LLM returns relative paths,
		// so try matching both the raw dir and against each component's FilePath.
		for _, comp := range components {
			rel, _ := filepath.Rel(filepath.Dir(comp.FilePath), comp.FilePath)
			compRel := filepath.ToSlash(comp.Name) // Name is already the relative path
			if e.Dir == compRel || e.Dir == comp.FilePath || e.Dir == rel {
				result[comp.FilePath] = e
				break
			}
		}
	}

	slog.Debug("[EnrichComponents] batch done",
		"requested", len(components),
		"enriched", len(result))

	return result, nil
}

func buildEnrichmentPrompt(components []CodeNode, symbolSummaries map[string][]string) string {
	var b strings.Builder

	b.WriteString(`You are analyzing a software project's directory structure to generate human-readable component metadata.

For each directory listed below, produce a JSON array entry with:
- "dir": the directory path exactly as given
- "name": a concise human-readable name (2-4 words, e.g. "HTTP API Server", "Build System", "Sensor Driver", "Game Loop", "Memory Allocator")
- "role": a short label describing what this component does (1-2 words, e.g. "HTTP API", "Data Store", "CLI Tool", "Test Suite", "Auth Service")
- "description": one sentence describing the component's purpose

Return ONLY a JSON array. No markdown, no explanation.

Directories and their symbols:
`)

	for _, comp := range components {
		relPath := comp.Name // Name is the relative path
		symbols := symbolSummaries[comp.FilePath]

		fmt.Fprintf(&b, "\n--- %s ---\n", relPath)
		limit := defaultMaxSymbolsPerComponent
		if len(symbols) < limit {
			limit = len(symbols)
		}
		for _, sym := range symbols[:limit] {
			fmt.Fprintf(&b, "  %s\n", sym)
		}
		if len(symbols) > defaultMaxSymbolsPerComponent {
			fmt.Fprintf(&b, "  ... and %d more symbols\n", len(symbols)-defaultMaxSymbolsPerComponent)
		}
	}

	return b.String()
}
