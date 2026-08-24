package argus

import (
	"strings"
	"testing"
)

func TestResolveComponentScope_NilScope(t *testing.T) {
	comps := []ComponentNode{{Name: "Auth"}}
	got := resolveComponentScope(nil, comps)
	if got != nil {
		t.Fatalf("expected nil, got %v", got)
	}
}

func TestResolveComponentScope_EmptyName(t *testing.T) {
	comps := []ComponentNode{{Name: "Auth"}}
	got := resolveComponentScope(&ComponentScope{Name: ""}, comps)
	if got != nil {
		t.Fatalf("expected nil, got %v", got)
	}
}

func TestResolveComponentScope_FocusOnly(t *testing.T) {
	comps := []ComponentNode{
		{Name: "Auth", Downstream: []string{"DB", "Cache"}},
		{Name: "DB"},
	}
	got := resolveComponentScope(&ComponentScope{Name: "Auth", IncludeDeps: false}, comps)
	if len(got) != 1 || got[0] != "Auth" {
		t.Fatalf("expected [Auth], got %v", got)
	}
}

func TestResolveComponentScope_WithDeps(t *testing.T) {
	comps := []ComponentNode{
		{Name: "Auth", Downstream: []string{"DB", "Cache", "Logger"}},
		{Name: "DB"},
		{Name: "Cache"},
		{Name: "Logger"},
	}
	got := resolveComponentScope(&ComponentScope{Name: "Auth", IncludeDeps: true}, comps)
	if len(got) != 4 {
		t.Fatalf("expected 4 names (Auth + 3 deps), got %v", got)
	}
	if got[0] != "Auth" {
		t.Fatalf("first element should be Auth, got %s", got[0])
	}
}

func TestResolveComponentScope_WithMaxDeps(t *testing.T) {
	comps := []ComponentNode{
		{Name: "Auth", Downstream: []string{"DB", "Cache", "Logger"}},
	}
	got := resolveComponentScope(&ComponentScope{Name: "Auth", IncludeDeps: true, MaxDeps: 2}, comps)
	if len(got) != 3 {
		t.Fatalf("expected 3 names (Auth + 2 deps), got %v", got)
	}
}

func TestResolveComponentScope_ComponentNotFound(t *testing.T) {
	comps := []ComponentNode{{Name: "Auth"}}
	got := resolveComponentScope(&ComponentScope{Name: "NonExistent", IncludeDeps: true}, comps)
	// Should still return the name even if component not found in tree
	if len(got) != 1 || got[0] != "NonExistent" {
		t.Fatalf("expected [NonExistent], got %v", got)
	}
}

func TestFindScopeComponents_NilScope(t *testing.T) {
	comps := []ComponentNode{{Name: "Auth"}}
	focus, deps := findScopeComponents(nil, comps)
	if focus != nil || deps != nil {
		t.Fatalf("expected nil, nil")
	}
}

func TestFindScopeComponents_Found(t *testing.T) {
	comps := []ComponentNode{
		{Name: "Auth", Role: "Authentication", Downstream: []string{"DB"}},
		{Name: "DB", Role: "Data Store"},
		{Name: "API", Role: "HTTP Server"},
	}
	focus, deps := findScopeComponents(&ComponentScope{Name: "Auth", IncludeDeps: true}, comps)
	if focus == nil || focus.Name != "Auth" {
		t.Fatalf("expected focus=Auth, got %v", focus)
	}
	if len(deps) != 1 || deps[0].Name != "DB" {
		t.Fatalf("expected deps=[DB], got %v", deps)
	}
}

func TestFindScopeComponents_NotFound(t *testing.T) {
	comps := []ComponentNode{{Name: "Auth"}}
	focus, deps := findScopeComponents(&ComponentScope{Name: "Missing"}, comps)
	if focus != nil || deps != nil {
		t.Fatalf("expected nil, nil for missing component")
	}
}

func TestFindScopeComponents_MaxDeps(t *testing.T) {
	comps := []ComponentNode{
		{Name: "Auth", Downstream: []string{"DB", "Cache", "Logger"}},
		{Name: "DB"},
		{Name: "Cache"},
		{Name: "Logger"},
	}
	_, deps := findScopeComponents(&ComponentScope{Name: "Auth", IncludeDeps: true, MaxDeps: 1}, comps)
	if len(deps) != 1 {
		t.Fatalf("expected 1 dep with MaxDeps=1, got %d", len(deps))
	}
}

func TestBuildScopedComponentSummary_NilFocus(t *testing.T) {
	got := buildScopedComponentSummary(nil, nil)
	if got != "" {
		t.Fatalf("expected empty, got %q", got)
	}
}

func TestBuildScopedComponentSummary_Full(t *testing.T) {
	focus := &ComponentNode{
		Name:        "Auth",
		Role:        "Authentication",
		Description: "Handles user authentication and session management",
		FileCount:   15,
		Downstream:  []string{"DB", "Cache"},
		Upstream:    []string{"API"},
	}
	deps := []ComponentNode{
		{Name: "DB"},
		{Name: "Cache"},
	}
	got := buildScopedComponentSummary(focus, deps)

	checks := []string{
		"COMPONENT: Auth",
		"[Authentication]",
		"Handles user authentication",
		"15 symbols",
		"depends on: DB, Cache",
		"used by: API",
		"scope includes deps: DB, Cache",
	}
	for _, check := range checks {
		if !strings.Contains(got, check) {
			t.Errorf("summary missing %q\ngot: %s", check, got)
		}
	}
}

func TestBuildScopedComponentSummary_Minimal(t *testing.T) {
	focus := &ComponentNode{Name: "Simple", FileCount: 5}
	got := buildScopedComponentSummary(focus, nil)
	if !strings.Contains(got, "COMPONENT: Simple") {
		t.Errorf("expected COMPONENT: Simple, got %q", got)
	}
	if strings.Contains(got, "depends on") {
		t.Errorf("should not contain 'depends on' when no downstream")
	}
}

func TestBuildCodeContext_ScopedVsUnscoped(t *testing.T) {
	nodes := []CodeNode{
		{Kind: "function", Name: "Login", QualifiedName: "auth.Login", FilePath: "auth.go", StartLine: 10},
	}
	components := []ComponentNode{
		{Name: "Auth", Role: "Authentication", FileCount: 5},
	}

	// Unscoped: uses PROJECT prefix
	unscopedSummary := buildProjectSummary(components)
	unscoped := buildCodeContext(nodes, components, unscopedSummary, "how does login work")
	if !strings.Contains(unscoped, "PROJECT:") {
		t.Error("unscoped context should contain PROJECT:")
	}

	// Scoped: uses COMPONENT prefix
	focus := &ComponentNode{Name: "Auth", Role: "Authentication", FileCount: 5}
	scopedSummary := buildScopedComponentSummary(focus, nil)
	scoped := buildCodeContext(nodes, components, scopedSummary, "how does login work")
	if !strings.Contains(scoped, "COMPONENT: Auth") {
		t.Error("scoped context should contain COMPONENT: Auth")
	}
}

func TestFusionCodeNodes_Unchanged(t *testing.T) {
	semantic := []CodeNode{
		{QualifiedName: "a.Foo", Name: "Foo"},
		{QualifiedName: "a.Bar", Name: "Bar"},
	}
	bm25 := []CodeNode{
		{QualifiedName: "a.Bar", Name: "Bar"},
		{QualifiedName: "a.Baz", Name: "Baz"},
	}
	callgraph := []CodeNode{
		{QualifiedName: "a.Qux", Name: "Qux"},
	}

	fused := fusionCodeNodes(semantic, bm25, callgraph, DefaultRRFK)

	if len(fused) != 4 {
		t.Fatalf("expected 4 fused nodes, got %d", len(fused))
	}

	// Bar should be highest (appears in both semantic and BM25)
	if fused[0].QualifiedName != "a.Bar" {
		t.Errorf("expected Bar first (appears in both lists), got %s", fused[0].QualifiedName)
	}

	// Qux (callgraph only, half weight) should be last
	if fused[3].QualifiedName != "a.Qux" {
		t.Errorf("expected Qux last (callgraph half weight), got %s", fused[3].QualifiedName)
	}
}
