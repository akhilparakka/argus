package argus

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// ── Analysis Service (references/FEATURES.md §2 A1+A2) ──────────────────
//
// Structural hints over the :Code graph. Every result here inherits the
// name-based CALLS resolution limits: occasional false edges between
// same-named symbols, invisible dynamic dispatch. Present outputs as
// candidates with citations for human verification — never as verdicts,
// never as CI gates.

// RiskLevel classifies how risky/interesting a structural finding is.
type RiskLevel string

const (
	RiskLow      RiskLevel = "low"
	RiskMedium   RiskLevel = "medium"
	RiskHigh     RiskLevel = "high"
	RiskCritical RiskLevel = "critical"
)

// HubScore describes a symbol's positional importance in the call graph.
//
//	fan-in  = distinct callers      (how much depends on it)
//	fan-out = distinct callees      (how much it depends on)
//
// High values on BOTH axes mark junction points — busy intersections where
// a change fans out in every direction.
type HubScore struct {
	Name          string    `json:"name"`
	QualifiedName string    `json:"qualified_name"`
	Kind          string    `json:"kind"`
	FilePath      string    `json:"file_path"`
	StartLine     int       `json:"start_line"`
	FanIn         int       `json:"fan_in"`
	FanOut        int       `json:"fan_out"`
	TotalDegree   int       `json:"total_degree"`
	Junction      bool      `json:"junction"` // high fan-in AND high fan-out
	Risk          RiskLevel `json:"risk"`

	// SharedDefinitions > 1 means multiple symbols share this name. Call
	// resolution merges same-name call sites onto one node, so FanIn/FanOut
	// may be inflated by traffic belonging to siblings. Generic method names
	// (String/Close/Error/Get…) hit this constantly. Confidence: treat
	// numbers as upper bounds; distinctive names are reliable.
	SharedDefinitions int `json:"shared_definitions"`
}

// HubThresholds sets the degree cutoffs for hub classification. Zero fields
// fall back to defaults (see DefaultHubThresholds).
type HubThresholds struct {
	Medium         int // total degree ≥ this → medium
	High           int // total degree ≥ this → high
	Critical       int // total degree ≥ this → critical
	JunctionFanIn  int // fan-in ≥ this AND…
	JunctionFanOut int // …fan-out ≥ this → junction escalation
}

// DefaultHubThresholds returns transparent, documented cutoffs rather than
// magic numbers buried in queries.
func DefaultHubThresholds() HubThresholds {
	return HubThresholds{
		Medium:         4,
		High:           10,
		Critical:       20,
		JunctionFanIn:  5,
		JunctionFanOut: 5,
	}
}

// DeadCandidate is a symbol that appears unreachable from within the
// indexed project: zero inbound CALLS and unexported.
type DeadCandidate struct {
	Name          string `json:"name"`
	QualifiedName string `json:"qualified_name"`
	Kind          string `json:"kind"`
	Language      string `json:"language"`
	FilePath      string `json:"file_path"`
	StartLine     int    `json:"start_line"`
	Reason        string `json:"reason"`
}

// AnalysisService runs structural analyses over an existing code graph.
// Safe to share across goroutines; the underlying client pools connections.
//
// workspaceRoot enables text-level verification: the code graph only sees
// call expressions, so method-values (`mux.Handle("/", s.chat)`),
// runtime entry points (main/init), and interface dispatch are invisible
// to it and would otherwise surface as false "dead" candidates. When a
// workspace root is provided, candidates are confirmed against raw text
// references before being reported.
type AnalysisService struct {
	client        *FalkorClient
	workspaceRoot string // optional; empty disables text verification
}

// NewAnalysisService creates an analyzer bound to a connected client.
// Pass workspaceRoot (the indexed project path) to enable text-level
// verification of dead-code candidates; pass "" to skip it.
func NewAnalysisService(client *FalkorClient, workspaceRoot string) *AnalysisService {
	return &AnalysisService{client: client, workspaceRoot: workspaceRoot}
}

// assignRisk maps a total degree to a risk tier, escalating one tier when
// the symbol is a junction (both axes busy). Pure function — unit tested.
func assignRisk(total, fanIn, fanOut int, t HubThresholds) (RiskLevel, bool) {
	junction := fanIn >= t.JunctionFanIn && fanOut >= t.JunctionFanOut

	level := RiskLow
	switch {
	case total >= t.Critical:
		level = RiskCritical
	case total >= t.High:
		level = RiskHigh
	case total >= t.Medium:
		level = RiskMedium
	}

	if junction && level != RiskCritical {
		switch level {
		case RiskLow:
			level = RiskMedium
		case RiskMedium:
			level = RiskHigh
		case RiskHigh:
			level = RiskCritical // one-tier ladder tops out here
		}
	}
	return level, junction
}

// degreeQuery computes fan-in/fan-out for every callable symbol in one
// aggregation pass. DISTINCT guards against duplicate parallel edges.
const degreeQuery = `
	MATCH (s:Code)
	WHERE s.kind IN ['function', 'method']
	OPTIONAL MATCH (caller:Code)-[:CALLS]->(s)
	WITH s, count(DISTINCT caller) AS fanIn
	OPTIONAL MATCH (s)-[:CALLS]->(callee:Code)
	WITH s, fanIn, count(DISTINCT callee) AS fanOut
	RETURN s.name AS name,
	       s.qualified_name AS qname,
	       s.kind AS kind,
	       s.file_path AS path,
	       s.start_line AS line,
	       fanIn, fanOut
`

// Hubs returns callable symbols ranked by total degree (fan-in + fan-out),
// most-connected first. Symbols below t.Medium total degree are omitted;
// pass limit ≤ 0 for the default 25.
func (a *AnalysisService) Hubs(ctx context.Context, t HubThresholds, limit int) ([]HubScore, error) {
	if t.Medium <= 0 && t.High <= 0 && t.Critical <= 0 {
		t = DefaultHubThresholds()
	}
	if limit <= 0 {
		limit = 25
	}

	result, err := a.client.graph.Query(degreeQuery, nil, nil)
	if err != nil {
		return nil, fmt.Errorf("hubs degree query: %w", err)
	}

	var hubs []HubScore
	for result.Next() {
		r := result.Record()
		fanIn := getInt(r, "fanIn")
		fanOut := getInt(r, "fanOut")
		total := fanIn + fanOut
		if total < t.Medium {
			continue
		}
		level, junction := assignRisk(total, fanIn, fanOut, t)
		hubs = append(hubs, HubScore{
			Name:          getString(r, "name"),
			QualifiedName: getString(r, "qname"),
			Kind:          getString(r, "kind"),
			FilePath:      getString(r, "path"),
			StartLine:     getInt(r, "line"),
			FanIn:         fanIn,
			FanOut:        fanOut,
			TotalDegree:   total,
			Junction:      junction,
			Risk:          level,
		})
	}

	sort.Slice(hubs, func(i, j int) bool {
		if hubs[i].TotalDegree != hubs[j].TotalDegree {
			return hubs[i].TotalDegree > hubs[j].TotalDegree
		}
		if hubs[i].FanIn != hubs[j].FanIn {
			return hubs[i].FanIn > hubs[j].FanIn
		}
		return hubs[i].Name < hubs[j].Name
	})
	if len(hubs) > limit {
		hubs = hubs[:limit]
	}

	// Shared-name detection: a hub whose name is defined N>1 times may be
	// absorbing sibling traffic (observed live: budget.go `String` showed
	// fan-in 64 while other String methods starved). Flag, don't hide —
	// the degree is still an upper bound on importance.
	if len(hubs) > 0 {
		names := make([]any, 0, len(hubs))
		for _, h := range hubs {
			names = append(names, h.Name)
		}
		defQ := `
			UNWIND $names AS n
			MATCH (s:Code {name: n})
			WHERE s.kind IN ['function', 'method']
			WITH n, count(s) AS defs
			RETURN n, defs
		`
		if dr, derr := a.client.graph.Query(defQ, map[string]any{"names": names}, nil); derr == nil {
			defCount := map[string]int{}
			for dr.Next() {
				rr := dr.Record()
				defCount[getString(rr, "n")] = getInt(rr, "defs")
			}
			for i := range hubs {
				hubs[i].SharedDefinitions = defCount[hubs[i].Name]
			}
		}
	}
	return hubs, nil
}

// entryPointExclusion builds a Cypher fragment excluding runtime entry
// points PER LANGUAGE from plugin metadata. Language-aware by construction:
// Go's main/init are excluded; Python's dead `main()` is NOT (it only runs
// if explicitly called, so it can genuinely be dead code).
func entryPointExclusion() string {
	var clauses []string
	for lang, p := range PluginsByLanguage() {
		if len(p.RuntimeEntryNames) == 0 {
			continue
		}
		nameOr := make([]string, 0, len(p.RuntimeEntryNames))
		for _, n := range p.RuntimeEntryNames {
			nameOr = append(nameOr, fmt.Sprintf("s.name = '%s'", n))
		}
		clauses = append(clauses,
			fmt.Sprintf("(s.language = '%s' AND (%s))", lang, strings.Join(nameOr, " OR ")))
	}
	if len(clauses) == 0 {
		return ""
	}
	return "AND NOT (" + strings.Join(clauses, " OR ") + ")"
}

// DeadCodeSummary reports what the dead-code pass saw, so callers can show
// "N candidates, M confirmed after text verification" instead of a bare list.
type DeadCodeSummary struct {
	GraphCandidates     int             `json:"graph_candidates"`
	DroppedAsReferenced int             `json:"dropped_as_referenced"`
	TestOnly            []DeadCandidate `json:"test_only,omitempty"`
	VerifiedDead        []DeadCandidate `json:"verified_dead"`

	// Unverified > 0 means no workspace root was configured, so candidates
	// could not be text-checked. Treat VerifiedDead as raw graph hints only.
	Unverified int `json:"unverified,omitempty"`
}

// scanNameReferences walks workspace source files and records where each
// candidate name occurs. Returns file:line references split by test vs
// non-test files. Definition lines ("func name(...)") of the candidate's
// own location are ignored — everything else counts as a live reference.
func scanNameReferences(root string, cands []deadCand) (map[string][]string, map[string][]string, error) {
	srcRefs := make(map[string][]string)
	testRefs := make(map[string][]string)

	// Word-boundary reference pattern per candidate name.
	patterns := make(map[string]*regexp.Regexp, len(cands))
	for _, c := range cands {
		patterns[c.d.Name] = regexp.MustCompile(`\b` + regexp.QuoteMeta(c.d.Name) + `\b`)
	}

	// Per-language definition-line matchers. Go's `func x(` must not match
	// Rust's `fn x(` or Python's `def x(` — a foreign-language definition
	// of the same name is NOT this candidate's declaration.
	plugins := PluginsByLanguage()
	defMatches := func(lang Language, name, line string) bool {
		pl, ok := plugins[lang]
		if !ok {
			return false // unknown language: conservative (count as reference)
		}
		return pl.DefinitionLineRe(name).MatchString(line)
	}
	isTestHere := func(fileName string) bool {
		pl, ok := LookupByExtension(filepath.Ext(fileName))
		return ok && pl.IsTestFileName(fileName)
	}

	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			if d != nil && d.IsDir() && defaultIgnoreDirs[d.Name()] {
				return filepath.SkipDir
			}
			return err
		}
		ext := filepath.Ext(path)
		if _, ok := LookupByExtension(ext); !ok {
			return nil
		}
		isTest := isTestHere(d.Name())

		data, err := os.ReadFile(path)
		if err != nil {
			return nil // unreadable: skip
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)

		lines := strings.Split(string(data), "\n")
		for i, line := range lines {
			for name, re := range patterns {
				if !re.MatchString(line) {
					continue
				}
				// Skip definition lines of same-named candidates whose
				// language's definition syntax this line matches, and which
				// live in this file.
				skip := false
				for _, c := range cands {
					if c.d.Name == name && c.path == rel &&
						defMatches(c.lang, name, line) {
						skip = true
						break
					}
				}
				if skip {
					continue
				}
				ref := fmt.Sprintf("%s:%d", rel, i+1)
				if isTest {
					testRefs[name] = append(testRefs[name], ref)
				} else {
					srcRefs[name] = append(srcRefs[name], ref)
				}
			}
		}
		return nil
	})
	return srcRefs, testRefs, err
}

type deadCand struct {
	d    DeadCandidate
	path string
	lang Language
}

// DeadCandidates lists unexported functions/methods with zero inbound CALLS
// edges AND — when a workspace root was provided — zero textual references
// in the indexed sources. Two-stage verification kills the dominant false
// positives that pure call-graph analysis cannot see:
//
//   - runtime entry points (main/init) are excluded up front
//   - method-value registrations (`mux.Handle("/", s.chat)`) carry no CALLS
//     edge but DO contain the name as text → dropped as referenced
//   - same-file helpers referenced before/after definition → dropped
//
// Remaining candidates survived both structural AND raw-text checks; they
// still warrant a human glance (implicit interface satisfaction leaves no
// textual trace), but precision jumps from ~7% to near-total.
func (a *AnalysisService) DeadCandidates(ctx context.Context, limit int) ([]DeadCandidate, DeadCodeSummary, error) {
	var summary DeadCodeSummary
	if limit <= 0 {
		limit = 100
	}

	query := fmt.Sprintf(`
		MATCH (s:Code)
		WHERE s.kind IN ['function', 'method']
		  AND s.is_exported = false
		  %s
		  AND NOT ()-[:CALLS]->(s)
		RETURN s.name AS name,
		       s.qualified_name AS qname,
		       s.kind AS kind,
		       s.file_path AS path,
		       s.language AS lang,
		       s.start_line AS line
		ORDER BY s.file_path, s.name
		LIMIT $limit
	`, entryPointExclusion())
	result, err := a.client.graph.Query(query, map[string]any{"limit": limit}, nil)
	if err != nil {
		return nil, summary, fmt.Errorf("dead candidates query: %w", err)
	}

	var cands []deadCand
	for result.Next() {
		r := result.Record()
		summary.GraphCandidates++
		cands = append(cands, deadCand{
			d: DeadCandidate{
				Name:          getString(r, "name"),
				QualifiedName: getString(r, "qname"),
				Kind:          getString(r, "kind"),
				Language:      getString(r, "lang"),
				FilePath:      getString(r, "path"),
				StartLine:     getInt(r, "line"),
				Reason:        "0 call-graph callers · 0 text references",
			},
			path: getString(r, "path"),
			lang: Language(getString(r, "lang")),
		})
	}

	if a.workspaceRoot == "" {
		summary.VerifiedDead = make([]DeadCandidate, len(cands))
		for i, c := range cands {
			c.d.Reason = "UNVERIFIED (no workspace root): 0 call-graph callers"
			summary.VerifiedDead[i] = c.d
		}
		return summary.VerifiedDead, summary, nil
	}

	srcRefs, testRefs, err := scanNameReferences(a.workspaceRoot, cands)
	if err != nil {
		return nil, summary, fmt.Errorf("text verification walk: %w", err)
	}

	for _, c := range cands {
		switch {
		case len(srcRefs[c.d.Name]) > 0:
			summary.DroppedAsReferenced++
		case len(testRefs[c.d.Name]) > 0:
			t := c.d
			t.Reason = fmt.Sprintf("test-only: %d test ref(s), 0 production refs", len(testRefs[t.Name]))
			summary.TestOnly = append(summary.TestOnly, t)
		default:
			summary.VerifiedDead = append(summary.VerifiedDead, c.d)
		}
	}
	return summary.VerifiedDead, summary, nil
}
