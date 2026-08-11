package argus

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ── Registry Tests ───────────────────────────────────────────────────

func TestRegistry_LookupByExtension(t *testing.T) {
	tests := []struct {
		ext      string
		wantLang Language
		wantOK   bool
	}{
		{".go", LangGo, true},
		{".rs", LangRust, true},
		{".js", LangJavaScript, true},
		{".jsx", LangJavaScript, true},
		{".mjs", LangJavaScript, true},
		{".py", LangPython, true},
		{".txt", "", false},
		{".c", "", false},
	}

	for _, tt := range tests {
		t.Run(tt.ext, func(t *testing.T) {
			plugin, ok := LookupByExtension(tt.ext)
			assert.Equal(t, tt.wantOK, ok)
			if ok {
				assert.Equal(t, tt.wantLang, plugin.Name)
			}
		})
	}
}

func TestRegistry_RegisterCustomLanguage(t *testing.T) {
	mockPlugin := &LanguagePlugin{
		Name:       "mock",
		Extensions: []string{".mock", ".mk"},
		NewParser:  func() (*Parser, error) { return NewParser(LangGo) },
		NewExtractor: func() (*Extractor, error) { return NewExtractor(LangGo) },
		Qualifier:  &GoQualifier{},
	}

	RegisterLanguage(mockPlugin)
	defer func() {
		// Clean up
		registryMu.Lock()
		delete(defaultRegistry, ".mock")
		delete(defaultRegistry, ".mk")
		registryMu.Unlock()
	}()

	plugin, ok := LookupByExtension(".mock")
	require.True(t, ok)
	assert.Equal(t, Language("mock"), plugin.Name)

	plugin2, ok := LookupByExtension(".mk")
	require.True(t, ok)
	assert.Equal(t, Language("mock"), plugin2.Name)
}

func TestRegistry_RegisteredExtensions(t *testing.T) {
	exts := RegisteredExtensions()
	assert.Contains(t, exts, ".go")
	assert.Contains(t, exts, ".rs")
	assert.Contains(t, exts, ".js")
	assert.Contains(t, exts, ".py")
}

// ── Walk + Filter Tests ──────────────────────────────────────────────

func TestIndexer_WalkAndFilter(t *testing.T) {
	tmp := t.TempDir()

	// Create test directory structure
	dirs := []string{
		"src",
		"src/api",
		".git",
		"vendor",
		"node_modules",
	}
	for _, d := range dirs {
		require.NoError(t, os.MkdirAll(filepath.Join(tmp, d), 0755))
	}

	// Create test files
	files := map[string]string{
		"src/main.go":          "package main\nfunc main() {}\n",
		"src/api/handler.go":   "package api\nfunc Handle() {}\n",
		"src/api/handler_test.go": "package api\nfunc TestHandle() {}\n",
		"src/lib.rs":           "pub fn hello() {}\n",
		"src/index.js":         "function hello() {}\n",
		"src/app.test.js":      "test('hello', () => {});\n",
		"src/readme.txt":       "Hello world\n",
		".git/config":          "[core]\n",
		"vendor/dep.go":        "package dep\n",
		"node_modules/pkg.js":  "module.exports = {}\n",
	}
	for path, content := range files {
		full := filepath.Join(tmp, path)
		require.NoError(t, os.WriteFile(full, []byte(content), 0644))
	}

	idx := &Indexer{workers: 4}
	req := IndexRequest{
		Path:        tmp,
		WorkspaceID: "ws-walk-test",
	}

	entries, err := idx.walkDirectory(req)
	require.NoError(t, err)

	// Collect discovered paths (relative)
	var paths []string
	for _, e := range entries {
		rel, _ := filepath.Rel(tmp, e.Path)
		paths = append(paths, filepath.ToSlash(rel))
	}

	// Should include source files
	assert.Contains(t, paths, "src/main.go")
	assert.Contains(t, paths, "src/api/handler.go")
	assert.Contains(t, paths, "src/lib.rs")
	assert.Contains(t, paths, "src/index.js")

	// Should NOT include:
	assert.NotContains(t, paths, "src/api/handler_test.go", "test files should be skipped")
	assert.NotContains(t, paths, "src/app.test.js", "test files should be skipped")
	assert.NotContains(t, paths, "src/readme.txt", "non-source files should be skipped")
	assert.NotContains(t, paths, ".git/config", ".git should be skipped")
	assert.NotContains(t, paths, "vendor/dep.go", "vendor should be skipped")
	assert.NotContains(t, paths, "node_modules/pkg.js", "node_modules should be skipped")
}

func TestIndexer_WalkWithLanguageFilter(t *testing.T) {
	tmp := t.TempDir()

	files := map[string]string{
		"main.go":    "package main\n",
		"lib.rs":     "pub fn hello() {}\n",
		"index.js":   "function hello() {}\n",
	}
	for path, content := range files {
		require.NoError(t, os.WriteFile(filepath.Join(tmp, path), []byte(content), 0644))
	}

	idx := &Indexer{workers: 4}
	req := IndexRequest{
		Path:        tmp,
		WorkspaceID: "ws-lang-filter",
		Languages:   []string{"go"},
	}

	entries, err := idx.walkDirectory(req)
	require.NoError(t, err)

	assert.Len(t, entries, 1)
	assert.Equal(t, LangGo, entries[0].Plugin.Name)
}

func TestIndexer_WalkWithCustomIgnore(t *testing.T) {
	tmp := t.TempDir()

	require.NoError(t, os.MkdirAll(filepath.Join(tmp, "generated"), 0755))
	files := map[string]string{
		"main.go":           "package main\n",
		"generated/gen.go":  "package generated\n",
	}
	for path, content := range files {
		require.NoError(t, os.WriteFile(filepath.Join(tmp, path), []byte(content), 0644))
	}

	idx := &Indexer{workers: 4}
	req := IndexRequest{
		Path:        tmp,
		WorkspaceID: "ws-ignore-test",
		Ignore:      []string{"generated"},
	}

	entries, err := idx.walkDirectory(req)
	require.NoError(t, err)

	assert.Len(t, entries, 1)
	rel, _ := filepath.Rel(tmp, entries[0].Path)
	assert.Equal(t, "main.go", rel)
}

// ── Test File Detection ──────────────────────────────────────────────

func TestIsTestFile(t *testing.T) {
	tests := []struct {
		name   string
		isTest bool
	}{
		{"handler_test.go", true},
		{"handler.go", false},
		{"app.test.js", true},
		{"app.spec.js", true},
		{"app.js", false},
		{"test_utils.py", true},
		{"utils.py", false},
		{"main.rs", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.isTest, isTestFile(tt.name))
		})
	}
}

// ── Qualifier Tests ──────────────────────────────────────────────────

func TestQualifier_Go(t *testing.T) {
	q := &GoQualifier{}

	assert.Equal(t, "github.com/user/repo/api.HandleLogin", q.Qualify("github.com/user/repo/api", "", "HandleLogin", "function"))
	assert.Equal(t, "github.com/user/repo/api.*Server.Handle", q.Qualify("github.com/user/repo/api", "*Server", "Handle", "method"))
	assert.Equal(t, "github.com/user/repo/api.User", q.Qualify("github.com/user/repo/api", "", "User", "struct"))
}

func TestQualifier_Rust(t *testing.T) {
	q := &RustQualifier{}

	assert.Equal(t, "myapp::auth::login", q.Qualify("myapp::auth", "", "login", "function"))
	assert.Equal(t, "myapp::auth::AuthService::validate", q.Qualify("myapp::auth", "AuthService", "validate", "method"))
	assert.Equal(t, "myapp::auth::AuthService", q.Qualify("myapp::auth", "", "AuthService", "struct"))
}

func TestQualifier_JS(t *testing.T) {
	q := &JSQualifier{}

	assert.Equal(t, "src/api.js::handleLogin", q.Qualify("src/api.js", "", "handleLogin", "function"))
	assert.Equal(t, "src/api.js::UserService.getUser", q.Qualify("src/api.js", "UserService", "getUser", "method"))
	assert.Equal(t, "src/api.js::UserService", q.Qualify("src/api.js", "", "UserService", "class"))
}

func TestQualifier_GoDiscoverRoot(t *testing.T) {
	tmp := t.TempDir()

	goMod := `module github.com/testuser/testproject

go 1.21
`
	require.NoError(t, os.WriteFile(filepath.Join(tmp, "go.mod"), []byte(goMod), 0644))

	q := &GoQualifier{}
	root, err := q.DiscoverRoot(tmp)
	require.NoError(t, err)
	assert.Equal(t, "github.com/testuser/testproject", root)
}

func TestQualifier_GoDiscoverRootFallback(t *testing.T) {
	tmp := t.TempDir()

	q := &GoQualifier{}
	root, err := q.DiscoverRoot(tmp)
	require.NoError(t, err)
	assert.Equal(t, tmp, root, "should fallback to directory path when no go.mod")
}

func TestQualifier_RustDiscoverRoot(t *testing.T) {
	tmp := t.TempDir()

	cargoToml := `[package]
name = "my-rust-app"
version = "0.1.0"
`
	require.NoError(t, os.WriteFile(filepath.Join(tmp, "Cargo.toml"), []byte(cargoToml), 0644))

	q := &RustQualifier{}
	root, err := q.DiscoverRoot(tmp)
	require.NoError(t, err)
	assert.Equal(t, "my-rust-app", root)
}

func TestQualifier_RustDiscoverRootFallback(t *testing.T) {
	q := &RustQualifier{}
	root, err := q.DiscoverRoot("/nonexistent")
	require.NoError(t, err)
	assert.Equal(t, "crate", root)
}

func TestQualifier_JSDiscoverRoot(t *testing.T) {
	tmp := t.TempDir()

	packageJSON := `{"name": "my-js-app", "version": "1.0.0"}`
	require.NoError(t, os.WriteFile(filepath.Join(tmp, "package.json"), []byte(packageJSON), 0644))

	q := &JSQualifier{}
	root, err := q.DiscoverRoot(tmp)
	require.NoError(t, err)
	assert.Equal(t, "my-js-app", root)
}

func TestQualifier_JSDiscoverRootFallback(t *testing.T) {
	q := &JSQualifier{}
	root, err := q.DiscoverRoot("/some/project")
	require.NoError(t, err)
	assert.Equal(t, "project", root)
}

// ── Component Detection Tests ────────────────────────────────────────

func TestComponentDetection(t *testing.T) {
	nodes := []CodeNode{
		{Name: "HandleLogin", QualifiedName: "api.HandleLogin", Kind: "function", FilePath: "src/api/handler.go"},
		{Name: "HandleLogout", QualifiedName: "api.HandleLogout", Kind: "function", FilePath: "src/api/handler.go"},
		{Name: "SaveUser", QualifiedName: "db.SaveUser", Kind: "function", FilePath: "src/db/store.go"},
		{Name: "GetCache", QualifiedName: "cache.GetCache", Kind: "function", FilePath: "src/cache/redis.go"},
		{Name: "Worker", QualifiedName: "worker.Worker", Kind: "struct", FilePath: "src/worker/pool.go"},
	}

	components := DetectComponents(nodes, "/project")

	assert.GreaterOrEqual(t, len(components), 3, "expected at least 3 components")

	// Components should have path-based names and empty roles (LLM fills roles later)
	nameSet := make(map[string]bool)
	for _, c := range components {
		nameSet[c.Name] = true
		assert.Equal(t, "component", c.Kind)
		assert.Equal(t, "", c.Role, "role should be empty before LLM enrichment")
		assert.NotEmpty(t, c.FilePath)
	}
}

func TestComponentDetection_Empty(t *testing.T) {
	components := DetectComponents(nil, "/project")
	assert.Empty(t, components)
}

func TestComponentDetection_SkipsFileAndComponentKinds(t *testing.T) {
	nodes := []CodeNode{
		{Name: "main.go", Kind: "file", FilePath: "main.go"},
		{Name: "app", Kind: "component", FilePath: "app"},
		{Name: "HandleLogin", Kind: "function", FilePath: "main.go"},
	}

	components := DetectComponents(nodes, "/project")
	assert.Len(t, components, 1, "should only create component for function, not file/component")
}

// ── Import Path Tests ────────────────────────────────────────────────

func TestBuildImportPath(t *testing.T) {
	roots := map[Language]string{
		LangGo:         "github.com/user/repo",
		LangRust:       "myapp",
		LangJavaScript: "myapp",
	}

	tests := []struct {
		lang     Language
		project  string
		file     string
		expected string
	}{
		{LangGo, "/project", "/project/internal/api/handler.go", "github.com/user/repo/internal/api"},
		{LangGo, "/project", "/project/main.go", "github.com/user/repo"},
		{LangRust, "/project", "/project/src/auth/login.rs", "myapp::auth"},
		{LangRust, "/project", "/project/src/main.rs", "myapp"},
		{LangJavaScript, "/project", "/project/src/api/handler.js", "src/api/handler.js"},
	}

	for _, tt := range tests {
		t.Run(string(tt.lang)+"_"+tt.file, func(t *testing.T) {
			result := buildImportPath(roots, tt.lang, tt.project, tt.file)
			assert.Equal(t, tt.expected, result)
		})
	}
}

// ── Hash Tests ───────────────────────────────────────────────────────

func TestHashFile(t *testing.T) {
	tmp := t.TempDir()
	path := filepath.Join(tmp, "test.go")
	require.NoError(t, os.WriteFile(path, []byte("package main\n"), 0644))

	hash1, err := hashFile(path)
	require.NoError(t, err)
	assert.Len(t, hash1, 64, "SHA-256 hash should be 64 hex chars")

	// Same content → same hash
	hash2, err := hashFile(path)
	require.NoError(t, err)
	assert.Equal(t, hash1, hash2)

	// Different content → different hash
	require.NoError(t, os.WriteFile(path, []byte("package main\nfunc main() {}\n"), 0644))
	hash3, err := hashFile(path)
	require.NoError(t, err)
	assert.NotEqual(t, hash1, hash3)
}


// ── Syntax Error Resilience ──────────────────────────────────────────

func TestExtractor_SyntaxErrors(t *testing.T) {
	// Malformed Go source — tree-sitter produces partial AST, should not panic
	const src = `package main

func ValidFunction() {
	return
}

func broken( {
	// missing close paren and params
}

type User struct {
	Name string
}
`
	parser, err := NewParser(LangGo)
	require.NoError(t, err)
	defer parser.Close()

	result, err := parser.ParseBytes([]byte(src))
	require.NoError(t, err, "tree-sitter should parse even with syntax errors")

	extractor, err := NewExtractor(LangGo)
	require.NoError(t, err)

	er, err := extractor.Extract(result, "ws-syntax-error")
	require.NoError(t, err, "extraction should not fail on syntax errors")

	// Should extract at least the valid function and struct
	assert.GreaterOrEqual(t, len(er.Symbols), 1, "should extract at least partial symbols")

	// Verify User struct was extracted
	var foundUser bool
	for _, sym := range er.Symbols {
		if sym.Name == "User" && sym.Kind == "struct" {
			foundUser = true
		}
	}
	assert.True(t, foundUser, "should extract User struct despite syntax errors")
}

func TestExtractor_RustSyntaxErrors(t *testing.T) {
	const src = `pub fn valid_function() -> bool {
    true
}

pub fn broken( -> {
    // malformed
}

pub struct Config {
    name: String,
}
`
	parser, err := NewParser(LangRust)
	require.NoError(t, err)
	defer parser.Close()

	result, err := parser.ParseBytes([]byte(src))
	require.NoError(t, err)

	extractor, err := NewExtractor(LangRust)
	require.NoError(t, err)

	er, err := extractor.Extract(result, "ws-rust-syntax-error")
	require.NoError(t, err, "extraction should not fail on syntax errors")

	assert.GreaterOrEqual(t, len(er.Symbols), 1, "should extract at least partial symbols")
}
