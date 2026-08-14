# Argus

[![Go Reference](https://pkg.go.dev/badge/github.com/akhilparakka/argus.svg)](https://pkg.go.dev/github.com/akhilparakka/argus)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

**Argus** is a Go library that indexes source code into a knowledge graph and answers natural language questions about it. It combines semantic search, BM25, call-graph traversal, and cross-encoder reranking to surface relevant symbols with citations.

```go
// Index your codebase
result, _ := indexer.Index(ctx, argus.IndexRequest{
    Path: "./my-project",
})

// Ask a question
answer, _ := engine.Ask(ctx, "How does error handling work?")
fmt.Println(answer.Context)  // symbols with file:line citations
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
go get github.com/akhilparakka/argus
```

## Quick Start

### 1. Start the backing services

```bash
docker compose up -d
```

This starts FalkorDB (graph DB), TEI (embeddings), and an optional reranker.

### 2. Index a codebase

```go
package main

import (
    "context"
    "fmt"
    "log"

    argus "github.com/akhilparakka/argus"
)

func main() {
    client, err := argus.NewFalkorClient("localhost:6382", "myproject")
    if err != nil {
        log.Fatal(err)
    }
    defer client.Close()

    embedder, err := argus.NewTEIEmbedderAuto("http://localhost:8085")
    if err != nil {
        log.Fatal(err)
    }

    indexer, _ := argus.NewIndexer(client, embedder, 8)
    result, err := indexer.Index(context.Background(), argus.IndexRequest{
        Path: "/path/to/codebase",
    })
    fmt.Printf("Indexed %d files, %d symbols\n", result.FilesProcessed, result.NodesCreated)
}
```

### 3. Query the graph

```go
// Direct search APIs
semanticResults, _ := client.SearchCodeSemantic(ctx, embedding, "", nil, 20)
bm25Results, _ := client.SearchCodeBM25(ctx, "error handling", "", nil, 20)
callGraph, _ := client.GetCallGraph(ctx, "pkg.(*Server).Handle", "forward", 3, 0)

// Or use the high-level engine for synthesized answers
engine, _ := argus.New(argus.Config{
    FalkorDBAddr: "localhost:6382",
    TEIURL:       "http://localhost:8085",
    LLMBaseURL:   "http://localhost:11434", // optional
})

result, _ := engine.Ask(ctx, "How does the agent loop work?")
fmt.Println(result.Answer)   // synthesized answer with citations
```

## API Overview

### Indexing

| Function | Description |
|----------|-------------|
| `NewIndexer(client, embedder, workers, opts...)` | Create an indexer with optional LLM enrichment |
| `Index(ctx, request)` | Index a directory recursively |
| `IndexFile(ctx, path)` | Index a single file |
| `DeleteCodeByFile(ctx, filePath)` | Remove a file's symbols from the graph |

### Search & Retrieval

| Function | Description |
|----------|-------------|
| `SearchCodeSemantic(ctx, embedding, kind, scopeNames, limit)` | Vector similarity search |
| `SearchCodeBM25(ctx, queryText, kind, scopeNames, limit)` | Full-text BM25 search |
| `GetCallGraph(ctx, qualifiedName, direction, depth, maxResults)` | Caller/callee traversal |
| `GetComponentTree(ctx)` | List all detected components with dependencies |
| `NewCodeContextBuilder(client, embedder, rerankURL, token)` | Build a retrieval pipeline |
| `Build(ctx, params)` | Build ranked context for a query |

### Chat / LLM Synthesis

| Function | Description |
|----------|-------------|
| `New(config)` | Create engine with FalkorDB + TEI + optional LLM |
| `Ask(ctx, query, scope...)` | Ask a question, returns sources + synthesized answer |

## CLI

A terminal UI is included for interactive exploration:

```bash
# Install
go install github.com/akhilparakka/argus/cmd/argus@latest

# Setup (one-time)
argus init

# Interactive TUI
argus
```

Features: component picker (`Tab`), source expansion (`Ctrl+E`), text copy (`Ctrl+Y`), markdown rendering.

## Graph Schema

**Nodes** (`:Code`): functions, methods, structs, interfaces, files, packages, components.

**Edges**: `DEFINES`, `CALLS`, `IMPLEMENTS`, `IMPORTS`, `CONTAINS`, `PART_OF`, `HAS_METHOD`.

**Indexes**: vector index on `code_embedding`, full-text index on `doc_comment`.

## Configuration

The CLI stores config at `~/.argus/config.json`:

```json
{
  "codebase_path": "/home/user/projects/myapp",
  "llm_base_url": "http://localhost:11434",
  "llm_model": "llama3.1:8b",
  "llm_api_key": ""
}
```

## Development

```bash
git clone https://github.com/akhilparakka/argus
cd argus
docker compose up -d
go test ./...
```

## License

[MIT](LICENSE)
