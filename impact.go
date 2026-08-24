package argus

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
)

// ── A3: Blast Radius / Impact Analysis (references/FEATURES.md §2 A3) ───

// SymbolRef identifies a code symbol with its citation and home component.
type SymbolRef struct {
	Name          string `json:"name"`
	QualifiedName string `json:"qualified_name"`
	Kind          string `json:"kind"`
	FilePath      string `json:"file_path"`
	StartLine     int    `json:"start_line"`
	Component     string `json:"component,omitempty"`
}

// CallerTier groups every distinct caller found at a given hop distance.
// Depth 1 = direct callers; 2 = their callers; etc.
type CallerTier struct {
	Depth   int         `json:"depth"`
	Callers []SymbolRef `json:"callers"`
}

// ComponentImpact aggregates how many callers fall inside one component.
type ComponentImpact struct {
	Name    string `json:"name"`
	Callers int    `json:"callers"`
}

// ImpactReport answers: "this symbol changed — what is affected, how far
// does it reach, and how risky is that?"
type ImpactReport struct {
	Query        string            `json:"query"`
	Root         SymbolRef         `json:"root"`
	MaxDepth     int               `json:"max_depth"`
	Tiers        []CallerTier      `json:"tiers"`
	TotalCallers int               `json:"total_callers"`
	Components   []ComponentImpact `json:"components"`
	Risk         RiskLevel         `json:"risk"`
	RiskReasons  []string          `json:"risk_reasons"`
}

// Impact computes the blast radius of changing a symbol: every function/
// method that transitively calls it, within maxDepth hops, grouped by depth
// and by owning component, with a transparent risk rating.
//
// Resolution: pass an exact qualified_name, or a bare name — bare names are
// unambiguous only when exactly one definition exists; otherwise an error
// lists the candidates so the caller can disambiguate (never guess).
func (a *AnalysisService) Impact(ctx context.Context, symbol string, maxDepth int) (*ImpactReport, error) {
	if strings.TrimSpace(symbol) == "" {
		return nil, fmt.Errorf("impact: symbol is required")
	}
	if maxDepth <= 0 {
		maxDepth = 2
	}
	if maxDepth > 10 {
		maxDepth = 10
	}

	// ── Resolve the root symbol ────────────────────────────────────────
	q := `
		MATCH (s:Code)
		WHERE s.kind IN ['function', 'method']
		  AND (s.qualified_name = $q OR s.name = $q)
		RETURN s.name AS name,
		       s.qualified_name AS qname,
		       s.kind AS kind,
		       s.file_path AS path,
		       s.language AS lang,
		       s.start_line AS line,
		       toString(id(s)) AS uid
		ORDER BY CASE WHEN s.qualified_name = $q THEN 0 ELSE 1 END, s.name
	`
	res, err := a.client.graph.Query(q, map[string]any{"q": symbol}, nil)
	if err != nil {
		return nil, fmt.Errorf("impact resolve: %w", err)
	}

	type rootCand struct {
		ref   SymbolRef
		uid   string
		qname string
	}
	var roots []rootCand
	for res.Next() {
		r := res.Record()
		rc := rootCand{
			ref: SymbolRef{
				Name:          getString(r, "name"),
				QualifiedName: getString(r, "qname"),
				Kind:          getString(r, "kind"),
				FilePath:      getString(r, "path"),
				StartLine:     getInt(r, "line"),
			},
			uid:   getString(r, "uid"),
			qname: getString(r, "qname"),
		}
		rc.ref.QualifiedName = rc.qname
		roots = append(roots, rc)
	}
	if len(roots) == 0 {
		return nil, fmt.Errorf("impact: symbol %q not found in graph", symbol)
	}
	// Exact-qname match wins; bare-name collisions must be disambiguated.
	exact := roots[:0]
	for _, r := range roots {
		if r.qname == symbol {
			exact = append(exact, r)
		}
	}
	if len(exact) > 0 {
		roots = exact
	}
	if len(roots) > 1 {
		names := make([]string, 0, len(roots))
		for _, r := range roots {
			names = append(names, r.qname)
		}
		return nil, fmt.Errorf(
			"impact: %q is ambiguous (%d definitions) — pass an exact qualified_name: %s",
			symbol, len(roots), strings.Join(names, ", "))
	}
	root := roots[0]

	// ── Traverse reverse call graph ───────────────────────────────────
	cg, err := a.client.GetCallGraph(ctx, root.qname, "reverse", maxDepth, 20000)
	if err != nil {
		return nil, fmt.Errorf("impact traverse: %w", err)
	}

	nodeByID := make(map[string]SymbolRef, len(cg.Nodes))
	for _, n := range cg.Nodes {
		nodeByID[n.UID] = SymbolRef{
			Name:          n.Name,
			QualifiedName: n.QualifiedName,
			Kind:          n.Kind,
			FilePath:      n.FilePath,
			StartLine:     n.StartLine,
		}
	}

	// Reversed adjacency: callee → [callers].
	calleeToCallers := map[string][]string{}
	for _, ed := range cg.Edges {
		if ed.Type != "CALLS" {
			continue
		}
		calleeToCallers[ed.TargetUID] = append(calleeToCallers[ed.TargetUID], ed.SourceUID)
	}

	tiersInt := bfsTiers(root.uid, calleeToCallers, maxDepth)

	// ── Component mapping ─────────────────────────────────────────────
	comps, _ := a.client.GetComponentTree(ctx, a.workspaceRoot)
	dirToComp := make(map[string]string, len(comps))
	for _, c := range comps {
		if c.FilePath != "" {
			dirToComp[normalizeDir(c.FilePath)] = c.Name
			// Also map parent-prefixes so subdirectory files resolve: a file
			// internal/agent/plugins/x.go belongs to the plugins component.
		}
	}
	componentOf := func(fp string) string {
		fp = normalizeDir(filepath.Dir(fp))
		if name, ok := dirToComp[fp]; ok {
			return name
		}
		// walk up until a known component dir matches (sub-packages)
		for {
			idx := strings.LastIndex(fp, "/")
			if idx <= 0 {
				break
			}
			fp = fp[:idx]
			if name, ok := dirToComp[fp]; ok {
				return name
			}
		}
		return ""
	}
	for uid := range nodeByID {
		n := nodeByID[uid]
		n.Component = componentOf(n.FilePath)
		nodeByID[uid] = n
	}
	root.ref.Component = componentOf(root.ref.FilePath)

	// ── Assemble tiers ────────────────────────────────────────────────
	report := &ImpactReport{
		Query:    symbol,
		Root:     root.ref,
		MaxDepth: maxDepth,
	}

	compCount := map[string]int{}
	for depth := 1; depth <= maxDepth; depth++ {
		ids := tiersInt[depth]
		if len(ids) == 0 {
			continue
		}
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		tier := CallerTier{Depth: depth}
		for _, id := range ids {
			ref := nodeByID[id]
			ref.Component = componentOf(ref.FilePath)
			tier.Callers = append(tier.Callers, ref)
			report.TotalCallers++
			if ref.Component != "" && ref.Component != root.ref.Component {
				compCount[ref.Component]++
			}
		}
		report.Tiers = append(report.Tiers, tier)
	}

	for name, cnt := range compCount {
		report.Components = append(report.Components, ComponentImpact{Name: name, Callers: cnt})
	}
	sort.Slice(report.Components, func(i, j int) bool {
		return report.Components[i].Callers > report.Components[j].Callers
	})

	// ── Risk scoring (transparent rules) ──────────────────────────────
	tt := DefaultHubThresholds()
	risk := RiskLow
	reasons := []string{}
	escalate := func(to RiskLevel, why string) {
		reasons = append(reasons, why)
		if rank(to) > rank(risk) {
			risk = to
		}
	}
	switch {
	case report.TotalCallers >= tt.Critical:
		escalate(RiskCritical, fmt.Sprintf("%d total callers (≥%d)", report.TotalCallers, tt.Critical))
	case report.TotalCallers >= tt.High:
		escalate(RiskHigh, fmt.Sprintf("%d total callers (≥%d)", report.TotalCallers, tt.High))
	case report.TotalCallers >= tt.Medium:
		escalate(RiskMedium, fmt.Sprintf("%d total callers (≥%d)", report.TotalCallers, tt.Medium))
	}
	if len(report.Components) >= 3 {
		escalate(RiskHigh, fmt.Sprintf("spans %d components", len(report.Components)))
	}

	// Junction bonus: is the ROOT itself a busy intersection?
	hubs, herr := a.Hubs(ctx, tt, 10000)
	if herr == nil {
		for _, h := range hubs {
			if h.QualifiedName == root.qname {
				if h.Junction {
					escalate(RiskCritical, "root is a junction hub (high fan-in AND fan-out)")
				} else if h.FanIn >= tt.Medium {
					escalate(RiskMedium, fmt.Sprintf("root has %d direct callers", h.FanIn))
				}
				break
			}
		}
	}
	if report.TotalCallers == 0 {
		reasons = append(reasons, "no inbound calls found — leaf symbol")
	}
	sort.Strings(reasons)

	report.Risk = risk
	report.RiskReasons = reasons
	return report, nil
}

// bfsTiers computes the earliest-hop depth for every reachable caller.
// Pure function — unit tested.
func bfsTiers(rootID string, calleeToCallers map[string][]string, maxDepth int) map[int][]string {
	depth := map[string]int{rootID: 0}
	frontier := []string{rootID}
	out := map[int][]string{}
	for d := 1; d <= maxDepth && len(frontier) > 0; d++ {
		var next []string
		for _, callee := range frontier {
			for _, caller := range calleeToCallers[callee] {
				if _, seen := depth[caller]; seen {
					continue // earliest hop wins
				}
				depth[caller] = d
				out[d] = append(out[d], caller)
				next = append(next, caller)
			}
		}
		frontier = next
	}
	return out
}

func rank(r RiskLevel) int {
	switch r {
	case RiskLow:
		return 0
	case RiskMedium:
		return 1
	case RiskHigh:
		return 2
	case RiskCritical:
		return 3
	}
	return 0
}

func normalizeDir(d string) string {
	d = filepath.ToSlash(filepath.Clean(d))
	return strings.Trim(d, "/")
}
