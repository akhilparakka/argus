package argus

import "sync"

// LanguagePlugin bundles everything needed to support one programming language.
type LanguagePlugin struct {
	Name         Language
	Extensions   []string
	NewParser    func() (*Parser, error)
	NewExtractor func() (*Extractor, error)
	Qualifier    SymbolQualifier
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
}

var RustPlugin = &LanguagePlugin{
	Name:         LangRust,
	Extensions:   []string{".rs"},
	NewParser:    func() (*Parser, error) { return NewParser(LangRust) },
	NewExtractor: func() (*Extractor, error) { return NewExtractor(LangRust) },
	Qualifier:    &RustQualifier{},
}

var JavaScriptPlugin = &LanguagePlugin{
	Name:         LangJavaScript,
	Extensions:   []string{".js", ".jsx", ".mjs"},
	NewParser:    func() (*Parser, error) { return NewParser(LangJavaScript) },
	NewExtractor: func() (*Extractor, error) { return NewExtractor(LangJavaScript) },
	Qualifier:    &JSQualifier{},
}

var PythonPlugin = &LanguagePlugin{
	Name:         LangPython,
	Extensions:   []string{".py", ".pyw"},
	NewParser:    func() (*Parser, error) { return NewParser(LangPython) },
	NewExtractor: func() (*Extractor, error) { return NewExtractor(LangPython) },
	Qualifier:    &PythonQualifier{},
}

func init() {
	RegisterLanguage(GoPlugin)
	RegisterLanguage(RustPlugin)
	RegisterLanguage(JavaScriptPlugin)
	RegisterLanguage(PythonPlugin)
}
