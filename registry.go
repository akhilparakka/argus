package argus

import (
	"fmt"
	"regexp"
	"strings"
	"sync"
)

// LanguagePlugin bundles everything needed to support one programming language.
type LanguagePlugin struct {
	Name         Language
	Extensions   []string
	NewParser    func() (*Parser, error)
	NewExtractor func() (*Extractor, error)
	Qualifier    SymbolQualifier

	// ── Conventions used by analyses & indexing filters ────────────────
	// Per-language knowledge lives HERE so analysis code stays language-
	// blind. Hardcoding e.g. Go's `main`/`init` globally would suppress
	// true dead-code findings in languages where those names carry no
	// runtime meaning (Python/JS `main()` can genuinely be dead).

	// RuntimeEntryNames are functions invoked by the language runtime
	// rather than by project code (invisible to any call graph).
	RuntimeEntryNames []string

	// Test-file conventions, used to split references into production vs
	// test buckets. Empty = the language has no file-level test convention
	// (e.g. Rust tests are inline via #[cfg(test)]).
	TestFileSuffixes []string
	TestFilePrefixes []string

	// FuncDefPattern is a regexp template (%s = quoted symbol name)
	// matching a DEFINITION line for a symbol — used by text verification
	// to ignore a candidate's own declaration while counting references.
	FuncDefPattern string
}

var (
	registryMu      sync.RWMutex
	defaultRegistry = map[string]*LanguagePlugin{}
)

// RegisterLanguage registers a language plugin for all its file extensions.
func RegisterLanguage(p *LanguagePlugin) {
	registryMu.Lock()
	defer registryMu.Unlock()
	for _, ext := range p.Extensions {
		defaultRegistry[ext] = p
	}
}

// LookupByExtension returns the plugin for a file extension (e.g. ".go").
func LookupByExtension(ext string) (*LanguagePlugin, bool) {
	registryMu.RLock()
	defer registryMu.RUnlock()
	p, ok := defaultRegistry[ext]
	return p, ok
}

// PluginsByLanguage returns one plugin per registered language (extensions
// share a plugin; the map is deduplicated by Name).
func PluginsByLanguage() map[Language]*LanguagePlugin {
	registryMu.RLock()
	defer registryMu.RUnlock()
	out := make(map[Language]*LanguagePlugin)
	for _, p := range defaultRegistry {
		out[p.Name] = p
	}
	return out
}

// IsTestFileName reports whether fileName matches this language's test-file
// conventions. A plugin with no conventions never classifies tests.
func (p *LanguagePlugin) IsTestFileName(fileName string) bool {
	lower := strings.ToLower(fileName)
	for _, s := range p.TestFileSuffixes {
		if strings.HasSuffix(lower, strings.ToLower(s)) {
			return true
		}
	}
	for _, pre := range p.TestFilePrefixes {
		if strings.HasPrefix(lower, strings.ToLower(pre)) {
			return true
		}
	}
	return false
}

// DefinitionLineRe compiles this language's definition-line pattern for the
// given symbol name.
func (p *LanguagePlugin) DefinitionLineRe(symbol string) *regexp.Regexp {
	return regexp.MustCompile(fmt.Sprintf(p.FuncDefPattern, regexp.QuoteMeta(symbol)))
}

// RegisteredExtensions returns all registered file extensions.
func RegisteredExtensions() []string {
	registryMu.RLock()
	defer registryMu.RUnlock()
	exts := make([]string, 0, len(defaultRegistry))
	for ext := range defaultRegistry {
		exts = append(exts, ext)
	}
	return exts
}

var GoPlugin = &LanguagePlugin{
	Name:         LangGo,
	Extensions:   []string{".go"},
	NewParser:    func() (*Parser, error) { return NewParser(LangGo) },
	NewExtractor: func() (*Extractor, error) { return NewExtractor(LangGo) },
	Qualifier:    &GoQualifier{},

	RuntimeEntryNames: []string{"main", "init"}, // runtime-called, invisible to call graphs
	TestFileSuffixes:  []string{"_test.go"},
	FuncDefPattern:    `(?m)^\s*func\s+(?:\([^)]*\)\s*)?%s\s*\(`,
}

var RustPlugin = &LanguagePlugin{
	Name:         LangRust,
	Extensions:   []string{".rs"},
	NewParser:    func() (*Parser, error) { return NewParser(LangRust) },
	NewExtractor: func() (*Extractor, error) { return NewExtractor(LangRust) },
	Qualifier:    &RustQualifier{},

	RuntimeEntryNames: []string{"main"}, // init is a normal constructor name in Rust
	// Rust tests live inline via #[cfg(test)] — no file-level convention,
	// so test refs count as production refs (conservative direction).
	TestFileSuffixes: nil,
	FuncDefPattern:   `(?m)^\s*(?:pub\s+)?fn\s+%s\b`,
}

var JavaScriptPlugin = &LanguagePlugin{
	Name:         LangJavaScript,
	Extensions:   []string{".js", ".jsx", ".mjs"},
	NewParser:    func() (*Parser, error) { return NewParser(LangJavaScript) },
	NewExtractor: func() (*Extractor, error) { return NewExtractor(LangJavaScript) },
	Qualifier:    &JSQualifier{},

	RuntimeEntryNames: nil, // entry = whatever the platform invokes; nothing is magic
	TestFileSuffixes: []string{
		".test.js", ".test.jsx", ".test.mjs",
		".spec.js", ".spec.jsx", ".spec.mjs",
	},
	FuncDefPattern: `(?m)^\s*(?:export\s+)?(?:default\s+)?(?:async\s+)?function\s*\*?\s*%s\s*\(`,
}

var PythonPlugin = &LanguagePlugin{
	Name:         LangPython,
	Extensions:   []string{".py", ".pyw"},
	NewParser:    func() (*Parser, error) { return NewParser(LangPython) },
	NewExtractor: func() (*Extractor, error) { return NewExtractor(LangPython) },
	Qualifier:    &PythonQualifier{},

	RuntimeEntryNames: nil, // Python `main()` runs only if explicitly called — it CAN be dead
	TestFileSuffixes:  []string{"_test.py"},
	TestFilePrefixes:  []string{"test_"},
	FuncDefPattern:    `(?m)^\s*(?:async\s+)?def\s+%s\s*\(`,
}

func init() {
	RegisterLanguage(GoPlugin)
	RegisterLanguage(RustPlugin)
	RegisterLanguage(JavaScriptPlugin)
	RegisterLanguage(PythonPlugin)
}
