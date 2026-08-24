package argus

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAssignRisk(t *testing.T) {
	tt := DefaultHubThresholds() // med 4, high 10, crit 20; junction 5/5

	tests := []struct {
		name         string
		total        int
		fanIn        int
		fanOut       int
		wantRisk     RiskLevel
		wantJunction bool
	}{
		{"isolated", 0, 0, 0, RiskLow, false},
		{"below medium", 3, 2, 1, RiskLow, false},
		{"medium", 5, 4, 1, RiskMedium, false},
		{"high", 12, 10, 2, RiskHigh, false},
		{"critical", 25, 22, 3, RiskCritical, false}, // fan-out < 5 → not a junction

		// Junction = both axes ≥5. Escalates one tier, capped at critical.
		// total 3 (low base) + junction → medium
		{"junction escalates from low", 3, 5, 5, RiskMedium, true},
		// total 6 (medium base) + junction → high
		{"junction escalates from medium", 6, 5, 5, RiskHigh, true},
		// total 12 (high base) + junction → critical (capped)
		{"junction escalates from high to cap", 12, 6, 6, RiskCritical, true},
		// already critical stays critical
		{"junction at critical stays", 40, 30, 10, RiskCritical, true},

		// busy one axis only is NOT a junction
		{"fan-in only no junction", 11, 11, 0, RiskHigh, false},
		{"fan-out only no junction", 11, 0, 11, RiskHigh, false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotRisk, gotJunction := assignRisk(tc.total, tc.fanIn, tc.fanOut, tt)
			assert.Equal(t, tc.wantRisk, gotRisk)
			assert.Equal(t, tc.wantJunction, gotJunction)
		})
	}
}

// ── Per-language metadata (de-hardcoding refactor) ─────────────────────

// The exact regression flagged in review: a Python `main()` that nothing
// calls IS dead code and must appear. The old hardcoded global exclusion
// hid it forever.
func TestEntryPointExclusion_PerLanguage(t *testing.T) {
	clause := entryPointExclusion()

	assert.Contains(t, clause, "s.language = 'go'", "Go branch present")
	assert.Contains(t, clause, "s.name = 'init'")
	assert.Contains(t, clause, "s.name = 'main'")
	assert.Contains(t, clause, "s.language = 'rust'", "Rust main excluded")
	assert.NotContains(t, clause, "python", "Python must have NO entry exclusions — its main() can be dead")
}

func TestDefinitionLineRe_PerLanguage(t *testing.T) {
	plugins := PluginsByLanguage()

	tests := []struct {
		lang     Language
		line     string
		symbol   string
		expected bool
	}{
		{LangGo, "func truncate(s string, n int) string {", "truncate", true},
		{LangGo, "func (h *Handler) chat(w http.ResponseWriter) {", "chat", true},
		{LangGo, "fn truncate(s: &str) {", "truncate", false}, // Rust syntax must NOT match Go
		{LangRust, "    pub fn validate(req: &Request) -> bool {", "validate", true},
		{LangRust, "def validate(self):", "validate", false},
		{LangJavaScript, "function printBox(title, subtitle string) {", "printBox", true},
		{LangJavaScript, "export default function App(props) {", "App", true},
		{LangPython, "def main():", "main", true},
		{LangPython, "async def fetch_data(url):", "fetch_data", true},
		{LangPython, "func main() {", "main", false}, // Go syntax must NOT match Python
	}
	for _, tt := range tests {
		t.Run(string(tt.lang)+"|"+tt.line, func(t *testing.T) {
			re := plugins[tt.lang].DefinitionLineRe(tt.symbol)
			assert.Equal(t, tt.expected, re.MatchString(tt.line))
		})
	}
}

// THE regression test for the de-hardcoding refactor: in Python, `main()`
// runs only if explicitly called — a never-called Python main IS dead code
// and MUST survive analysis. The old hardcoded `NOT IN ['main','init']`
// hid it forever. Go's main remains excluded at query level (runtime entry).
func TestScanNameReferences_PythonDeadMainSurvives(t *testing.T) {
	root := t.TempDir()

	write := func(rel, content string) {
		p := filepath.Join(root, rel)
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(content), 0o644))
	}
	write("main.py", "def main():\n    pass\n")
	write("util.py", "def helper():\n    return 1\n")
	write("app.go", "package app\nfunc goHelper() {}\nfunc run() { goHelper() }\n")

	cands := []deadCand{
		{d: DeadCandidate{Name: "main", Kind: "function", Language: "python", FilePath: "main.py", StartLine: 1}, path: "main.py", lang: LangPython},
		{d: DeadCandidate{Name: "helper", Kind: "function", Language: "python", FilePath: "util.py", StartLine: 1}, path: "util.py", lang: LangPython},
		{d: DeadCandidate{Name: "goHelper", Kind: "function", Language: "go", FilePath: "app.go", StartLine: 2}, path: "app.go", lang: LangGo},
	}

	srcRefs, _, err := scanNameReferences(root, cands)
	require.NoError(t, err)

	assert.Empty(t, srcRefs["main"],
		"dead Python main() has zero references — must survive as dead")
	assert.Empty(t, srcRefs["helper"],
		"py helper's only occurrence is its own definition line — skipped, so it also reads as dead")
	assert.NotEmpty(t, srcRefs["goHelper"],
		"goHelper is called by run() — textual reference must be found")
}

// ── A3 Blast radius: pure BFS tier computation ────────────────────────

func TestBFSTiers(t *testing.T) {
	// Graph (caller → callee):
	//   L1a, L1b → root
	//   L2  → L1a
	//   L3  → L2
	//   cycleBack → L3 ; and root ← cycleBack (earliest depth wins)
	adj := map[string][]string{
		"root":      {"L1a", "L1b"},
		"L1a":       {"L2"},
		"L2":        {"L3"},
		"L3":        {"cycleBack"},
		"cycleBack": {"root"}, // would loop forever without visited-set
	}

	tiers := bfsTiers("root", adj, 10)

	assert.Len(t, tiers[1], 2, "two direct callers")
	assert.Equal(t, []string{"L2"}, tierNames(tiers[2]))
	assert.Equal(t, []string{"L3"}, tierNames(tiers[3]))
	assert.Equal(t, []string{"cycleBack"}, tierNames(tiers[4]))

	// Depth cap respected
	capped := bfsTiers("root", adj, 2)
	assert.Empty(t, capped[3], "depth cap stops expansion")
}

// helper used by the test above
func tierNames(ids []string) []string { return ids }

func TestImpactRiskEscalation_Reasons(t *testing.T) {
	// Pure sanity on the reason ladder via rank()
	assert.True(t, rank(RiskCritical) > rank(RiskHigh))
	assert.True(t, rank(RiskHigh) > rank(RiskMedium))
	assert.True(t, rank(RiskMedium) > rank(RiskLow))
}
