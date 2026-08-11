package argus

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"
	"unicode"

	"golang.org/x/sync/errgroup"
)

// Retrieval tuning constants.
const (
	DefaultRRFK                     = 60
	defaultSemanticSearchLimit      = 20
	defaultBM25SearchLimit          = 20
	defaultCallGraphExpansionDepth  = 2
	defaultCallGraphTopHits         = 3
	defaultFinalResultCap           = 30
	defaultRerankTimeout            = 30 * time.Second
	defaultContextSeparatorWidth      = 70
	defaultDocCommentTruncateLength = 300
)

// rrfScore calculates the RRF contribution for a given rank.
func rrfScore(rank, k int) float64 {
	if rank <= 0 {
		return 0
	}
	return 1.0 / (float64(k) + float64(rank))
}

// toBM25Query converts a natural language query to RediSearch OR syntax.
func toBM25Query(text string) string {
	var b strings.Builder
	for _, ch := range strings.ToLower(text) {
		if unicode.IsLetter(ch) || unicode.IsDigit(ch) || ch == ' ' {
			b.WriteRune(ch)
		} else {
			b.WriteRune(' ')
		}
	}
	tokens := strings.Fields(b.String())
	if len(tokens) == 0 {
		return ""
	}
	return strings.Join(tokens, "|")
}

// CodeContextBuilder retrieves relevant code symbols for a natural language query.
// Pipeline: embed query -> semantic + BM25 (concurrent) -> callgraph BFS -> RRF fusion -> cross-encoder rerank -> format.
type CodeContextBuilder struct {
	client     *FalkorClient
	embedder   Embedder
	rerankURL  string
	rerankToken string
}

// NewCodeContextBuilder creates a builder backed by the given FalkorDB client and embedder.
// rerankURL and rerankToken are optional; if empty, reranking is skipped.
func NewCodeContextBuilder(client *FalkorClient, embedder Embedder, rerankURL, rerankToken string) *CodeContextBuilder {
	return &CodeContextBuilder{
		client:      client,
		embedder:    embedder,
		rerankURL:   rerankURL,
		rerankToken: rerankToken,
	}
}

// CodeContext is the result of a code retrieval pipeline.
type CodeContext struct {
	Nodes       []CodeNode
	Query       string
	WorkspaceID string
	Content     string // formatted context string for LLM consumption
}

// CodeContextBuilderParams holds the user query and workspace information.
type CodeContextBuilderParams struct {
	Query       string
	WorkspaceID string
}

// Build runs the code retrieval pipeline.
func (b *CodeContextBuilder) Build(ctx context.Context, params CodeContextBuilderParams) (CodeContext, error) {
	if b.embedder == nil {
		return CodeContext{}, fmt.Errorf("embedder not configured")
	}

	// 1. Embed the natural language query.
	embeddedQuery, err := b.embedder.Embed(ctx, []string{params.Query})
	if err != nil {
		return CodeContext{}, fmt.Errorf("embed query: %w", err)
	}

	// 2. Concurrent semantic + BM25 search over :Code nodes.
	// Failures in either search are logged but not fatal — we still fuse what we have.
	var semanticNodes, bm25Nodes []CodeNode
	eg, egctx := errgroup.WithContext(ctx)
	eg.Go(func() error {
		var err error
		semanticNodes, err = b.client.SearchCodeSemantic(egctx, params.WorkspaceID, toFloat64Slice(embeddedQuery[0]), "", defaultSemanticSearchLimit)
		if err != nil {
			slog.Warn("[CodeContextBuilder] semantic search failed", "error", err)
		}
		return nil
	})

	eg.Go(func() error {
		var err error
		bm25Query := toBM25Query(params.Query)
		bm25Nodes, err = b.client.SearchCodeBM25(egctx, params.WorkspaceID, bm25Query, "", defaultBM25SearchLimit)
		if err != nil {
			slog.Warn("[CodeContextBuilder] BM25 search failed", "error", err)
		}
		return nil
	})

	if err := eg.Wait(); err != nil {
		return CodeContext{}, err
	}

	slog.Debug("code retrieval raw results",
		"semantic_nodes", len(semanticNodes),
		"bm25_nodes", len(bm25Nodes))

	// 3. Call-graph BFS: expand top semantic hits forward defaultCallGraphExpansionDepth hops.
	// This discovers callees the user probably cares about even if they
	// didn't name them in the query.
	var callGraphNodes []CodeNode
	for i, hit := range semanticNodes {
		if i >= defaultCallGraphTopHits {
			break
		}
		cg, err := b.client.GetCallGraph(ctx, params.WorkspaceID, hit.QualifiedName, "forward", defaultCallGraphExpansionDepth, 0)
		if err != nil {
			slog.Warn("[CodeContextBuilder] call graph expansion failed",
				"qname", hit.QualifiedName, "error", err)
			continue
		}
		callGraphNodes = append(callGraphNodes, cg.Nodes...)
	}

	// 4. RRF fusion: merge semantic + BM25 + callgraph into one ranked list.
	fused := fusionCodeNodes(semanticNodes, bm25Nodes, callGraphNodes, DefaultRRFK)

	// 5. Cross-encoder rerank (optional): reorder the RRF-fused symbols by
	// joint query relevance so the most pertinent code surfaces at the top.
	if b.rerankURL != "" && len(fused) > 1 {
		rc := NewRerankClient(b.rerankURL, b.rerankToken)
		texts := make([]string, len(fused))
		for i, n := range fused {
			parts := []string{n.Kind, n.Name}
			if n.Signature != "" {
				parts = append(parts, n.Signature)
			}
			if n.DocComment != "" {
				parts = append(parts, n.DocComment)
			}
			texts[i] = strings.Join(parts, " ")
		}
		rctx, cancel := context.WithTimeout(ctx, defaultRerankTimeout)
		order, rerr := rc.Rerank(rctx, params.Query, texts)
		cancel()
		if rerr == nil && len(order) > 0 {
			reordered := make([]CodeNode, 0, len(order))
			for _, idx := range order {
				if idx >= 0 && idx < len(fused) {
					reordered = append(reordered, fused[idx])
				}
			}
			fused = reordered
			slog.Debug("[CodeContextBuilder] reranked", "count", len(fused))
		} else if rerr != nil {
			slog.Warn("[CodeContextBuilder] rerank failed, keeping RRF order", "error", rerr)
		}
	}

	if len(fused) > defaultFinalResultCap {
		fused = fused[:defaultFinalResultCap]
	}

	// 6. Format into LLM-ready context.
	codeCtx := CodeContext{
		Nodes:       fused,
		Query:       params.Query,
		WorkspaceID: params.WorkspaceID,
		Content:     buildCodeContext(fused, params.Query),
	}

	slog.Debug("code context built",
		"fused_nodes", len(fused),
		"context_length", len(codeCtx.Content))

	return codeCtx, nil
}

// fusionCodeNodes merges semantic, BM25, and callgraph results using RRF.
func fusionCodeNodes(semantic, bm25, callgraph []CodeNode, k int) []CodeNode {
	if k <= 0 {
		k = DefaultRRFK
	}

	scores := make(map[string]float64)       // qualified_name -> rrf score
	nodes := make(map[string]CodeNode)        // qualified_name -> node

	for i, n := range semantic {
		scores[n.QualifiedName] += rrfScore(i+1, k)
		nodes[n.QualifiedName] = n
	}

	for i, n := range bm25 {
		scores[n.QualifiedName] += rrfScore(i+1, k)
		if _, exists := nodes[n.QualifiedName]; !exists {
			nodes[n.QualifiedName] = n
		}
	}

	// Callgraph nodes get half weight — they're supplementary context, not primary matches.
	for i, n := range callgraph {
		scores[n.QualifiedName] += rrfScore(i+1, k) * 0.5
		if _, exists := nodes[n.QualifiedName]; !exists {
			nodes[n.QualifiedName] = n
		}
	}

	type result struct {
		qname string
		node  CodeNode
		score float64
	}

	var results []result
	for qname, score := range scores {
		n := nodes[qname]
		n.Score = score
		results = append(results, result{qname: qname, node: n, score: score})
	}

	sort.Slice(results, func(i, j int) bool {
		return results[i].score > results[j].score
	})

	out := make([]CodeNode, len(results))
	for i, r := range results {
		out[i] = r.node
	}
	return out
}

// buildCodeContext formats code nodes into an LLM-ready context string.
func buildCodeContext(nodes []CodeNode, query string) string {
	if len(nodes) == 0 {
		return "No relevant code symbols found for the query."
	}

	var b strings.Builder
	fmt.Fprintf(&b, "RELEVANT CODE SYMBOLS for query: %q\n", query)
	fmt.Fprintln(&b, strings.Repeat("\u2500", defaultContextSeparatorWidth))

	for _, n := range nodes {
		fmt.Fprintf(&b, "\n[%s] %s", n.Kind, n.Name)
		if n.Receiver != "" {
			fmt.Fprintf(&b, " (receiver: %s)", n.Receiver)
		}
		fmt.Fprintln(&b)

		fmt.Fprintf(&b, "  qualified: %s\n", n.QualifiedName)
		fmt.Fprintf(&b, "  file:      %s:%d\n", n.FilePath, n.StartLine)
		if n.Signature != "" {
			fmt.Fprintf(&b, "  signature: %s\n", n.Signature)
		}
		if n.DocComment != "" {
			doc := n.DocComment
			if len(doc) > defaultDocCommentTruncateLength {
				doc = doc[:defaultDocCommentTruncateLength] + "..."
			}
			fmt.Fprintf(&b, "  doc:       %s\n", doc)
		}
		if n.Score > 0 {
			fmt.Fprintf(&b, "  relevance: %.4f\n", n.Score)
		}
	}

	return b.String()
}

func toFloat64Slice(v []float32) []float64 {
	out := make([]float64, len(v))
	for i, f := range v {
		out[i] = float64(f)
	}
	return out
}
