# Argus

[![Go Reference](https://pkg.go.dev/badge/github.com/akhilparakka/argus.svg)](https://pkg.go.dev/github.com/akhilparakka/argus)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

**Argus** is a Go library that indexes source code into a knowledge graph and answers natural language questions about it. It combines semantic search, BM25, call-graph traversal, and cross-encoder reranking to surface relevant symbols with citations.

```go
// 1. Create an engine
engine, _ := argus.New(argus.Config{
    // Required
    FalkorDBAddr: "localhost:6382",
    TEIURL:       "http://localhost:8085",

    // Optional: cross-encoder reranker for sharper relevance scoring
    RerankURL: "http://localhost:8086",

    // Optional: LLM for synthesized answers and component enrichment
    LLMBaseURL: "http://localhost:11434",
    LLMModel:   "llama3.1:8b",
    LLMAPIKey:  "", // set if your LLM requires auth
})
defer engine.Close()

// 2. Index a codebase
result, _ := engine.Indexer.Index(ctx, argus.IndexRequest{Path: "./my-project"})

// 3. Ask a question
answer, _ := engine.Ask(ctx, "How does error handling work?")
fmt.Println(answer.Answer) // synthesized answer with file:line citations
```

## Features

- **Multi-language parsing** — Go, Rust, JavaScript/TypeScript, Python via tree-sitter
- **Hybrid retrieval** — Semantic + BM25 + call-graph BFS, fused with RRF
- **Cross-encoder reranking** — TEI-powered joint relevance scoring
- **Component detection** — Auto-groups symbols into architectural components with dependency edges
- **Component-scoped queries** — Narrow search to a single component and its dependencies
- **Call graph traversal** — Follow caller/callee chains from any function
- **Optional LLM synthesis** — Ollama/OpenAI integration for natural language answers

## Installation

```bash
# CLI (interactive TUI)
go install github.com/akhilparakka/argus/cmd/argus@latest

# Library (import into your own code)
go get github.com/akhilparakka/argus
```

## Quick Start

### 1. Start FalkorDB and TEI

Argus needs two services: **FalkorDB** (graph database) and **TEI** (text embeddings inference).

```bash
# Option A: Docker Compose (local)
docker compose up -d

# Option B: Your own instances
# export FALKORDB_ADDR="falkordb.mydomain.com:6379"
# export TEI_URL="https://tei.mydomain.com"
```

### 2. Create an engine

```go
engine, err := argus.New(argus.Config{
    // Required
    FalkorDBAddr: "localhost:6382",
    TEIURL:       "http://localhost:8085",

    // Optional: LLM for synthesized answers (Ollama, OpenAI, etc.)
    LLMBaseURL: "http://localhost:11434",
    LLMModel:   "llama3.1:8b",
    LLMAPIKey:  "", // set if your LLM requires auth

    // Optional: reranker for sharper relevance scoring
    RerankURL: "http://localhost:8086",
})
if err != nil {
    log.Fatal(err)
}
defer engine.Close()
```

### 3. Index a codebase

```go
result, err := engine.Indexer.Index(ctx, argus.IndexRequest{
    Path: "/path/to/codebase",
})
fmt.Printf("Indexed %d files, %d symbols\n", result.FilesProcessed, result.NodesCreated)
```

### 4. Ask questions

```go
// With LLM configured: returns a synthesized natural language answer
result, _ := engine.Ask(ctx, "How does the agent loop work?")
fmt.Println(result.Answer)

// Without LLM: returns raw formatted context
result, _ := engine.Ask(ctx, "Show me error handling code")
fmt.Println(result.Context) // ranked symbols with file:line citations

// Scoped to a single component
result, _ := engine.Ask(ctx, "What does the embedding service do?",
    &argus.ComponentScope{Name: "Embedding Service"},
)
```

## Configuration

| Field | Required | Default | Description |
|-------|----------|---------|-------------|
| `FalkorDBAddr` | ✅ | — | FalkorDB host:port (Redis protocol) |
| `TEIURL` | ✅ | — | TEI (text-embeddings-inference) endpoint |
| `GraphName` | | `"argus"` | FalkorDB graph name |
| `RerankURL` | | — | Cross-encoder reranker endpoint |
| `RerankToken` | | — | Bearer token for authenticated reranker |
| `LLMBaseURL` | | — | LLM API base URL (Ollama, OpenAI, etc.) |
| `LLMModel` | | — | Model name for LLM synthesis |
| `LLMAPIKey` | | — | API key for authenticated LLM endpoints |
| `Workers` | | `8` | Concurrent indexer workers |
| `SemanticLimit` | | `20` | Semantic search top-K |
| `BM25Limit` | | `20` | BM25 search top-K |
| `CallGraphDepth` | | `2` | Call-graph BFS expansion depth |
| `ResultCap` | | `30` | Final result cap before rerank |

## Low-Level API

For custom pipelines, use the client directly:

```go
// Search APIs
semantic, _ := client.SearchCodeSemantic(ctx, embedding, "", nil, 20)
bm25, _ := client.SearchCodeBM25(ctx, "error handling", "", nil, 20)
cg, _ := client.GetCallGraph(ctx, "pkg.(*Server).Handle", "forward", 3, 0)

// Component APIs
comps, _ := client.GetComponentTree(ctx)
```

## CLI

A terminal UI is included for interactive exploration.

```bash
# Setup (one-time)
argus init

# Run
argus
```

Features: component picker (`Tab`), source expansion (`Ctrl+E`), text copy (`Ctrl+Y`), markdown rendering.

## Graph Schema

**Nodes** (`:Code`): functions, methods, structs, interfaces, files, packages, components.

**Edges**: `DEFINES`, `CALLS`, `IMPLEMENTS`, `IMPORTS`, `CONTAINS`, `PART_OF`, `HAS_METHOD`.

**Indexes**: vector index on `code_embedding`, full-text index on `doc_comment`.

## Development

```bash
git clone https://github.com/akhilparakka/argus
cd argus
docker compose up -d
go test ./...
```

## License

[MIT](LICENSE)
