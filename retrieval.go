package argus

import (
	"context"
	"fmt"
	"io"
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
	defaultContextSeparatorWidth    = 70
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
	client        *FalkorClient
	embedder      Embedder
	rerankURL     string
	rerankToken   string
	logger        *slog.Logger // optional — nil means silent
	workspaceRoot string       // enables import-corroborated dependency lists
}

// BuilderOption configures optional CodeContextBuilder behavior.
type BuilderOption func(*CodeContextBuilder)

// WithBuilderLogger sets a logger for retrieval diagnostics (search failures,
// degenerate embeddings, rerank problems). If unset, the builder runs silent.
func WithBuilderLogger(l *slog.Logger) BuilderOption {
	return func(b *CodeContextBuilder) { b.logger = l }
}

// WithWorkspaceRoot enables import-corroboration for component dependency
// lists fetched during retrieval scope resolution.
func WithWorkspaceRoot(root string) BuilderOption {
	return func(b *CodeContextBuilder) { b.workspaceRoot = root }
}

// NewCodeContextBuilder creates a builder backed by the given FalkorDB client and embedder.
// rerankURL and rerankToken are optional; if empty, reranking is skipped.
func NewCodeContextBuilder(client *FalkorClient, embedder Embedder, rerankURL, rerankToken string, opts ...BuilderOption) *CodeContextBuilder {
	b := &CodeContextBuilder{
		client:      client,
		embedder:    embedder,
		rerankURL:   rerankURL,
		rerankToken: rerankToken,
		logger:      slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	for _, opt := range opts {
		opt(b)
	}
	return b
}

// CodeContext is the result of a code retrieval pipeline.
type CodeContext struct {
	Nodes   []CodeNode
	Query   string
	Content string // formatted context string for LLM consumption

	// ScopeResolved reports whether a requested ComponentScope actually
	// matched a component in the graph. False + non-nil scope means the
	// caller used a stale/unknown name (e.g. after LLM enrichment renamed
	// it) — results are empty for that reason, NOT because the question
	// was hard. Surfaces in CodeChatResult so UIs can self-heal.
	ScopeResolved bool
}

// CodeContextBuilderParams holds the user query and workspace information.
type CodeContextBuilderParams struct {
	Query string
	Scope *ComponentScope // nil = unscoped (search all symbols)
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

	// Guard against zero/degenerate query embeddings — cosine similarity
	// against a zero vector is meaningless and pollutes RRF fusion with
	// arbitrary nodes. Fall back to BM25-only.
	skipSemantic := isZeroVector(embeddedQuery[0])
	if skipSemantic {
		b.logger.Warn("query embedding is zero vector, falling back to BM25 only", "query", params.Query)
	}

	// 2. Concurrent semantic + BM25 + component tree fetch.
	// Failures in any search are logged but not fatal — we still fuse what we have.
	// Component tree is always fetched first (needed to resolve scope).
	var components []ComponentNode
	{
		var err error
		components, err = b.client.GetComponentTree(ctx, b.workspaceRoot)
		if err != nil {
			b.logger.Warn("component tree fetch failed, continuing without component context", "error", err)
		}
	}

	// Resolve component scope to a list of component names for search filtering.
	var scopeNames []string
	if params.Scope != nil {
		scopeNames = resolveComponentScope(params.Scope, components)
		if len(scopeNames) > 0 && !componentExists(params.Scope.Name, components) {
			b.logger.Warn("scoped query names a component missing from the graph; results may be empty",
				"scope", params.Scope.Name)
		}
	}

	var semanticNodes, bm25Nodes []CodeNode
	eg, egctx := errgroup.WithContext(ctx)
	eg.Go(func() error {
		if skipSemantic {
			return nil
		}
		var err error
		semanticNodes, err = b.client.SearchCodeSemantic(egctx, toFloat64Slice(embeddedQuery[0]), "", scopeNames, defaultSemanticSearchLimit)
		if err != nil {
			b.logger.Warn("semantic search failed", "error", err)
		}
		return nil
	})

	eg.Go(func() error {
		var err error
		bm25Query := toBM25Query(params.Query)
		bm25Nodes, err = b.client.SearchCodeBM25(egctx, bm25Query, "", scopeNames, defaultBM25SearchLimit)
		if err != nil {
			b.logger.Warn("BM25 search failed", "error", err)
		}
		return nil
	})

	if err := eg.Wait(); err != nil {
		return CodeContext{}, err
	}

	// 3. Call-graph BFS: expand top semantic hits forward defaultCallGraphExpansionDepth hops.
	// This discovers callees the user probably cares about even if they
	// didn't name them in the query.
	//
	// Known behavior (deliberate, revisit if scoped answers feel noisy):
	// GetCallGraph has no scope filter, so in scoped queries this expansion
	// can pull in symbols from OUTSIDE the scope's components. RRF gives
	// them half weight as supplementary context; the formatted context does
	// not currently label them as out-of-scope.
	var callGraphNodes []CodeNode
	for i, hit := range semanticNodes {
		if i >= defaultCallGraphTopHits {
			break
		}
		cg, err := b.client.GetCallGraph(ctx, hit.QualifiedName, "forward", defaultCallGraphExpansionDepth, 0)
		if err != nil {
			continue
		}
		callGraphNodes = append(callGraphNodes, cg.Nodes...)
	}

	// 4. RRF fusion: merge semantic + BM25 + callgraph into one ranked list.
	fused := fusionCodeNodes(semanticNodes, bm25Nodes, callGraphNodes, DefaultRRFK)

	// 5. Cross-encoder rerank (optional): reorder the RRF-fused symbols by
	// joint query relevance so the most pertinent code surfaces at the top.
	// A safety blend guarantees the reranker can REORDER but never EVOKE:
	// measured once in eval, it buried a rank-24 answer past the result cap.
	// blendRerankSafety keeps its head order while re-admitting every fused
	// candidate it dropped, in original RRF order.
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
			fused = blendRerankSafety(reordered, fused)
			b.logger.Debug("rerank blended", "in", len(fused))
		} else if rerr != nil {
			b.logger.Warn("rerank failed, keeping RRF order", "error", rerr)
		}
	}

	if len(fused) > defaultFinalResultCap {
		fused = fused[:defaultFinalResultCap]
	}

	// 6. Separate component nodes from symbol nodes in fused results.
	var symbolNodes []CodeNode
	var resultCompNodes []CodeNode
	for _, n := range fused {
		if n.Kind == "component" {
			resultCompNodes = append(resultCompNodes, n)
		} else {
			symbolNodes = append(symbolNodes, n)
		}
	}

	// 7. Build context — scoped or unscoped.
	var contextContent string
	if params.Scope != nil {
		// Scoped: show focused component summary + dep components instead of project summary.
		focusComp, depComps := findScopeComponents(params.Scope, components)
		summary := buildScopedComponentSummary(focusComp, depComps)
		scopedComps := make([]ComponentNode, 0, 1+len(depComps))
		if focusComp != nil {
			scopedComps = append(scopedComps, *focusComp)
		}
		scopedComps = append(scopedComps, depComps...)
		contextContent = buildCodeContext(symbolNodes, scopedComps, summary, params.Query)
	} else {
		// Unscoped: project summary + matched components.
		summary := buildProjectSummary(components)
		matchedComponents := filterComponentsByResults(resultCompNodes, components)
		contextContent = buildCodeContext(symbolNodes, matchedComponents, summary, params.Query)
	}

	// 8. Format into LLM-ready context.
	codeCtx := CodeContext{
		Nodes:         fused,
		Query:         params.Query,
		Content:       contextContent,
		ScopeResolved: params.Scope == nil || componentExists(params.Scope.Name, components),
	}

	return codeCtx, nil
}

// blendRerankSafety merges the reranker's order back over the RRF-fused list:
// reranked head first, then any fused candidate the reranker dropped, in
// original fusion order, capped at defaultFinalResultCap. Reordering power is
// preserved; eviction is impossible. Both slices reference the same candidate
// pool, so the result is a permutation of `fused` truncated to cap.
func blendRerankSafety(reranked, fused []CodeNode) []CodeNode {
	out := make([]CodeNode, 0, len(fused))
	seen := make(map[string]bool, len(fused))
	for _, n := range reranked {
		if len(out) >= defaultFinalResultCap {
			return out
		}
		if !seen[n.QualifiedName] {
			out = append(out, n)
			seen[n.QualifiedName] = true
		}
	}
	for _, n := range fused {
		if len(out) >= defaultFinalResultCap {
			break
		}
		if !seen[n.QualifiedName] {
			out = append(out, n)
			seen[n.QualifiedName] = true
		}
	}
	return out
}

// fusionCodeNodes merges semantic, BM25, and callgraph results using RRF.
func fusionCodeNodes(semantic, bm25, callgraph []CodeNode, k int) []CodeNode {
	if k <= 0 {
		k = DefaultRRFK
	}

	scores := make(map[string]float64) // qualified_name -> rrf score
	nodes := make(map[string]CodeNode) // qualified_name -> node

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

// buildProjectSummary generates a concise 1-line project overview from component stats.
func buildProjectSummary(components []ComponentNode) string {
	if len(components) == 0 {
		return ""
	}

	roleCounts := make(map[string]int)
	var langs []string
	seenLang := make(map[string]bool)
	for _, c := range components {
		role := c.Role
		if role == "" {
			continue
		}
		roleCounts[role]++
		for _, sym := range c.Symbols {
			ext := detectLangFromQName(sym)
			if ext != "" && !seenLang[ext] {
				langs = append(langs, ext)
				seenLang[ext] = true
			}
		}
	}

	type roleEntry struct {
		role  string
		count int
	}
	var entries []roleEntry
	for role, count := range roleCounts {
		entries = append(entries, roleEntry{role, count})
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].count > entries[j].count
	})

	const maxRoles = 8
	var roles []string
	for i, e := range entries {
		if i >= maxRoles {
			roles = append(roles, fmt.Sprintf("+%d more", len(entries)-maxRoles))
			break
		}
		roles = append(roles, fmt.Sprintf("%s (%d)", e.role, e.count))
	}

	langStr := "multi-language"
	if len(langs) == 1 {
		langStr = langs[0]
	} else if len(langs) > 1 {
		sort.Strings(langs)
		langStr = strings.Join(langs, "/")
	}

	return fmt.Sprintf("%d components (%s) — %s",
		len(components), langStr, strings.Join(roles, ", "))
}

// detectLangFromQName guesses a language from a qualified name pattern.
func detectLangFromQName(qname string) string {
	if strings.Contains(qname, "::") {
		return "Rust"
	}
	if strings.Contains(qname, ".py:") || strings.Contains(qname, ".py.") {
		return "Python"
	}
	if strings.Contains(qname, ".js:") || strings.Contains(qname, ".jsx:") {
		return "JavaScript"
	}
	if strings.Contains(qname, "/") && strings.Contains(qname, ".") {
		return "Go"
	}
	return ""
}

// filterComponentsByResults returns only the components that appeared in fused results,
// capped at maxMatchedComponents, deduplicated by name, and skipping empty/no-role components.
func filterComponentsByResults(resultComps []CodeNode, allComps []ComponentNode) []ComponentNode {
	if len(resultComps) == 0 {
		return nil
	}

	const maxMatchedComponents = 8

	compScore := make(map[string]float64)
	for _, rc := range resultComps {
		name := rc.Name
		if name == "" {
			continue
		}
		if rc.Score > compScore[name] {
			compScore[name] = rc.Score
		}
	}

	type compEntry struct {
		comp  ComponentNode
		score float64
	}
	var entries []compEntry
	seenName := make(map[string]bool)

	for _, c := range allComps {
		if c.FileCount == 0 || c.Role == "" {
			continue
		}
		if seenName[c.Name] {
			continue
		}
		score, ok := compScore[c.Name]
		if !ok {
			score, ok = compScore["component:"+c.Name]
		}
		if !ok {
			continue
		}
		seenName[c.Name] = true
		entries = append(entries, compEntry{comp: c, score: score})
	}

	sort.Slice(entries, func(i, j int) bool {
		return entries[i].score > entries[j].score
	})

	if len(entries) > maxMatchedComponents {
		entries = entries[:maxMatchedComponents]
	}

	filtered := make([]ComponentNode, len(entries))
	for i, e := range entries {
		filtered[i] = e.comp
	}
	return filtered
}

// buildCodeContext formats code nodes into an LLM-ready context string.
func buildCodeContext(nodes []CodeNode, components []ComponentNode, summary string, query string) string {
	if len(nodes) == 0 && len(components) == 0 {
		return "No relevant code symbols found for the query."
	}

	var b strings.Builder

	// Tier 1: Project summary — always present, gives LLM orientation.
	if summary != "" {
		fmt.Fprintf(&b, "PROJECT: %s\n", summary)
		fmt.Fprintln(&b, strings.Repeat("\u2500", defaultContextSeparatorWidth))
		fmt.Fprintln(&b)
	}

	// Tier 2: Relevant components only — those that matched the query.
	if len(components) > 0 {
		fmt.Fprintf(&b, "MATCHED COMPONENTS for query: %q\n", query)
		fmt.Fprintln(&b, strings.Repeat("\u2500", defaultContextSeparatorWidth))
		for _, c := range components {
			role := c.Role
			if role == "" {
				role = "UNKNOWN"
			}
			fmt.Fprintf(&b, "\n[%s] %s", role, c.Name)
			if c.Description != "" {
				fmt.Fprintf(&b, " — %s", c.Description)
			}
			fmt.Fprintln(&b)
			fmt.Fprintf(&b, "  path: %s | symbols: %d\n", c.FilePath, len(c.Symbols))
			if len(c.Downstream) > 0 {
				fmt.Fprintf(&b, "  depends on: %s\n", strings.Join(c.Downstream, ", "))
			}
			if len(c.Upstream) > 0 {
				fmt.Fprintf(&b, "  used by:    %s\n", strings.Join(c.Upstream, ", "))
			}
		}
		fmt.Fprintln(&b)
	}

	if len(nodes) == 0 {
		return b.String()
	}

	// Tier 3: Relevant symbols.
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

// resolveComponentScope returns the list of component names to filter by.
// It includes the focus component and optionally its downstream dependencies.
func resolveComponentScope(scope *ComponentScope, components []ComponentNode) []string {
	if scope == nil || scope.Name == "" {
		return nil
	}

	names := []string{scope.Name}

	if scope.IncludeDeps {
		// Find the focus component and collect its downstream dependencies.
		for _, c := range components {
			if c.Name == scope.Name {
				deps := c.Downstream
				if scope.MaxDeps > 0 && len(deps) > scope.MaxDeps {
					deps = deps[:scope.MaxDeps]
				}
				names = append(names, deps...)
				break
			}
		}
	}

	return names
}

// findScopeComponents returns the focus component and its dependency components.
func findScopeComponents(scope *ComponentScope, components []ComponentNode) (*ComponentNode, []ComponentNode) {
	if scope == nil || scope.Name == "" {
		return nil, nil
	}

	var focus *ComponentNode
	compByName := make(map[string]*ComponentNode, len(components))
	for i := range components {
		compByName[components[i].Name] = &components[i]
		if components[i].Name == scope.Name {
			focus = &components[i]
		}
	}

	if focus == nil {
		return nil, nil
	}

	var deps []ComponentNode
	if scope.IncludeDeps {
		downstream := focus.Downstream
		if scope.MaxDeps > 0 && len(downstream) > scope.MaxDeps {
			downstream = downstream[:scope.MaxDeps]
		}
		for _, name := range downstream {
			if dep, ok := compByName[name]; ok {
				deps = append(deps, *dep)
			}
		}
	}

	return focus, deps
}

// buildScopedComponentSummary generates a focused summary for a scoped query.
func buildScopedComponentSummary(focus *ComponentNode, deps []ComponentNode) string {
	if focus == nil {
		return ""
	}

	var b strings.Builder
	fmt.Fprintf(&b, "COMPONENT: %s", focus.Name)
	if focus.Role != "" {
		fmt.Fprintf(&b, " [%s]", focus.Role)
	}
	if focus.Description != "" {
		fmt.Fprintf(&b, " — %s", focus.Description)
	}
	fmt.Fprintf(&b, " | %d symbols", focus.FileCount)
	if len(focus.Downstream) > 0 {
		fmt.Fprintf(&b, " | depends on: %s", strings.Join(focus.Downstream, ", "))
	}
	if len(focus.Upstream) > 0 {
		fmt.Fprintf(&b, " | used by: %s", strings.Join(focus.Upstream, ", "))
	}
	if len(deps) > 0 {
		names := make([]string, len(deps))
		for i, d := range deps {
			names[i] = d.Name
		}
		fmt.Fprintf(&b, " | scope includes deps: %s", strings.Join(names, ", "))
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

// isZeroVector returns true if every element is zero (degenerate embedding).
func isZeroVector(v []float32) bool {
	for _, f := range v {
		if f != 0 {
			return false
		}
	}
	return true
}

// componentExists reports whether name matches a component in the tree.
// Used to warn when a scope references a component the graph doesn't have
// (e.g. stale UI state after re-enrichment renamed it) — otherwise scoped
// searches fail silently with empty results.
func componentExists(name string, components []ComponentNode) bool {
	for _, c := range components {
		if c.Name == name {
			return true
		}
	}
	return false
}
