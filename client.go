package argus

import (
	"context"
	"fmt"
	"hash/fnv"
	"strings"

	falkordb "github.com/FalkorDB/falkordb-go/v2"
)

// FalkorClient manages a connection to FalkorDB for code intelligence operations.
type FalkorClient struct {
	db    *falkordb.FalkorDB
	graph *falkordb.Graph
	name  string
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

// NewFalkorClient creates a new client connected to the given FalkorDB instance.
// It creates the graph if it doesn't exist and sets up indexes.
func NewFalkorClient(addr, graphName string) (*FalkorClient, error) {
	db, err := falkordb.FalkorDBNew(&falkordb.ConnectionOption{Addr: addr})
	if err != nil {
		return nil, ErrFalkorDBUnavailable{Addr: addr, Err: err}
	}

	g := db.SelectGraph(graphName)
	c := &FalkorClient{db: db, graph: g, name: graphName}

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
		"CREATE INDEX FOR (c:Code) ON (c.workspace_id)",
		"CREATE INDEX FOR (c:Code) ON (c.kind)",
		"CREATE INDEX FOR (c:Code) ON (c.file_path)",
		"CREATE INDEX FOR (c:Code) ON (c.qualified_name)",
		"CREATE INDEX FOR (c:Code) ON (c.language)",
		"CREATE INDEX FOR (c:Code) ON (c.is_exported)",
		"CREATE INDEX FOR (c:Code) ON (c.indexed_at)",
		"CREATE INDEX FOR (c:Code) ON (c.role)",

		// Vector index for semantic search (768-dim, cosine)
		`CREATE VECTOR INDEX FOR (c:Code) ON (c.code_embedding)
		 OPTIONS {dimension:768, similarityFunction:'cosine'}`,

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
func (c *FalkorClient) UpsertCodeNode(_ context.Context, node CodeNode) (string, error) {
	vecLiteral := formatVecf32(node.Embedding)

	query := fmt.Sprintf(`
		MERGE (c:Code {
			workspace_id: $wid,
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
		"wid":      node.WorkspaceID,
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
		SET e.line = $line
		RETURN e
	`, edge.Type)

	params := map[string]any{
		"src":  edge.SourceUID,
		"dst":  edge.TargetUID,
		"line": edge.Line,
	}

	_, err := c.graph.Query(query, params, nil)
	if err != nil {
		return fmt.Errorf("create code edge %s->%s: %w", edge.SourceUID, edge.TargetUID, err)
	}
	return nil
}

// DeleteCodeByFile removes all :Code nodes for a given file path.
// DETACH DELETE also removes all connected edges automatically.
func (c *FalkorClient) DeleteCodeByFile(_ context.Context, workspaceID, filePath string) error {
	query := `
		MATCH (c:Code {workspace_id: $wid, file_path: $path})
		DETACH DELETE c
	`
	_, err := c.graph.Query(query, map[string]any{
		"wid":  workspaceID,
		"path": filePath,
	}, nil)
	if err != nil {
		return fmt.Errorf("delete code by file %s: %w", filePath, err)
	}
	return nil
}

// DeleteCodeByWorkspace removes ALL :Code nodes for a workspace (full reindex).
func (c *FalkorClient) DeleteCodeByWorkspace(_ context.Context, workspaceID string) error {
	query := `
		MATCH (c:Code {workspace_id: $wid})
		DETACH DELETE c
	`
	_, err := c.graph.Query(query, map[string]any{"wid": workspaceID}, nil)
	if err != nil {
		return fmt.Errorf("delete code by workspace %s: %w", workspaceID, err)
	}
	return nil
}

// GetFileHashes returns a map[filePath]fileHash for incremental reindexing.
func (c *FalkorClient) GetFileHashes(_ context.Context, workspaceID string) (map[string]string, error) {
	query := `
		MATCH (c:Code {workspace_id: $wid, kind: "file"})
		RETURN c.file_path AS path, c.file_hash AS hash
	`
	result, err := c.graph.Query(query, map[string]any{"wid": workspaceID}, nil)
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

// SearchCodeSemantic performs vector similarity search over :Code nodes.
func (c *FalkorClient) SearchCodeSemantic(_ context.Context, workspaceID string, embedding []float64, kind string, scopeComponentNames []string, limit int) ([]CodeNode, error) {
	if limit <= 0 {
		return nil, fmt.Errorf("SearchCodeSemantic: limit must be > 0, got %d", limit)
	}

	vec32 := toFloat32Slice(embedding)
	vecLiteral := formatVecf32(vec32)

	// Add kind filter if specified
	kindFilter := ""
	params := map[string]any{"wid": workspaceID}
	if kind != "" {
		kindFilter = "AND c.kind = $kind"
		params["kind"] = kind
	}

	// Add component scope filter if specified
	scopeWith := ""
	if len(scopeComponentNames) > 0 {
		// Use WITH + MATCH pattern for RedisGraph compatibility
		// EXISTS { MATCH ... } is Neo4j-specific and not supported
		scopeWith = `
		WITH c, score
		MATCH (comp:Code {workspace_id: $wid, kind: 'component'})
		WHERE (c)-[:PART_OF]->(comp) AND comp.name IN $scopeNames`
		params["scopeNames"] = scopeComponentNames
	}

	query := fmt.Sprintf(`
		CALL db.idx.vector.queryNodes('Code', 'code_embedding', %d, %s)
		YIELD node AS c, score
		WHERE c.workspace_id = $wid
		  AND c.kind <> 'file'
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
		LIMIT %d
	`, limit, vecLiteral, kindFilter, scopeWith, limit)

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
func (c *FalkorClient) SearchCodeBM25(_ context.Context, workspaceID, query, kind string, scopeComponentNames []string, limit int) ([]CodeNode, error) {
	if limit <= 0 {
		return nil, fmt.Errorf("SearchCodeBM25: limit must be > 0, got %d", limit)
	}

	kindFilter := ""
	params := map[string]any{"wid": workspaceID, "q": query}
	if kind != "" {
		kindFilter = "AND c.kind = $kind"
		params["kind"] = kind
	}

	// Add component scope filter if specified
	scopeWith := ""
	if len(scopeComponentNames) > 0 {
		scopeWith = `
		WITH c, score
		MATCH (comp:Code {workspace_id: $wid, kind: 'component'})
		WHERE (c)-[:PART_OF]->(comp) AND comp.name IN $scopeNames`
		params["scopeNames"] = scopeComponentNames
	}

	q := fmt.Sprintf(`
		CALL db.idx.fulltext.queryNodes('Code', $q)
		YIELD node AS c, score
		WHERE c.workspace_id = $wid
		  AND c.kind <> 'file'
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
func (c *FalkorClient) GetCallGraph(_ context.Context, workspaceID, qualifiedName, direction string, depth int, maxResults int) (*CallGraph, error) {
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
		MATCH (root:Code {workspace_id: $wid, qualified_name: $qname})
		WHERE root.kind IN ['function', 'method']
		OPTIONAL MATCH path = (root)%s(called:Code)
		WHERE called.workspace_id = $wid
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
		       startNode(r).qualified_name AS rel_src,
		       endNode(r).qualified_name AS rel_dst
		LIMIT %d
	`, relPattern, maxResults)

	result, err := c.graph.Query(query, map[string]any{
		"wid":   workspaceID,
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
			// For reverse queries, swap direction for display
			srcUID := getString(r, "rel_src")
			dstUID := getString(r, "rel_dst")
			if direction == "reverse" {
				srcUID, dstUID = dstUID, srcUID
			}
			graph.Edges = append(graph.Edges, CodeEdge{
				SourceUID: srcUID,
				TargetUID: dstUID,
				Type:      getString(r, "rel_type"),
				Line:      getInt(r, "rel_line"),
			})
		}
	}

	return graph, nil
}

// GetComponentTree returns all components with their child symbols and dependencies.
func (c *FalkorClient) GetComponentTree(_ context.Context, workspaceID string) ([]ComponentNode, error) {
	query := `
		MATCH (comp:Code {workspace_id: $wid, kind: "component"})
		OPTIONAL MATCH (comp)<-[:PART_OF]-(sym:Code)
		OPTIONAL MATCH (sym)-[:CALLS]->(down:Code)-[:PART_OF]->(downComp:Code)
		WHERE downComp <> comp
		OPTIONAL MATCH (up:Code)-[:CALLS]->(sym)-[:PART_OF]->(upComp:Code)
		WHERE upComp <> comp
		RETURN comp.name AS name,
		       comp.role AS role,
		       comp.doc_comment AS description,
		       comp.file_path AS file_path,
		       count(DISTINCT sym) AS symbol_count,
		       collect(DISTINCT sym.qualified_name) AS symbols,
		       collect(DISTINCT downComp.name) AS downstream,
		       collect(DISTINCT upComp.name) AS upstream
		ORDER BY name
	`

	result, err := c.graph.Query(query, map[string]any{"wid": workspaceID}, nil)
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
			Downstream:  dedupeStrings(getStringSlice(r, "downstream")),
			Upstream:    dedupeStrings(getStringSlice(r, "upstream")),
		}
		comp.Color = roleColor(comp.Role)
		components = append(components, comp)
	}
	return components, nil
}

// UpdateComponentMeta updates a component's name, role, and description after LLM enrichment.
func (c *FalkorClient) UpdateComponentMeta(_ context.Context, workspaceID, oldQName, newName, role, description string) error {
	newQName := "component:" + newName
	query := `
		MATCH (c:Code {workspace_id: $wid, qualified_name: $old_qname, kind: "component"})
		SET c.name = $name, c.role = $role, c.doc_comment = $desc, c.qualified_name = $new_qname
	`
	_, err := c.graph.Query(query, map[string]any{
		"wid":       workspaceID,
		"old_qname": oldQName,
		"name":      newName,
		"role":      role,
		"desc":      description,
		"new_qname": newQName,
	}, nil)
	if err != nil {
		return fmt.Errorf("update component meta %s: %w", oldQName, err)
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
			workspace_id: item.wid,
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
			c.code_embedding = vecf32(item.embedding)
		ON MATCH SET
			c.name = item.name,
			c.start_line = item.start,
			c.end_line = item.end,
			c.signature = item.sig,
			c.doc_comment = item.doc,
			c.role = item.role,
			c.file_hash = item.hash,
			c.indexed_at = item.indexed,
			c.code_embedding = vecf32(item.embedding)
		RETURN toString(id(c)) AS uid
	`

	batch := make([]any, len(nodes))
	for i, node := range nodes {
		batch[i] = map[string]any{
			"wid":       node.WorkspaceID,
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
			"embedding": float32SliceToAny(node.Embedding),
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
		SET r.line = e.line
	`, edgeType)

	batch := make([]any, len(edges))
	for i, e := range edges {
		batch[i] = map[string]any{
			"src":  e.SourceUID,
			"dst":  e.TargetUID,
			"line": e.Line,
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
