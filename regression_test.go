package argus

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// ── Scoped over-fetch (post-filter starvation fix) ─────────────────────

func TestScopeOverfetchK(t *testing.T) {
	tests := []struct {
		limit int
		want  int
	}{
		{1, 100},    // floor: min 100
		{5, 100},    // 5*10=50 → floored
		{10, 100},   // exactly at floor
		{20, 200},   // default limit → 10x
		{50, 500},   // linear scaling
		{100, 1000}, // ceiling reached exactly
		{200, 1000}, // capped
		{500, 1000}, // capped
	}
	for _, tt := range tests {
		assert.Equal(t, tt.want, scopeOverfetchK(tt.limit),
			"scopeOverfetchK(%d)", tt.limit)
	}
}

// ── Empty embedding semantics (NULL not vecf32([])) ────────────────────

func TestVecf32OrNull(t *testing.T) {
	assert.Equal(t, "NULL", vecf32OrNull(nil), "nil embedding must render NULL")
	assert.Equal(t, "NULL", vecf32OrNull([]float32{}), "empty embedding must render NULL")

	got := vecf32OrNull([]float32{0.5})
	assert.True(t, strings.HasPrefix(got, "vecf32(["), "non-empty must render vecf32 literal")
	assert.True(t, strings.HasSuffix(got, "])"))
}

// ── Canonical component directory keys (path reconciliation fix) ──────

func TestComponentDirKey(t *testing.T) {
	tests := []struct {
		name        string
		relFilePath string
		reqPath     string
		want        string
	}{
		{"nested file", "src/api/handler.go", "/project", "src/api"},
		{"deep file", "a/b/c/d.go", "/project", "a/b/c"},
		{"root-level file uses absolute root", "main.go", "/project", "/project"},
		{"dot dir normalizes to root", "./main.go", "/project", "/project"},
	}
	// Note: backslash handling is intentionally untested here — filepath.Dir
	// is platform-native, so separators are handled correctly by construction
	// on each OS and cannot be simulated cross-platform.

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := componentDirKey(tt.relFilePath, tt.reqPath)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestCompKey(t *testing.T) {
	assert.Equal(t, "src/api", compKey("src/api"), "relative dir passes through")
	assert.Equal(t, "/project", compKey("/project"), "absolute root passes through")
	assert.Equal(t, "/project/src", compKey("/project/src/"), "trailing slash cleaned")
}

func TestComponentDirKeyMatchesCompKey(t *testing.T) {
	// The invariant the PART_OF matching depends on: a root-level symbol's
	// key equals the component FilePath DetectComponents assigns (absolute
	// root), and nested symbols match their relative dir components.
	root := "/project"
	assert.Equal(t, compKey(root), componentDirKey("main.go", root))
	assert.Equal(t, compKey("internal/api"), componentDirKey("internal/api/server.go", root))
}

// ── Zero-vector guard (restored) ───────────────────────────────────────

func TestIsZeroVector(t *testing.T) {
	assert.True(t, isZeroVector(nil))
	assert.True(t, isZeroVector(make([]float32, 768)))
	assert.True(t, isZeroVector([]float32{0, 0, 0}))
	assert.False(t, isZeroVector([]float32{0, 0.000001, 0}))
	assert.False(t, isZeroVector([]float32{1}))
}

// ── Stale-scope detection helper ───────────────────────────────────────

func TestComponentExists(t *testing.T) {
	comps := []ComponentNode{
		{Name: "Auth Service"},
		{Name: "Data Store"},
	}

	assert.True(t, componentExists("Auth Service", comps))
	assert.True(t, componentExists("Data Store", comps))
	assert.False(t, componentExists("auth/service", comps), "pre-enrichment path names must NOT match enriched names")
	assert.False(t, componentExists("", comps))
	assert.False(t, componentExists("Missing", nil))
}

// ── Rerank safety blend (P2) ──────────────────────────────────────────

// The measured failure: rerank buried a rank-24 answer past the result cap.
// Blend must keep rerank's head order AND re-admit every fused candidate it
// dropped, in original fusion order — nothing evicted.
func TestBlendRerankSafety_RescuesBuriedAnswer(t *testing.T) {
	fused := make([]CodeNode, 30)
	for i := range fused {
		fused[i] = CodeNode{QualifiedName: fmt.Sprintf("n%02d", i)}
	}
	// Reranker drops n23 entirely and scrambles the rest.
	reranked := []CodeNode{fused[5], fused[1], fused[0]}
	reranked = append(reranked, fused[7:]...)
	reranked = append(reranked, fused[2:5]...)
	out := blendRerankSafety(reranked, fused)

	assert.Len(t, out, defaultFinalResultCap, "cap preserved")
	qs := map[string]bool{}
	for _, n := range out {
		qs[n.QualifiedName] = true
	}
	assert.True(t, qs["n05"], "rerank head kept")
	assert.Equal(t, "n05", out[0].QualifiedName, "rerank order leads")
	assert.True(t, qs["n23"], "buried answer must be re-admitted from fused tail")
}

func TestBlendRerankSafety_NoDuplicateNames(t *testing.T) {
	fused := []CodeNode{{QualifiedName: "a"}, {QualifiedName: "b"}}
	reranked := []CodeNode{fused[1], fused[0], fused[1]}
	out := blendRerankSafety(reranked, fused)
	count := map[string]int{}
	for _, n := range out {
		count[n.QualifiedName]++
	}
	assert.LessOrEqual(t, count["a"], 1)
	assert.LessOrEqual(t, count["b"], 1)
}

// ── Component name dedup (P1) ─────────────────────────────────────────

func TestUniqueComponentName(t *testing.T) {
	seen := map[string]bool{}
	assert.Equal(t, "HTTP API Server", uniqueComponentName(seen, "HTTP API Server", "api"))
	assert.Equal(t, "HTTP API Server (cmd/api)", uniqueComponentName(seen, "HTTP API Server", "cmd/api"),
		"second collision gets directory hint")
	assert.Equal(t, "HTTP API Server (2)", uniqueComponentName(seen, "HTTP API Server", ""),
		"hint-less collision gets counter")
	assert.Equal(t, "HTTP API Server (x)", uniqueComponentName(seen, "HTTP API Server", "x"),
		"dir hint is preferred over numeric suffix (more informative)")
}

// ── Python constant filter helper ─────────────────────────────────────

func TestIsUpperSnake(t *testing.T) {
	assert.True(t, isUpperSnake("MAX_RETRIES"))
	assert.True(t, isUpperSnake("A"))
	assert.False(t, isUpperSnake("runtime_var"))
	assert.False(t, isUpperSnake("Max"))
	assert.False(t, isUpperSnake("_"))
	assert.False(t, isUpperSnake("123"))
}
