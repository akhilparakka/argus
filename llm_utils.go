package argus

import "strings"

// Deterministic LLM params: temperature 0 + fixed seed so the same project
// yields the same component names/roles on every re-index.
var (
	enrichmentTemp float64 = 0
	enrichmentSeed int     = 42
)

func deterministicParams() (*float64, *int) {
	return &enrichmentTemp, &enrichmentSeed
}

// cleanLLMOutput strips markdown fences and extracts the first JSON block
// from raw LLM output.
func cleanLLMOutput(output string) string {
	raw := strings.TrimSpace(output)
	raw = strings.TrimPrefix(raw, "```json")
	raw = strings.TrimPrefix(raw, "```")
	raw = strings.TrimSuffix(raw, "```")
	raw = strings.TrimSpace(raw)

	start := strings.IndexAny(raw, "[{")
	if start < 0 {
		return raw
	}
	closeCh := byte(']')
	if raw[start] == '{' {
		closeCh = '}'
	}
	if end := strings.LastIndexByte(raw, closeCh); end > start {
		return strings.TrimSpace(raw[start : end+1])
	}
	return strings.TrimSpace(raw[start:])
}
