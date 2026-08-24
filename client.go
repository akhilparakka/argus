package argus

import (
	"context"
	"fmt"
	"hash/fnv"
	"strings"

	falkordb "github.com/FalkorDB/falkordb-go/v2"
)

// DefaultVectorDimension is the fallback embedding dimension used when the
// caller does not specify one. It matches the BAAI/bge-base-en-v1.5 TEI model.
const DefaultVectorDimension = 768

// FalkorClient manages a connection to FalkorDB for code intelligence operations.
type FalkorClient struct {
	db    *falkordb.FalkorDB
	graph *falkordb.Graph
	name  string
	dim   int // vector index dimension; must match the embedder's output
}

// PingFalkorDB verifies that a FalkorDB instance is reachable at addr.
// It returns a clear error for connection failures vs non-FalkorDB servers.
func PingFalkorDB(addr string) error {
	db, err := falkordb.FalkorDBNew(&falkordb.ConnectionOption{Addr: addr})
	if err != nil {
		return fmt.Errorf("connect to FalkorDB at %s: %w", addr, err)
	}
	// Select a throw-away graph and run a trivial query.
	// FalkorDB auto-creates graphs, so this both pings the server and
	// verifies the GRAPH.QUERY module is loaded.
	g := db.SelectGraph("_argus_ping")
	_, err = g.Query("RETURN 1", nil, nil)
	if err != nil {
		errStr := strings.ToLower(err.Error())
		// Connection-level errors
		if strings.Contains(errStr, "connection refused") ||
			strings.Contains(errStr, "no route to host") ||
			strings.Contains(errStr, "timeout") ||
			strings.Contains(errStr, "dial tcp") ||
			strings.Contains(errStr, "no such host") {
			return fmt.Errorf("FalkorDB at %s is unreachable (connection failed): %w", addr, err)
		}
		// Module not loaded — plain Redis or wrong server
		if strings.Contains(errStr, "unknown command") {
			return fmt.Errorf("server at %s does not appear to be FalkorDB (GRAPH.QUERY command missing)", addr)
		}
		return fmt.Errorf("FalkorDB at %s did not respond: %w", addr, err)
	}
	return nil
}

// NewFalkorClient creates a new client connected to the given FalkorDB instance
// with the default vector dimension (768). Use NewFalkorClientDim when the
// embedder produces a different dimension, or the vector index will reject
// every embedding write.
func NewFalkorClient(addr, graphName string) (*FalkorClient, error) {
	return NewFalkorClientDim(addr, graphName, DefaultVectorDimension)
}

// NewFalkorClientDim creates a client whose :Code vector index matches dim.
// The dimension MUST equal the embedder's Dimension() — TEI models vary
// (bge-base=768, bge-m3=1024, ...) and a mismatch fails all embedding writes.
func NewFalkorClientDim(addr, graphName string, dim int) (*FalkorClient, error) {
	if dim <= 0 {
		return nil, fmt.Errorf("NewFalkorClientDim: dimension must be > 0, got %d", dim)
	}

	db, err := falkordb.FalkorDBNew(&falkordb.ConnectionOption{Addr: addr})
	if err != nil {
		return nil, ErrFalkorDBUnavailable{Addr: addr, Err: err}
	}

	g := db.SelectGraph(graphName)
	c := &FalkorClient{db: db, graph: g, name: graphName, dim: dim}

	if err := c.Schema(); err != nil {
		return nil, ErrFalkorDBUnavailable{Addr: addr, Err: err}
	}

	return c, nil
}

// Close closes the connection to FalkorDB.
func (c *FalkorClient) Close() error {
	// FalkorDB Go client does not expose a Close() method;
	// connections are pooled and managed internally.
	return nil
}

// Name returns the graph name this client operates on.
func (c *FalkorClient) Name() string { return c.name }

// Graph returns the underlying FalkorDB graph for raw queries.
func (c *FalkorClient) Graph() *falkordb.Graph { return c.graph }

// Schema creates all required indexes for :Code nodes.
func (c *FalkorClient) Schema() error {
	indexes := []string{
		// Range indexes for filtering
		"CREATE INDEX FOR (c:Code) ON (c.kind)",
		"CREATE INDEX FOR (c:Code) ON (c.file_path)",
		"CREATE INDEX FOR (c:Code) ON (c.qualified_name)",
		"CREATE INDEX FOR (c:Code) ON (c.language)",
		"CREATE INDEX FOR (c:Code) ON (c.is_exported)",
		"CREATE INDEX FOR (c:Code) ON (c.indexed_at)",
		"CREATE INDEX FOR (c:Code) ON (c.role)",

		// Vector index for semantic search (cosine). Dimension must match
		// the embedder configured alongside this client.
		fmt.Sprintf(`CREATE VECTOR INDEX FOR (c:Code) ON (c.code_embedding)
			 OPTIONS {dimension:%d, similarityFunction:'cosine'}`, c.dim),

		// Full-text composite index for BM25 search (single call — separate calls overwrite each other)
		"CALL db.idx.fulltext.createNodeIndex('Code', 'name', 'qualified_name', 'signature', 'doc_comment')",
	}

	for _, idx := range indexes {
		if _, err := c.graph.Query(idx, nil, nil); err != nil {
			if strings.Contains(err.Error(), "already indexed") {
				continue
			}
			return fmt.Errorf("create index %q: %w", idx, err)
		}
	}
	return nil
}

// UpsertCodeNode creates or updates a :Code node using its natural key.
// Nodes with an empty Embedding are stored without the code_embedding
// property (Cypher NULL assignment removes the attribute).
func (c *FalkorClient) UpsertCodeNode(_ context.Context, node CodeNode) (string, error) {
	vecLiteral := vecf32OrNull(node.Embedding)

	query := fmt.Sprintf(`
		MERGE (c:Code {
			file_path: $path,
			qualified_name: $qname,
			kind: $kind
		})
		ON CREATE SET
			c.name = $name,
			c.start_line = $start,
			c.end_line = $end,
			c.signature = $sig,
			c.receiver = $recv,
			c.language = $lang,
			c.is_exported = $exported,
			c.doc_comment = $doc,
			c.role = $role,
			c.file_hash = $hash,
			c.indexed_at = $indexed,
			c.code_embedding = %s
		ON MATCH SET
			c.name = $name,
			c.start_line = $start,
			c.end_line = $end,
			c.signature = $sig,
			c.doc_comment = $doc,
			c.role = $role,
			c.file_hash = $hash,
			c.indexed_at = $indexed,
			c.code_embedding = %s
		RETURN toString(id(c)) AS uid
	`, vecLiteral, vecLiteral)

	params := map[string]any{
		"path":     node.FilePath,
		"qname":    node.QualifiedName,
		"kind":     node.Kind,
		"name":     node.Name,
		"start":    node.StartLine,
		"end":      node.EndLine,
		"sig":      node.Signature,
		"recv":     node.Receiver,
		"lang":     node.Language,
		"exported": node.IsExported,
		"doc":      node.DocComment,
		"role":     node.Role,
		"hash":     node.FileHash,
		"indexed":  node.IndexedAt,
	}

	result, err := c.graph.Query(query, params, nil)
	if err != nil {
		return "", fmt.Errorf("upsert code node: %w", err)
	}
	if !result.Next() {
		return "", fmt.Errorf("upsert code node: no UID returned")
	}
	return getString(result.Record(), "uid"), nil
}

// CreateCodeEdge creates a direct edge between two :Code nodes.
func (c *FalkorClient) CreateCodeEdge(_ context.Context, edge CodeEdge) error {
	query := fmt.Sprintf(`
		MATCH (src:Code), (dst:Code)
		WHERE id(src) = toInteger($src) AND id(dst) = toInteger($dst)
		MERGE (src)-[e:%s]->(dst)
		SET e.line = $line, e.object = $object
		RETURN e
	`, edge.Type)

	params := map[string]any{
		"src":    edge.SourceUID,
		"dst":    edge.TargetUID,
		"line":   edge.Line,
		"object": edge.Object,
	}

	_, err := c.graph.Query(query, params, nil)
	if err != nil {
		return fmt.Errorf("create code edge %s->%s: %w", edge.SourceUID, edge.TargetUID, err)
	}
	return nil
}

// DeleteCodeByFile removes all :Code nodes for a given file path.
// DETACH DELETE also removes all connected edges automatically.
func (c *FalkorClient) DeleteCodeByFile(_ context.Context, filePath string) error {
	query := `
		MATCH (c:Code {file_path: $path})
		DETACH DELETE c
	`
	_, err := c.graph.Query(query, map[string]any{
		"path": filePath,
	}, nil)
	if err != nil {
		return fmt.Errorf("delete code by file %s: %w", filePath, err)
	}
	return nil
}

// GetFileHashes returns a map[filePath]fileHash for incremental reindexing.
func (c *FalkorClient) GetFileHashes(_ context.Context) (map[string]string, error) {
	query := `
		MATCH (c:Code {kind: "file"})
		RETURN c.file_path AS path, c.file_hash AS hash
	`
	result, err := c.graph.Query(query, nil, nil)
	if err != nil {
		return nil, fmt.Errorf("get file hashes: %w", err)
	}

	hashes := make(map[string]string)
	for result.Next() {
		r := result.Record()
		hashes[getString(r, "path")] = getString(r, "hash")
	}
	return hashes, nil
}

// scopeOverfetchK returns how many candidates to pull from the vector/fulltext
// index before applying a component-scope filter. The index cannot pre-filter
// by scope, so with K == limit a small component's symbols can fall entirely
// outside the global top-K and produce zero scoped results (post-filter
// starvation). Over-fetching gives the subsequent filter real material to work
// with; the caller still receives at most `limit` results.
func scopeOverfetchK(limit int) int {
	k := limit * 10
	if k < 100 {
		k = 100
	}
	if k > 1000 {
		k = 1000
	}
	return k
}

// SearchCodeSemantic performs vector similarity search over :Code nodes.
// When scopeComponentNames is non-empty, results are restricted to symbols
// with PART_OF edges into those components. Scope filtering happens AFTER
// the ANN query (FalkorDB cannot pre-filter vector search), so scoped calls
// over-fetch internally — see scopeOverfetchK.
func (c *FalkorClient) SearchCodeSemantic(_ context.Context, embedding []float64, kind string, scopeComponentNames []string, limit int) ([]CodeNode, error) {
	if limit <= 0 {
		return nil, fmt.Errorf("SearchCodeSemantic: limit must be > 0, got %d", limit)
	}

	fetchK := limit
	if len(scopeComponentNames) > 0 {
		fetchK = scopeOverfetchK(limit)
	}

	vec32 := toFloat32Slice(embedding)
	vecLiteral := formatVecf32(vec32)

	// Add kind filter if specified
	kindFilter := ""
	params := map[string]any{}
	if kind != "" {
		kindFilter = "AND c.kind = $kind"
		params["kind"] = kind
	}

	// Add component scope filter if specified.
	scopeWith := ""
	if len(scopeComponentNames) > 0 {
		// Use WITH + MATCH pattern for RedisGraph compatibility
		// EXISTS { MATCH ... } is Neo4j-specific and not supported
		scopeWith = `
		WITH c, score
		MATCH (comp:Code {kind: 'component'})
		WHERE (c)-[:PART_OF]->(comp) AND comp.name IN $scopeNames`
		params["scopeNames"] = scopeComponentNames
	}

	query := fmt.Sprintf(`
		CALL db.idx.vector.queryNodes('Code', 'code_embedding', %d, %s)
		YIELD node AS c, score
		WHERE c.kind <> 'file'
		  %s
		%s
		RETURN toString(id(c)) AS uid,
		       c.name AS name,
		       c.qualified_name AS qualified_name,
		       c.kind AS kind,
		       c.file_path AS file_path,
		       c.start_line AS start_line,
		       c.end_line AS end_line,
		       c.signature AS signature,
		       c.doc_comment AS doc_comment,
		       score
		ORDER BY score DESC
		LIMIT %d
	`, fetchK, vecLiteral, kindFilter, scopeWith, limit)

	result, err := c.graph.Query(query, params, nil)
	if err != nil {
		return nil, fmt.Errorf("semantic search: %w", err)
	}

	var nodes []CodeNode
	for result.Next() {
		r := result.Record()
		if r == nil {
			continue
		}
		nodes = append(nodes, codeNodeFromRecord(r))
	}
	return nodes, nil
}

// SearchCodeBM25 performs full-text search over :Code node names.
// Unlike the ANN path, the fulltext yield is not candidate-capped, so every
// text match flows through the scope filter before ordering — scoped BM25
// has no starvation problem and needs no over-fetch.
func (c *FalkorClient) SearchCodeBM25(_ context.Context, queryText, kind string, scopeComponentNames []string, limit int) ([]CodeNode, error) {
	if limit <= 0 {
		return nil, fmt.Errorf("SearchCodeBM25: limit must be > 0, got %d", limit)
	}

	kindFilter := ""
	params := map[string]any{"q": queryText}
	if kind != "" {
		kindFilter = "AND c.kind = $kind"
		params["kind"] = kind
	}

	// Add component scope filter if specified
	scopeWith := ""
	if len(scopeComponentNames) > 0 {
		scopeWith = `
		WITH c, score
		MATCH (comp:Code {kind: 'component'})
		WHERE (c)-[:PART_OF]->(comp) AND comp.name IN $scopeNames`
		params["scopeNames"] = scopeComponentNames
	}

	q := fmt.Sprintf(`
		CALL db.idx.fulltext.queryNodes('Code', $q)
		YIELD node AS c, score
		WHERE c.kind <> 'file'
		  %s
		%s
		RETURN toString(id(c)) AS uid,
		       c.name AS name,
		       c.qualified_name AS qualified_name,
		       c.kind AS kind,
		       c.file_path AS file_path,
		       c.start_line AS start_line,
		       c.end_line AS end_line,
		       c.signature AS signature,
		       c.doc_comment AS doc_comment,
		       score AS bm25_score
		ORDER BY bm25_score DESC
		LIMIT %d
	`, kindFilter, scopeWith, limit)

	result, err := c.graph.Query(q, params, nil)
	if err != nil {
		return nil, fmt.Errorf("bm25 search: %w", err)
	}

	var nodes []CodeNode
	for result.Next() {
		r := result.Record()
		if r == nil {
			continue
		}
		nodes = append(nodes, codeNodeFromRecord(r))
	}
	return nodes, nil
}

// GetCallGraph traverses CALLS edges forward or reverse from a function.
func (c *FalkorClient) GetCallGraph(_ context.Context, qualifiedName, direction string, depth int, maxResults int) (*CallGraph, error) {
	if depth <= 0 || depth > 10 {
		return nil, fmt.Errorf("GetCallGraph: depth must be 1-10, got %d", depth)
	}
	if maxResults <= 0 {
		maxResults = 1000
	}

	var relPattern string
	if direction == "reverse" {
		relPattern = fmt.Sprintf("<-[:CALLS*1..%d]-", depth)
	} else {
		relPattern = fmt.Sprintf("-[:CALLS*1..%d]->", depth)
	}

	query := fmt.Sprintf(`
		MATCH (root:Code {qualified_name: $qname})
		WHERE root.kind IN ['function', 'method']
		OPTIONAL MATCH path = (root)%s(called:Code)
		WITH root, called, path
		UNWIND nodes(path) AS n
		UNWIND relationships(path) AS r
		RETURN toString(id(root)) AS root_uid,
		       root.name AS root_name,
		       toString(id(called)) AS called_uid,
		       called.name AS called_name,
		       called.qualified_name AS called_qname,
		       called.file_path AS called_path,
		       called.start_line AS called_line,
		       called.signature AS called_sig,
		       toString(id(n)) AS node_uid,
		       n.name AS node_name,
		       n.qualified_name AS node_qname,
		       n.kind AS node_kind,
		       n.file_path AS node_path,
		       n.start_line AS node_start,
		       n.end_line AS node_end,
		       n.signature AS node_sig,
		       toString(id(r)) AS rel_uid,
		       type(r) AS rel_type,
		       r.line AS rel_line,
		       toString(id(startNode(r))) AS rel_src_id,
		       toString(id(endNode(r))) AS rel_dst_id,
		       startNode(r).qualified_name AS rel_src_qname,
		       endNode(r).qualified_name AS rel_dst_qname
		LIMIT %d
	`, relPattern, maxResults)

	result, err := c.graph.Query(query, map[string]any{
		"qname": qualifiedName,
	}, nil)
	if err != nil {
		return nil, fmt.Errorf("get call graph: %w", err)
	}

	graph := &CallGraph{
		Root:      qualifiedName,
		Direction: direction,
		Depth:     depth,
	}

	seenNodes := make(map[string]bool)
	seenEdges := make(map[string]bool)

	for result.Next() {
		r := result.Record()
		nodeUID := getString(r, "node_uid")
		if nodeUID != "" && !seenNodes[nodeUID] {
			seenNodes[nodeUID] = true
			graph.Nodes = append(graph.Nodes, CodeNode{
				UID:           nodeUID,
				Name:          getString(r, "node_name"),
				QualifiedName: getString(r, "node_qname"),
				Kind:          getString(r, "node_kind"),
				FilePath:      getString(r, "node_path"),
				StartLine:     getInt(r, "node_start"),
				EndLine:       getInt(r, "node_end"),
				Signature:     getString(r, "node_sig"),
			})
		}

		relUID := getString(r, "rel_uid")
		if relUID != "" && !seenEdges[relUID] {
			seenEdges[relUID] = true
			// Edge endpoints are INTERNAL IDS — joinable against Nodes[].UID.
			// Qualified names ride along as display hints. Storage direction
			// is always caller→callee regardless of traversal direction, so
			// no swapping: Source=caller, Target=callee in both modes.
			graph.Edges = append(graph.Edges, CodeEdge{
				SourceUID:   getString(r, "rel_src_id"),
				TargetUID:   getString(r, "rel_dst_id"),
				SourceQName: getString(r, "rel_src_qname"),
				TargetQName: getString(r, "rel_dst_qname"),
				Type:        getString(r, "rel_type"),
				Line:        getInt(r, "rel_line"),
			})
		}
	}

	return graph, nil
}

// GetComponentTree returns all components with their child symbols and
// dependency lists. When workspaceRoot is non-empty, cross-component CALLS
// claims are corroborated against imports in the claiming component's
// sources: uncorroborated pairs (typically same-name resolution artifacts)
// move to UnverifiedDownstream/Upstream instead of polluting the trusted
// lists. Pass "" for legacy unfiltered behavior.
func (c *FalkorClient) GetComponentTree(ctx context.Context, workspaceRoot string) ([]ComponentNode, error) {
	query := `
		MATCH (comp:Code {kind: "component"})
		OPTIONAL MATCH (comp)<-[:PART_OF]-(sym:Code)
		RETURN comp.name AS name,
		       comp.role AS role,
		       comp.doc_comment AS description,
		       comp.file_path AS file_path,
		       count(DISTINCT sym) AS symbol_count,
		       collect(DISTINCT sym.qualified_name) AS symbols
		ORDER BY name
	`

	result, err := c.graph.Query(query, nil, nil)
	if err != nil {
		return nil, fmt.Errorf("get component tree: %w", err)
	}

	var components []ComponentNode
	for result.Next() {
		r := result.Record()
		comp := ComponentNode{
			Name:        getString(r, "name"),
			Role:        getString(r, "role"),
			Description: getString(r, "description"),
			FilePath:    getString(r, "file_path"),
			FileCount:   getInt(r, "symbol_count"),
			Symbols:     dedupeStrings(getStringSlice(r, "symbols")),
		}
		comp.Color = roleColor(comp.Role)
		components = append(components, comp)
	}

	// Dependency edges, aggregated per component pair.
	pairQ := `
		MATCH (a:Code)-[:PART_OF]->(ca:Code {kind: 'component'})
		MATCH (a)-[:CALLS]->(b)-[:PART_OF]->(cb:Code {kind: 'component'})
		WHERE ca <> cb
		RETURN ca.name AS from, cb.name AS to, count(DISTINCT a) AS w
	`
	pr, err := c.graph.Query(pairQ, nil, nil)
	if err != nil {
		return components, fmt.Errorf("component dependency query: %w", err)
	}

	type pair struct{ weight int }
	pairs := map[string]map[string]int{}
	for pr.Next() {
		r := pr.Record()
		from, to, w := getString(r, "from"), getString(r, "to"), getInt(r, "w")
		if pairs[from] == nil {
			pairs[from] = map[string]int{}
		}
		pairs[from][to] += w
	}

	if workspaceRoot == "" {
		// Legacy mode: everything lands in the trusted lists.
		for from, tos := range pairs {
			for to := range tos {
				addDep(components, from, to, true, true)
			}
		}
		return components, nil
	}

	verified := VerifyComponentImports(workspaceRoot, components, pairs)
	for from, tos := range pairs {
		for to := range tos {
			ok := verified[from+"/"+to]
			addDep(components, from, to, true, ok)
			addDep(components, to, from, false, ok)
		}
	}
	return components, nil
}

// depKey is "fromComponent/toComponent".
type depKey = string

func addDep(components []ComponentNode, name, dep string, downstream, verified bool) {
	for i := range components {
		if components[i].Name != name {
			continue
		}
		if downstream {
			if verified {
				components[i].Downstream = appendUniqueStr(components[i].Downstream, dep)
			} else {
				components[i].UnverifiedDownstream = appendUniqueStr(components[i].UnverifiedDownstream, dep)
			}
		} else {
			if verified {
				components[i].Upstream = appendUniqueStr(components[i].Upstream, dep)
			} else {
				components[i].UnverifiedUpstream = appendUniqueStr(components[i].UnverifiedUpstream, dep)
			}
		}
		return
	}
}

func appendUniqueStr(list []string, v string) []string {
	for _, x := range list {
		if x == v {
			return list
		}
	}
	return append(list, v)
}

// UpdateComponentMeta updates a component's name, role, description, and
// qualified_name after LLM enrichment.
//
// The node is matched on file_path — the stable natural key shared with
// UpsertCodeNode's MERGE — NEVER on the mutable qualified_name. Renaming
// component A to a name component B will later also receive makes
// qname-based matching hijack the wrong node (observed live: both api dirs
// DeleteOrphanComponents removes :Code component nodes that no longer have
// any symbols attached via PART_OF (ghosts left when a directory's last file
// disappears). Returns the number removed.
func (c *FalkorClient) DeleteOrphanComponents(_ context.Context) (int64, error) {
	query := `
		MATCH (comp:Code {kind: "component"})
		WHERE NOT ()-[:PART_OF]->(comp)
		DELETE comp
		RETURN count(*) AS deleted
	`
	result, err := c.graph.Query(query, nil, nil)
	if err != nil {
		return 0, fmt.Errorf("delete orphan components: %w", err)
	}
	if !result.Next() {
		return 0, nil
	}
	return int64(getInt(result.Record(), "deleted")), nil
}

// GetComponentsSymbolSummaries returns each component's CURRENT full symbol
// list as one-line descriptions, keyed by component file_path.
func (c *FalkorClient) GetComponentsSymbolSummaries(_ context.Context) (map[string][]string, error) {
	query := `
		MATCH (comp:Code {kind: "component"})<-[:PART_OF]-(sym:Code)
		WHERE sym.kind <> 'file' AND sym.kind <> 'component'
		RETURN comp.file_path AS path,
		       sym.kind + " " + sym.name + COALESCE(" " + sym.signature, "") AS desc
	`
	result, err := c.graph.Query(query, nil, nil)
	if err != nil {
		return nil, fmt.Errorf("get component symbol summaries: %w", err)
	}
	summaries := make(map[string][]string)
	for result.Next() {
		r := result.Record()
		path := getString(r, "path")
		desc := getString(r, "desc")
		if path == "" || desc == "" {
			continue
		}
		summaries[path] = append(summaries[path], desc)
	}
	return summaries, nil
}

// converged onto one node). file_path cannot collide.
func (c *FalkorClient) UpdateComponentMeta(_ context.Context, filePath, newName, role, description string) error {
	newQName := "component:" + newName
	query := `
		MATCH (c:Code {file_path: $path, kind: "component"})
		SET c.name = $name, c.role = $role, c.doc_comment = $desc, c.qualified_name = $new_qname
	`
	_, err := c.graph.Query(query, map[string]any{
		"path":      filePath,
		"name":      newName,
		"role":      role,
		"desc":      description,
		"new_qname": newQName,
	}, nil)
	if err != nil {
		return fmt.Errorf("update component meta %s: %w", filePath, err)
	}
	return nil
}

func getString(r interface{ Get(string) (any, bool) }, key string) string {
	v, ok := r.Get(key)
	if !ok || v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprintf("%v", v)
}

func getInt(r interface{ Get(string) (any, bool) }, key string) int {
	v, ok := r.Get(key)
	if !ok || v == nil {
		return 0
	}
	switch t := v.(type) {
	case int64:
		return int(t)
	case int:
		return t
	case float64:
		return int(t)
	}
	return 0
}

func getStringSlice(r interface{ Get(string) (any, bool) }, key string) []string {
	v, ok := r.Get(key)
	if !ok || v == nil {
		return nil
	}
	if arr, ok := v.([]any); ok {
		out := make([]string, 0, len(arr))
		for _, item := range arr {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

func dedupeStrings(in []string) []string {
	seen := make(map[string]bool)
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

var componentPalette = []string{
	"#5B9BD5", "#70B870", "#D4A853", "#9B59D5",
	"#E07070", "#5BBDD5", "#D5855B", "#7070E0",
	"#B8D470", "#D570B8", "#70D4B8", "#D4D470",
}

func roleColor(role string) string {
	if role == "" {
		return "#888888"
	}
	h := fnv.New32a()
	h.Write([]byte(role))
	return componentPalette[int(h.Sum32())%len(componentPalette)]
}

func toFloat32Slice(v []float64) []float32 {
	out := make([]float32, len(v))
	for i, f := range v {
		out[i] = float32(f)
	}
	return out
}

func formatVecf32(v []float32) string {
	if len(v) == 0 {
		return "vecf32([])"
	}
	parts := make([]string, len(v))
	for i, f := range v {
		parts[i] = fmt.Sprintf("%f", f)
	}
	return "vecf32([" + strings.Join(parts, ",") + "])"
}

// vecf32OrNull renders an embedding as a vecf32 literal, or NULL when empty.
// Assigning NULL in Cypher removes the property, which is the correct
// representation for nodes without embeddings (file/component pre-enrichment).
// Using vecf32([]) instead would attempt a zero-length vector write against
// the fixed-dimension vector index.
func vecf32OrNull(v []float32) string {
	if len(v) == 0 {
		return "NULL"
	}
	return formatVecf32(v)
}

const (
	defaultNodeBatchSize = 50
	defaultEdgeBatchSize = 200
)

// UpsertCodeNodeBatch creates or updates multiple :Code nodes in batches.
// Returns the UID for each node in the same order as the input slice.
func (c *FalkorClient) UpsertCodeNodeBatch(_ context.Context, nodes []CodeNode) ([]string, error) {
	if len(nodes) == 0 {
		return nil, nil
	}

	var allUIDs []string
	for i := 0; i < len(nodes); i += defaultNodeBatchSize {
		end := i + defaultNodeBatchSize
		if end > len(nodes) {
			end = len(nodes)
		}
		uids, err := c.upsertNodeChunk(nodes[i:end])
		if err != nil {
			return nil, fmt.Errorf("upsert batch %d-%d: %w", i, end, err)
		}
		allUIDs = append(allUIDs, uids...)
	}
	return allUIDs, nil
}

func (c *FalkorClient) upsertNodeChunk(nodes []CodeNode) ([]string, error) {
	query := `
		UNWIND $batch AS item
		MERGE (c:Code {
			file_path: item.path,
			qualified_name: item.qname,
			kind: item.kind
		})
		ON CREATE SET
			c.name = item.name,
			c.start_line = item.start,
			c.end_line = item.end,
			c.signature = item.sig,
			c.receiver = item.recv,
			c.language = item.lang,
			c.is_exported = item.exported,
			c.doc_comment = item.doc,
			c.role = item.role,
			c.file_hash = item.hash,
			c.indexed_at = item.indexed,
			c.code_embedding = CASE WHEN item.embedding IS NULL THEN NULL ELSE vecf32(item.embedding) END
		ON MATCH SET
			c.name = item.name,
			c.start_line = item.start,
			c.end_line = item.end,
			c.signature = item.sig,
			c.doc_comment = item.doc,
			c.role = item.role,
			c.file_hash = item.hash,
			c.indexed_at = item.indexed,
			c.code_embedding = CASE WHEN item.embedding IS NULL THEN NULL ELSE vecf32(item.embedding) END
		RETURN toString(id(c)) AS uid
	`

	batch := make([]any, len(nodes))
	for i, node := range nodes {
		// Empty embedding → nil → CASE stores NULL (property removed),
		// mirroring the single-node UpsertCodeNode behavior.
		var emb any
		if len(node.Embedding) > 0 {
			emb = float32SliceToAny(node.Embedding)
		}
		batch[i] = map[string]any{
			"path":      node.FilePath,
			"qname":     node.QualifiedName,
			"kind":      node.Kind,
			"name":      node.Name,
			"start":     node.StartLine,
			"end":       node.EndLine,
			"sig":       node.Signature,
			"recv":      node.Receiver,
			"lang":      node.Language,
			"exported":  node.IsExported,
			"doc":       node.DocComment,
			"role":      node.Role,
			"hash":      node.FileHash,
			"indexed":   node.IndexedAt,
			"embedding": emb,
		}
	}

	result, err := c.graph.Query(query, map[string]any{"batch": batch}, nil)
	if err != nil {
		return nil, fmt.Errorf("batch upsert: %w", err)
	}

	var uids []string
	for result.Next() {
		uids = append(uids, getString(result.Record(), "uid"))
	}
	if len(uids) != len(nodes) {
		return nil, fmt.Errorf("batch upsert: expected %d UIDs, got %d", len(nodes), len(uids))
	}
	return uids, nil
}

// CreateCodeEdgeBatch creates multiple edges in batches, grouped by edge type.
func (c *FalkorClient) CreateCodeEdgeBatch(_ context.Context, edges []CodeEdge) error {
	if len(edges) == 0 {
		return nil
	}

	// Group by edge type (relationship types must be literals in Cypher)
	groups := make(map[string][]CodeEdge)
	for _, e := range edges {
		groups[e.Type] = append(groups[e.Type], e)
	}

	for edgeType, group := range groups {
		for i := 0; i < len(group); i += defaultEdgeBatchSize {
			end := i + defaultEdgeBatchSize
			if end > len(group) {
				end = len(group)
			}
			if err := c.createEdgeChunk(edgeType, group[i:end]); err != nil {
				return fmt.Errorf("batch %s edges %d-%d: %w", edgeType, i, end, err)
			}
		}
	}
	return nil
}

func (c *FalkorClient) createEdgeChunk(edgeType string, edges []CodeEdge) error {
	query := fmt.Sprintf(`
		UNWIND $edges AS e
		MATCH (src:Code), (dst:Code)
		WHERE id(src) = toInteger(e.src) AND id(dst) = toInteger(e.dst)
		MERGE (src)-[r:%s]->(dst)
		SET r.line = e.line, r.object = e.object
	`, edgeType)

	batch := make([]any, len(edges))
	for i, e := range edges {
		batch[i] = map[string]any{
			"src":    e.SourceUID,
			"dst":    e.TargetUID,
			"line":   e.Line,
			"object": e.Object,
		}
	}

	_, err := c.graph.Query(query, map[string]any{"edges": batch}, nil)
	return err
}

func float32SliceToAny(v []float32) []any {
	if len(v) == 0 {
		return []any{}
	}
	out := make([]any, len(v))
	for i, f := range v {
		out[i] = float64(f)
	}
	return out
}

func codeNodeFromRecord(r interface{ Get(string) (any, bool) }) CodeNode {
	return CodeNode{
		UID:           getString(r, "uid"),
		Name:          getString(r, "name"),
		QualifiedName: getString(r, "qualified_name"),
		Kind:          getString(r, "kind"),
		FilePath:      getString(r, "file_path"),
		StartLine:     getInt(r, "start_line"),
		EndLine:       getInt(r, "end_line"),
		Signature:     getString(r, "signature"),
		DocComment:    getString(r, "doc_comment"),
	}
}
