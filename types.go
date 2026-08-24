package argus

import (
	"context"
	"time"
)

// CodeNode represents a code entity in the knowledge graph.
type CodeNode struct {
	UID           string    `json:"uid,omitempty"`
	Name          string    `json:"name"`
	QualifiedName string    `json:"qualified_name"`
	Kind          string    `json:"kind"` // function | method | struct | interface | class | trait | constant | variable | file | package | component
	FilePath      string    `json:"file_path"`
	StartLine     int       `json:"start_line"`
	EndLine       int       `json:"end_line"`
	Signature     string    `json:"signature"`
	Receiver      string    `json:"receiver,omitempty"` // methods only
	Language      string    `json:"language"`
	IsExported    bool      `json:"is_exported"`
	DocComment    string    `json:"doc_comment"`
	Role          string    `json:"role,omitempty"`
	FileHash      string    `json:"file_hash,omitempty"` // file nodes only
	IndexedAt     int64     `json:"indexed_at"`
	Embedding     []float32 `json:"code_embedding,omitempty"`
	Score         float64   `json:"score,omitempty"` // search relevance score (not stored in DB)
}

// CodeEdge represents a relationship between two code entities.
type CodeEdge struct {
	SourceUID string `json:"source_uid"`
	TargetUID string `json:"target_uid"`
	Type      string `json:"type"`           // DEFINES | CALLS | IMPLEMENTS | IMPORTS | CONTAINS | PART_OF | HAS_METHOD
	Line      int    `json:"line,omitempty"` // for CALLS: line where call happens

	// CALLS-edge extras. SourceQName/TargetQName carry qualified names so
	// consumers never have to join UIDs against the node list (GetCallGraph
	// populates them; creation paths leave them empty). Object records the
	// receiver expression of a method call (`db` in db.SaveUser(x)) as a
	// disambiguation hint for same-name methods.
	SourceQName string `json:"source_qname,omitempty"`
	TargetQName string `json:"target_qname,omitempty"`
	Object      string `json:"object,omitempty"`
}

// IndexRequest configures what to index.
type IndexRequest struct {
	Path      string
	Languages []string // e.g. ["go", "rust"]
	Ignore    []string // e.g. [".git", "vendor"]
}

// IndexResult reports what was indexed.
type IndexResult struct {
	FilesProcessed int
	NodesCreated   int
	EdgesCreated   int
	Errors         []error
	Duration       time.Duration
}

// ComponentNode represents a detected component.
type ComponentNode struct {
	Name        string   `json:"name"`
	Role        string   `json:"role"`
	Description string   `json:"description"`
	Color       string   `json:"color"`
	FilePath    string   `json:"file_path"`
	FileCount   int      `json:"file_count"`
	Symbols     []string `json:"symbols"`
	Downstream  []string `json:"downstream"`
	Upstream    []string `json:"upstream"`

	// Dependency claims that could NOT be corroborated by an import in the
	// claiming component's sources. Same-name call resolution fabricates
	// these routinely (measured live: generic .Error()/.Subscribe() calls
	// wired onto wrong-package twins). Kept visible — hints, not silence —
	// but excluded from Downstream/Upstream so cards stay trustworthy.
	// Empty when no workspace root was available for verification.
	UnverifiedDownstream []string `json:"unverified_downstream,omitempty"`
	UnverifiedUpstream   []string `json:"unverified_upstream,omitempty"`
}

// ComponentScope restricts retrieval to symbols belonging to a specific component.
// When passed to Engine.Ask, the retrieval pipeline filters semantic and BM25
// results to only include symbols with PART_OF edges to the named component
// (and optionally its direct dependencies).
type ComponentScope struct {
	Name        string // component name to focus on
	IncludeDeps bool   // also search symbols from dependency components
	MaxDeps     int    // cap on dependency components (0 = no cap)
}

// ComponentEnrichment holds the LLM-generated metadata for a component.
type ComponentEnrichment struct {
	Dir         string `json:"dir"`
	Name        string `json:"name"`
	Role        string `json:"role"`
	Description string `json:"description"`
}

// Embedder turns text into dense vectors for semantic search.
type Embedder interface {
	Embed(ctx context.Context, texts []string) ([][]float32, error)
	Dimension() int
}

// CallGraph represents a function's call hierarchy.
type CallGraph struct {
	Root      string     `json:"root"`      // qualified_name
	Direction string     `json:"direction"` // forward | reverse
	Depth     int        `json:"depth"`
	Nodes     []CodeNode `json:"nodes"`
	Edges     []CodeEdge `json:"edges"`
}
