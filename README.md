# Argus

Argus is a code intelligence engine that indexes your codebase into a graph database and answers natural language questions about it. It combines **semantic search**, **BM25 full-text search**, **call-graph traversal**, and **LLM synthesis** to surface relevant symbols and synthesize answers with source citations.

```
Ask: "How does the agent loop work?"
     ↓
[Semantic Search] → [BM25] → [Call Graph BFS] → [Cross-Encoder Rerank]
     ↓
[Project Summary + Matched Components + Top Symbols]
     ↓
[LLM Synthesis with inline citations]
     ↓
Answer: "The agent loop is implemented in `agent.go:Run()`..."
```

## Features

- **Multi-language indexing** — Go, Rust, JavaScript/TypeScript, Python (tree-sitter powered)
- **Hybrid retrieval** — Semantic search + BM25 + call-graph BFS, fused with RRF
- **Cross-encoder reranking** — TEI cross-encoder reorders results by joint query relevance
- **Component detection** — Automatically groups symbols into architectural components with dependency edges
- **Component-scoped chat** — Ask questions scoped to a single component (e.g. "What does the Embedding Service do?")
- **Call graph navigation** — Traverse caller/callee relationships from any function
- **LLM-powered answers** — Optional Ollama/OpenAI integration for natural language synthesis
- **Interactive TUI** — Bubble Tea v2 terminal interface with mouse selection, copy-paste, and markdown rendering

## Architecture

```
┌─────────────┐     ┌──────────────┐     ┌─────────────┐
│   Source    │────▶│   Indexer    │────▶│  FalkorDB   │
│   Files     │     │(tree-sitter) │     │ (graph DB)  │
└─────────────┘     └──────────────┘     └──────┬──────┘
                                                 │
┌─────────────┐     ┌──────────────┐     ┌──────▼──────┐
│    LLM      │◀────│   Retrieval  │◀────│  Embeddings │
│ (Ollama/etc)│     │ (semantic+   │     │   (TEI)     │
└─────────────┘     │  BM25+graph) │     └─────────────┘
                    └──────────────┘
```

**Knowledge Graph Schema:**
- `:Code` nodes — functions, methods, structs, interfaces, files, packages, components
- `:Code` edges — `DEFINES`, `CALLS`, `IMPLEMENTS`, `IMPORTS`, `CONTAINS`, `PART_OF`, `HAS_METHOD`
- Vector index on `code_embedding` for semantic search
- Full-text index on `doc_comment` for BM25 search

## Prerequisites

- [Go 1.25+](https://go.dev/dl/)
- [Docker](https://docs.docker.com/get-docker/) with Docker Compose

## Quick Start

### 1. Start the infrastructure

```bash
docker compose up -d
```

This starts:
- **FalkorDB** on `localhost:6382` (graph database)
- **TEI** on `localhost:8085` (embedding model: `BAAI/bge-base-en-v1.5`)
- **TEI Reranker** on `localhost:8086` (cross-encoder: `cross-encoder/ms-marco-MiniLM-L-6-v2`)

### 2. Install Argus

```bash
go install github.com/akhilparakka/argus/cmd/argus@latest
```

### 3. Run the setup wizard

```bash
argus init
```

You'll be prompted for:
- **Codebase path** — the project you want to index
- **LLM endpoint** (optional) — Ollama URL for answer synthesis (e.g. `http://localhost:11434`)
- **LLM model** (optional) — model name (e.g. `llama3.1:8b`)

### 4. Start querying

```bash
argus
```

The TUI opens. Press `Tab` to browse detected components, `Enter` to scope chat to a component, or type a question directly.

**Keyboard shortcuts:**
- `Tab` — open component selector
- `Enter` — select component / submit query
- `Esc` — return to global chat (when scoped)
- `Ctrl+E` — expand/collapse source citations
- `Ctrl+Y` — copy selected text
- `Ctrl+C` — quit (with confirmation dialog)

## Usage as a Library

```go
package main

import (
    "context"
    "fmt"
    "log"

    argus "github.com/akhilparakka/argus"
)

func main() {
    // Connect to FalkorDB
    client, err := argus.NewFalkorClient("localhost:6382", "myproject")
    if err != nil {
        log.Fatal(err)
    }
    defer client.Close()

    // Create embedder (auto-detects dimension from TEI)
    embedder, err := argus.NewTEIEmbedderAuto("http://localhost:8085")
    if err != nil {
        log.Fatal(err)
    }

    // Index a codebase
    indexer, _ := argus.NewIndexer(client, embedder, 8)
    result, err := indexer.Index(context.Background(), argus.IndexRequest{
        Path:      "/path/to/codebase",
        Languages: []string{"go", "rust"},
    })
    fmt.Printf("Indexed %d files, %d symbols\n", result.FilesProcessed, result.NodesCreated)

    // Query the codebase
    builder := argus.NewCodeContextBuilder(client, embedder, "http://localhost:8086", "")
    ctx, err := builder.Build(context.Background(), argus.CodeContextBuilderParams{
        Query: "How does error handling work?",
    })
    fmt.Println(ctx.Context) // retrieved symbols with relevance scores
}
```

## Configuration

Config is stored at `~/.argus/config.json`:

```json
{
  "codebase_path": "/home/user/projects/myapp",
  "llm_base_url": "http://localhost:11434",
  "llm_model": "llama3.1:8b",
  "llm_api_key": ""
}
```

Run `argus init` to reconfigure at any time.

## Supported Languages

| Language | Symbols Extracted | Call Graph | Qualified Names |
|----------|------------------|------------|-----------------|
| Go | func, type, struct, interface | ✓ | `module/pkg.(*Receiver).Name` |
| Rust | fn, struct, impl, trait | ✓ | `crate::module::Name` |
| JavaScript/TypeScript | function, class, method | ✓ | `src/api.js::handleLogin` |
| Python | function, class, method | ✓ | `package.module.ClassName.method` |

## API Overview

### Indexing

- `NewIndexer(client, embedder, workers, opts...)` — create an indexer
- `Index(ctx, request)` — index a codebase directory
- `IndexFile(ctx, path)` — index a single file
- `DeleteCodeByFile(ctx, filePath)` — remove a file's symbols from the graph
- `GetFileHashes(ctx)` — get SHA-256 hashes of indexed files for incremental indexing

### Retrieval

- `NewCodeContextBuilder(client, embedder, rerankURL, token)` — create a retrieval builder
- `Build(ctx, params)` — build context for a query
- `SearchCodeSemantic(ctx, embedding, kind, scopeComponentNames, limit)` — semantic vector search
- `SearchCodeBM25(ctx, queryText, kind, scopeComponentNames, limit)` — BM25 full-text search
- `GetCallGraph(ctx, qualifiedName, direction, depth, maxResults)` — caller/callee traversal
- `GetComponentTree(ctx)` — list all detected components with dependencies

### Chat (LLM synthesis)

- `New(config)` — create an engine with FalkorDB + TEI + optional LLM
- `Ask(ctx, query, scope...)` — ask a question, returns sources + synthesized answer
- `PingOllama` / `PingOpenAI` — validate LLM connectivity

## Development

```bash
# Clone
git clone https://github.com/akhilparakka/argus
cd argus

# Start dependencies
docker compose up -d

# Run tests
go test ./...

# Build CLI
go build -o argus ./cmd/argus

# Run with local binary
./argus init
./argus
```

## License

[MIT](LICENSE)
