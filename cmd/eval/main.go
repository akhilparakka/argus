package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	argus "github.com/akhilparakka/argus"
)

type evalQuestion struct {
	Category string `json:"category"`
	Query    string `json:"query"`
	Expects  string `json:"expects"`
}

type evalResult struct {
	Category     string   `json:"category"`
	Query        string   `json:"query"`
	Expects      string   `json:"expects"`
	DurationMs   int64    `json:"duration_ms"`
	Sources      int      `json:"sources"`
	Components   int      `json:"components"`
	TopScore     float64  `json:"top_score"`
	ContextChars int      `json:"context_chars"`
	ContextLines int      `json:"context_lines"`
	CompLines    int      `json:"comp_lines"`
	SymbolLines  int      `json:"symbol_lines"`
	Context      string   `json:"context"`
	LLMAnswer    string   `json:"llm_answer"`
	LLMChars     int      `json:"llm_chars"`
	Top5         []topHit `json:"top_5"`
	Error        string   `json:"error,omitempty"`
}

type topHit struct {
	Kind          string  `json:"kind"`
	QualifiedName string  `json:"qualified_name"`
	FilePath      string  `json:"file_path"`
	Line          int     `json:"line"`
	Score         float64 `json:"score"`
}

type evalSummary struct {
	Timestamp    string              `json:"timestamp"`
	TotalQueries int                 `json:"total_queries"`
	TotalTimeMs  int64               `json:"total_time_ms"`
	AvgTimeMs    int64               `json:"avg_time_ms"`
	TotalComps   int                 `json:"total_comps"`
	AvgComps     float64             `json:"avg_comps_per_query"`
	ByCategory   map[string]catStats `json:"by_category"`
	Results      []evalResult        `json:"results"`
}

type catStats struct {
	Queries  int     `json:"queries"`
	AvgScore float64 `json:"avg_top_score"`
	AvgComps float64 `json:"avg_components"`
	AvgLines float64 `json:"avg_context_lines"`
}

var questions = []evalQuestion{
	// ── Broad Architecture ──────────────────────────────────────────
	{Category: "Broad Architecture", Query: "What is the general architecture of this project?", Expects: "components, high-level structure"},
	{Category: "Broad Architecture", Query: "How is this codebase organized?", Expects: "components, directory structure"},
	{Category: "Broad Architecture", Query: "What are the main components and how do they interact?", Expects: "components with dependency edges"},
	{Category: "Broad Architecture", Query: "Explain the high-level design of this system", Expects: "components, architecture overview"},
	{Category: "Broad Architecture", Query: "Describe the project structure at a high level", Expects: "components, module organization"},
	{Category: "Broad Architecture", Query: "What design patterns are used in this codebase?", Expects: "plugin pattern, service pattern, interfaces"},
	{Category: "Broad Architecture", Query: "How is the codebase layered? What are the layers?", Expects: "layers: API, agent, services, storage, provider"},

	// ── Component-Specific ──────────────────────────────────────────
	{Category: "Component-Specific", Query: "What does the Agent Orchestrator component do?", Expects: "Agent Orchestrator symbols, description"},
	{Category: "Component-Specific", Query: "Explain the Knowledge Graph component", Expects: "Knowledge Graph symbols, FalkorDB integration"},
	{Category: "Component-Specific", Query: "What is the HTTP API Server responsible for?", Expects: "API server symbols, routing, SSE"},
	{Category: "Component-Specific", Query: "How does the Data Extraction component work?", Expects: "extraction symbols, entity/fact resolution"},
	{Category: "Component-Specific", Query: "What does the Embedding Service do?", Expects: "embedding symbols, TEI integration"},
	{Category: "Component-Specific", Query: "What is the Plugin System and how does it work?", Expects: "plugin interface, interceptor pattern"},
	{Category: "Component-Specific", Query: "Explain the PubSub Broker component", Expects: "publish-subscribe, NATS, event bus"},
	{Category: "Component-Specific", Query: "What does the Skill Registry manage?", Expects: "skill discovery, parsing, registration"},
	{Category: "Component-Specific", Query: "How does the Session Manager work?", Expects: "session state, user sessions"},

	// ── Cross-Cutting Flow ──────────────────────────────────────────
	{Category: "Cross-Cutting Flow", Query: "What happens when a user sends a chat message? Trace the flow", Expects: "API → agent → LLM → response chain"},
	{Category: "Cross-Cutting Flow", Query: "How does the agent system work end to end?", Expects: "agent loop, tool execution, phase management"},
	{Category: "Cross-Cutting Flow", Query: "What is the data flow from user request to LLM response?", Expects: "API handler → agent → provider → stream"},
	{Category: "Cross-Cutting Flow", Query: "How does knowledge extraction work from chat transcripts?", Expects: "extraction pipeline, entity resolution"},
	{Category: "Cross-Cutting Flow", Query: "How does inter-agent delegation work?", Expects: "NATS, delegation, PM→Coder flow"},
	{Category: "Cross-Cutting Flow", Query: "How are tools discovered and executed by the agent?", Expects: "tool registry, MCP, tool execution"},
	{Category: "Cross-Cutting Flow", Query: "How does the agent handle streaming responses?", Expects: "SSE, NATS JetStream, event streaming"},

	// ── Specific Symbol Lookup ──────────────────────────────────────
	{Category: "Specific Symbol Lookup", Query: "Where is the agent run loop implemented?", Expects: "agent.go Run method"},
	{Category: "Specific Symbol Lookup", Query: "Show me the FalkorDB client implementation", Expects: "FalkorClient struct and methods"},
	{Category: "Specific Symbol Lookup", Query: "Where is the SSE streaming handler?", Expects: "sse.go handler"},
	{Category: "Specific Symbol Lookup", Query: "What interfaces exist for LLM providers?", Expects: "LLMProvider interface"},
	{Category: "Specific Symbol Lookup", Query: "Where is the NATS listener for agent delegation?", Expects: "nats_listener.go, StartCoderListener"},
	{Category: "Specific Symbol Lookup", Query: "Show me the context token tracking implementation", Expects: "token counting, context management"},
	{Category: "Specific Symbol Lookup", Query: "Where are the MCP tool definitions?", Expects: "MCP tools, tool registration"},

	// ── Dependency / Relationship ───────────────────────────────────
	{Category: "Dependency/Relationship", Query: "What components depend on the Knowledge Graph?", Expects: "upstream components of Knowledge Graph"},
	{Category: "Dependency/Relationship", Query: "What does the Agent Orchestrator depend on?", Expects: "downstream components of Agent Orchestrator"},
	{Category: "Dependency/Relationship", Query: "Which components use the Ollama Provider?", Expects: "upstream components of Ollama Provider"},
	{Category: "Dependency/Relationship", Query: "What is the dependency chain from API to LLM?", Expects: "API → agent → provider → LLM chain"},
	{Category: "Dependency/Relationship", Query: "Which components talk to the database?", Expects: "Postgres, graph DB clients"},
	{Category: "Dependency/Relationship", Query: "What services does the agent depend on?", Expects: "session, message, workspace, skills"},

	// ── Code Quality / Patterns ─────────────────────────────────────
	{Category: "Code Quality/Patterns", Query: "What interfaces are defined in this project?", Expects: "Plugin, BaseAgent, LLMProvider, Service interfaces"},
	{Category: "Code Quality/Patterns", Query: "How is error handling done in this codebase?", Expects: "error wrapping, error types"},
	{Category: "Code Quality/Patterns", Query: "What concurrency patterns are used?", Expects: "goroutines, channels, mutexes, errgroup"},
	{Category: "Code Quality/Patterns", Query: "How is configuration managed across the project?", Expects: "config structs, env vars, toml"},
	{Category: "Code Quality/Patterns", Query: "What testing patterns are used?", Expects: "test utilities, NATS test helpers, mocks"},

	// ── Agent System Deep Dive ──────────────────────────────────────
	{Category: "Agent System", Query: "How does the ReAct agent loop work step by step?", Expects: "agent loop, tool execution, plugin hooks, token budget"},
	{Category: "Agent System", Query: "What plugins exist and how do they intercept agent operations?", Expects: "Plugin interface, ApprovalPlugin, TelemetryPlugin"},
	{Category: "Agent System", Query: "How does the PM agent differ from the Coder agent?", Expects: "PM phases, Coder tools, role-specific prompts"},
	{Category: "Agent System", Query: "How does the agent manage its token budget?", Expects: "ContextBudget, token counting, overflow detection"},
	{Category: "Agent System", Query: "How does message pruning work in the agent?", Expects: "PruneMessages, tool result offloading"},

	// ── Knowledge Graph Deep Dive ───────────────────────────────────
	{Category: "Knowledge Graph", Query: "How does the batch extraction pipeline work?", Expects: "Worker, message buffering, batch flush, LLM extraction"},
	{Category: "Knowledge Graph", Query: "How does entity resolution handle duplicates?", Expects: "EntityResolver, semantic search, LLM merge decisions"},
	{Category: "Knowledge Graph", Query: "How does the ontology system define domain vocabularies?", Expects: "Ontology struct, EntityType, Relation, role-specific ontologies"},
	{Category: "Knowledge Graph", Query: "How does the context retrieval pipeline fuse search results?", Expects: "ContextBuilder, semantic+BM25, RRF fusion"},

	// ── API & Streaming Deep Dive ───────────────────────────────────
	{Category: "API & Streaming", Query: "What HTTP endpoints does the API server expose?", Expects: "routes, sessions, chat, workspaces, SSE"},
	{Category: "API & Streaming", Query: "How does SSE event streaming work with NATS?", Expects: "JetStream, session events, reconnect replay"},
	{Category: "API & Streaming", Query: "What event types are streamed during an agent run?", Expects: "TextDelta, ToolCalled, ToolSuccess, Finish, Error"},

	// ── Provider Deep Dive ──────────────────────────────────────────
	{Category: "Providers", Query: "How does the Ollama provider stream responses?", Expects: "OllamaCloudProvider, /api/chat, NDJSON streaming"},
	{Category: "Providers", Query: "How does the OpenAI provider differ from Ollama?", Expects: "OpenAIProvider, OpenAI SDK, telemetry spans"},

	// ── Storage Deep Dive ───────────────────────────────────────────
	{Category: "Storage", Query: "What does FalkorDB store vs PostgreSQL?", Expects: "graph entities/facts vs sessions/messages/resources"},
	{Category: "Storage", Query: "How does the FalkorDB schema and index creation work?", Expects: "Schema(), range indexes, vector indexes, BM25"},

	// ── MCP & Skills Deep Dive ──────────────────────────────────────
	{Category: "MCP & Skills", Query: "How does MCP tool discovery and execution work?", Expects: "MCPManager, server connections, tool execution"},
	{Category: "MCP & Skills", Query: "How does the skill registry find and parse SKILL.md files?", Expects: "Registry, YAML frontmatter, global+project paths"},

	// ── Narrow / Pinpoint Questions ──────────────────────────────────
	{Category: "Narrow/Pinpoint", Query: "What does the dualHandler struct do?", Expects: "log routing, api.log vs extraction.log"},
	{Category: "Narrow/Pinpoint", Query: "What is the InvocationContext and what does it carry?", Expects: "SessionID, services, NATS connections"},
	{Category: "Narrow/Pinpoint", Query: "What does the DelegationSource function return?", Expects: "source agent name from context"},
	{Category: "Narrow/Pinpoint", Query: "What is the ClonePrefix constant used for?", Expects: "clone session identification"},
	{Category: "Narrow/Pinpoint", Query: "What does the PropagatingSpanProcessor do?", Expects: "copies trace attributes to child spans"},
	{Category: "Narrow/Pinpoint", Query: "What does the Kreuzberg service do?", Expects: "document extraction, PDF/Office/OCR"},
	{Category: "Narrow/Pinpoint", Query: "What does the file tracker service track?", Expects: "file reads per session, write conflict detection"},
	{Category: "Narrow/Pinpoint", Query: "What does the PMPhaseToolMap define?", Expects: "phase-to-tool mapping for PM agent"},
}

func main() {
	workspaceID := "default"
	if len(os.Args) > 1 {
		workspaceID = os.Args[1]
	}

	llmBaseURL := ""
	llmModel := ""
	llmAPIKey := ""
	if cfg, err := loadLLMConfig(); err == nil {
		llmBaseURL = cfg.LLMBaseURL
		llmModel = cfg.LLMModel
		llmAPIKey = cfg.LLMAPIKey
	}

	engine, err := argus.New(argus.Config{
		FalkorDBAddr: "localhost:6382",
		TEIURL:       "http://localhost:8085",
		GraphName:    "argus",
		RerankURL:    "http://localhost:8086",
		LLMBaseURL:   llmBaseURL,
		LLMModel:     llmModel,
		LLMAPIKey:    llmAPIKey,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "engine init: %v\n", err)
		os.Exit(1)
	}
	defer engine.Close()

	ctx := context.Background()
	sep := strings.Repeat("═", 80)
	thin := strings.Repeat("─", 80)

	fmt.Println()
	fmt.Println("╔" + strings.Repeat("═", 78) + "╗")
	fmt.Println("║" + center("ARGUS RETRIEVAL EVALUATION", 78) + "║")
	fmt.Println("║" + center(fmt.Sprintf("Terminalator Codebase — %d queries", len(questions)), 78) + "║")
	if llmModel != "" {
		fmt.Println("║" + center(fmt.Sprintf("LLM: %s", llmModel), 78) + "║")
	}
	fmt.Println("╚" + strings.Repeat("═", 78) + "╝")

	categoryResults := make(map[string][]float64)
	categoryComps := make(map[string][]int)
	categoryLines := make(map[string][]int)
	var totalTime time.Duration
	var totalComps int
	var totalQueries int
	var results []evalResult

	for i, q := range questions {
		fmt.Printf("\n%s\n", sep)
		fmt.Printf("  Q%-2d  [%s]\n", i+1, q.Category)
		fmt.Printf("  Query:   %s\n", q.Query)
		fmt.Printf("  Expects: %s\n", q.Expects)
		fmt.Printf("%s\n", thin)

		start := time.Now()
		result, err := engine.Ask(ctx, q.Query, workspaceID)
		elapsed := time.Since(start)
		totalTime += elapsed

		er := evalResult{
			Category:   q.Category,
			Query:      q.Query,
			Expects:    q.Expects,
			DurationMs: elapsed.Milliseconds(),
		}

		if err != nil {
			fmt.Printf("  ✗ ERROR: %v\n", err)
			er.Error = err.Error()
			results = append(results, er)
			continue
		}
		totalQueries++

		compCount := 0
		topScore := 0.0
		for j, n := range result.Sources {
			if n.Kind == "component" {
				compCount++
			}
			if j == 0 {
				topScore = n.Score
			}
		}
		totalComps += compCount

		er.Sources = len(result.Sources)
		er.Components = compCount
		er.TopScore = topScore
		er.Context = result.Context
		er.LLMAnswer = result.Answer
		er.LLMChars = len(result.Answer)

		fmt.Printf("  ⏱  %v | Sources: %d | Components: %d | Top score: %.4f | Answer: %d chars\n",
			elapsed.Round(time.Millisecond), len(result.Sources), compCount, topScore, len(result.Answer))
		fmt.Printf("  %s\n", thin)

		limit := 5
		if len(result.Sources) < limit {
			limit = len(result.Sources)
		}
		for j := 0; j < limit; j++ {
			n := result.Sources[j]
			marker := " "
			if n.Kind == "component" {
				marker = "✓"
			}
			fmt.Printf("  %s [%d] %-12s %-45s %s:%d",
				marker, j+1, n.Kind, truncate(n.QualifiedName, 45), n.FilePath, n.StartLine)
			if n.Score > 0 {
				fmt.Printf("  (%.4f)", n.Score)
			}
			fmt.Println()

			er.Top5 = append(er.Top5, topHit{
				Kind:          n.Kind,
				QualifiedName: n.QualifiedName,
				FilePath:      n.FilePath,
				Line:          n.StartLine,
				Score:         n.Score,
			})
		}
		if len(result.Sources) > limit {
			fmt.Printf("       ... and %d more\n", len(result.Sources)-limit)
		}

		lines := strings.Split(result.Context, "\n")
		compSectionEnd := 0
		for li, line := range lines {
			if strings.Contains(line, "RELEVANT CODE SYMBOLS") {
				compSectionEnd = li
				break
			}
		}
		er.ContextChars = len(result.Context)
		er.ContextLines = len(lines)
		er.CompLines = compSectionEnd
		er.SymbolLines = len(lines) - compSectionEnd

		fmt.Printf("  Context: %d chars, %d lines (components: %d, symbols: %d)\n",
			len(result.Context), len(lines), compSectionEnd, len(lines)-compSectionEnd)

		// Show first 3 lines of LLM answer
		answerLines := strings.Split(result.Answer, "\n")
		preview := 3
		if len(answerLines) < preview {
			preview = len(answerLines)
		}
		for j := 0; j < preview; j++ {
			fmt.Printf("  → %s\n", truncate(answerLines[j], 76))
		}
		if len(answerLines) > preview {
			fmt.Printf("  → ... (%d more lines)\n", len(answerLines)-preview)
		}

		categoryResults[q.Category] = append(categoryResults[q.Category], topScore)
		categoryComps[q.Category] = append(categoryComps[q.Category], compCount)
		categoryLines[q.Category] = append(categoryLines[q.Category], len(lines))
		results = append(results, er)
	}

	// ── Summary ──────────────────────────────────────────────────────
	fmt.Printf("\n%s\n", sep)
	fmt.Println("  SUMMARY")
	fmt.Printf("%s\n", sep)
	fmt.Printf("  Total queries:     %d\n", totalQueries)
	fmt.Printf("  Total time:        %v\n", totalTime.Round(time.Millisecond))
	fmt.Printf("  Avg time:          %v\n", (totalTime / time.Duration(totalQueries)).Round(time.Millisecond))
	fmt.Printf("  Total components:  %d (avg %.1f per query)\n", totalComps, float64(totalComps)/float64(totalQueries))
	fmt.Println()

	byCategory := make(map[string]catStats)
	for cat, scores := range categoryResults {
		avg := 0.0
		for _, s := range scores {
			avg += s
		}
		avg /= float64(len(scores))

		avgC := 0.0
		for _, c := range categoryComps[cat] {
			avgC += float64(c)
		}
		avgC /= float64(len(categoryComps[cat]))

		avgL := 0.0
		for _, l := range categoryLines[cat] {
			avgL += float64(l)
		}
		avgL /= float64(len(categoryLines[cat]))

		byCategory[cat] = catStats{
			Queries:  len(scores),
			AvgScore: avg,
			AvgComps: avgC,
			AvgLines: avgL,
		}
		fmt.Printf("  %-25s  %d queries  avg score: %.4f  avg comps: %.1f  avg lines: %.0f\n",
			cat, len(scores), avg, avgC, avgL)
	}
	fmt.Println()

	// ── Save JSON ────────────────────────────────────────────────────
	summary := evalSummary{
		Timestamp:    time.Now().Format(time.RFC3339),
		TotalQueries: totalQueries,
		TotalTimeMs:  totalTime.Milliseconds(),
		AvgTimeMs:    (totalTime / time.Duration(totalQueries)).Milliseconds(),
		TotalComps:   totalComps,
		AvgComps:     float64(totalComps) / float64(totalQueries),
		ByCategory:   byCategory,
		Results:      results,
	}

	evalDir := filepath.Join("cmd", "eval", "results")
	os.MkdirAll(evalDir, 0755)
	ts := time.Now().Format("20060102_150405")
	jsonFile := filepath.Join(evalDir, fmt.Sprintf("eval_%s.json", ts))
	data, _ := json.MarshalIndent(summary, "", "  ")
	os.WriteFile(jsonFile, data, 0644)
	fmt.Printf("  JSON saved to %s\n", jsonFile)

	// ── Save Markdown ─────────────────────────────────────────────────
	mdFile := filepath.Join(evalDir, fmt.Sprintf("eval_%s.md", ts))
	var md strings.Builder
	md.WriteString("# Argus Retrieval Evaluation\n\n")
	md.WriteString(fmt.Sprintf("**Date:** %s  \n", time.Now().Format("2006-01-02 15:04:05")))
	md.WriteString(fmt.Sprintf("**Queries:** %d  \n", totalQueries))
	if llmModel != "" {
		md.WriteString(fmt.Sprintf("**LLM:** %s  \n", llmModel))
	}
	md.WriteString(fmt.Sprintf("**Avg time:** %dms  \n", (totalTime/time.Duration(totalQueries)).Milliseconds()))
	md.WriteString(fmt.Sprintf("**Avg context:** %.0f lines  \n\n", float64(totalLines(results))/float64(totalQueries)))

	md.WriteString("## Category Summary\n\n")
	md.WriteString("| Category | Queries | Avg Score | Avg Comps | Avg Lines |\n")
	md.WriteString("|----------|---------|-----------|-----------|----------|\n")
	for cat, stats := range byCategory {
		md.WriteString(fmt.Sprintf("| %s | %d | %.4f | %.1f | %.0f |\n",
			cat, stats.Queries, stats.AvgScore, stats.AvgComps, stats.AvgLines))
	}
	md.WriteString("\n---\n\n")

	for i, r := range results {
		md.WriteString(fmt.Sprintf("## Q%d: %s\n\n", i+1, r.Query))
		md.WriteString(fmt.Sprintf("**Category:** %s | **Expected:** %s | **Time:** %dms | **Sources:** %d | **Score:** %.4f\n\n",
			r.Category, r.Expects, r.DurationMs, r.Sources, r.TopScore))

		if r.Error != "" {
			md.WriteString(fmt.Sprintf("**ERROR:** %s\n\n", r.Error))
			continue
		}

		md.WriteString("### Top 5 Sources\n\n")
		for j, h := range r.Top5 {
			md.WriteString(fmt.Sprintf("%d. `[%s]` **%s** — `%s:%d` (%.4f)\n",
				j+1, h.Kind, h.QualifiedName, h.FilePath, h.Line, h.Score))
		}

		md.WriteString(fmt.Sprintf("\n### Context (%d chars, %d lines)\n\n", r.ContextChars, r.ContextLines))
		ctx := strings.TrimSpace(r.Context)
		if ctx == "" {
			md.WriteString("*(no context)*\n")
		} else {
			md.WriteString("```\n" + ctx + "\n```\n")
		}

		md.WriteString("\n### LLM Answer\n\n")
		answer := strings.TrimSpace(r.LLMAnswer)
		if answer == "" {
			md.WriteString("*(no answer)*\n")
		} else {
			md.WriteString(answer + "\n")
		}

		md.WriteString("\n---\n\n")
	}

	os.WriteFile(mdFile, []byte(md.String()), 0644)
	fmt.Printf("  Markdown saved to %s\n", mdFile)
}

func totalLines(results []evalResult) int {
	var n int
	for _, r := range results {
		n += r.ContextLines
	}
	return n
}

type llmConfig struct {
	LLMBaseURL string `json:"llm_base_url"`
	LLMModel   string `json:"llm_model"`
	LLMAPIKey  string `json:"llm_api_key"`
}

func loadLLMConfig() (*llmConfig, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(filepath.Join(home, ".argus", "config.json"))
	if err != nil {
		return nil, err
	}
	var cfg llmConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, err
	}
	if cfg.LLMBaseURL == "" {
		return nil, fmt.Errorf("no llm configured")
	}
	return &cfg, nil
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max-3] + "..."
}

func center(s string, width int) string {
	pad := (width - len(s)) / 2
	if pad < 0 {
		pad = 0
	}
	return strings.Repeat(" ", pad) + s + strings.Repeat(" ", width-len(s)-pad)
}
