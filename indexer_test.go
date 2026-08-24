package argus

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// nopLogger returns a silent logger for tests.
func nopLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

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
		Name:         "mock",
		Extensions:   []string{".mock", ".mk"},
		NewParser:    func() (*Parser, error) { return NewParser(LangGo) },
		NewExtractor: func() (*Extractor, error) { return NewExtractor(LangGo) },
		Qualifier:    &GoQualifier{},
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
		"src/main.go":             "package main\nfunc main() {}\n",
		"src/api/handler.go":      "package api\nfunc Handle() {}\n",
		"src/api/handler_test.go": "package api\nfunc TestHandle() {}\n",
		"src/lib.rs":              "pub fn hello() {}\n",
		"src/index.js":            "function hello() {}\n",
		"src/app.test.js":         "test('hello', () => {});\n",
		"src/readme.txt":          "Hello world\n",
		".git/config":             "[core]\n",
		"vendor/dep.go":           "package dep\n",
		"node_modules/pkg.js":     "module.exports = {}\n",
	}
	for path, content := range files {
		full := filepath.Join(tmp, path)
		require.NoError(t, os.WriteFile(full, []byte(content), 0644))
	}

	idx := &Indexer{workers: 4, logger: nopLogger()}
	req := IndexRequest{
		Path: tmp,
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
		"main.go":  "package main\n",
		"lib.rs":   "pub fn hello() {}\n",
		"index.js": "function hello() {}\n",
	}
	for path, content := range files {
		require.NoError(t, os.WriteFile(filepath.Join(tmp, path), []byte(content), 0644))
	}

	idx := &Indexer{workers: 4, logger: nopLogger()}
	req := IndexRequest{
		Path:      tmp,
		Languages: []string{"go"},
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
		"main.go":          "package main\n",
		"generated/gen.go": "package generated\n",
	}
	for path, content := range files {
		require.NoError(t, os.WriteFile(filepath.Join(tmp, path), []byte(content), 0644))
	}

	idx := &Indexer{workers: 4, logger: nopLogger()}
	req := IndexRequest{
		Path:   tmp,
		Ignore: []string{"generated"},
	}

	entries, err := idx.walkDirectory(req)
	require.NoError(t, err)

	assert.Len(t, entries, 1)
	rel, _ := filepath.Rel(tmp, entries[0].Path)
	assert.Equal(t, "main.go", rel)
}

// ── Test File Detection ──────────────────────────────────────────────

func TestIsTestFileName_PerLanguage(t *testing.T) {
	plugins := PluginsByLanguage()

	cases := []struct {
		lang Language
		file string
		want bool
	}{
		{LangGo, "handler_test.go", true},
		{LangGo, "handler.go", false},
		{LangGo, "test_main.go", false}, // `test_` prefix is NOT a Go convention

		{LangJavaScript, "app.test.js", true},
		{LangJavaScript, "app.spec.jsx", true},
		{LangJavaScript, "app.js", false},

		{LangPython, "test_utils.py", true}, // pytest prefix convention
		{LangPython, "utils_test.py", true},
		{LangPython, "utils.py", false},

		{LangRust, "main.rs", false}, // Rust tests are inline #[cfg(test)]
	}

	for _, tc := range cases {
		t.Run(string(tc.lang)+"/"+tc.file, func(t *testing.T) {
			p, ok := plugins[tc.lang]
			require.True(t, ok)
			assert.Equal(t, tc.want, p.IsTestFileName(tc.file))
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

	er, err := extractor.Extract(result)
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

	er, err := extractor.Extract(result)
	require.NoError(t, err, "extraction should not fail on syntax errors")

	assert.GreaterOrEqual(t, len(er.Symbols), 1, "should extract at least partial symbols")
}

// ── Git File Discovery Tests ─────────────────────────────────────────

func TestPathContainsIgnored(t *testing.T) {
	tests := []struct {
		absPath  string
		root     string
		ignored  map[string]bool
		expected bool
	}{
		{"/project/src/main.go", "/project", map[string]bool{"vendor": true}, false},
		{"/project/vendor/dep.go", "/project", map[string]bool{"vendor": true}, true},
		{"/project/src/.venv/lib.py", "/project", map[string]bool{".venv": true}, true},
		{"/project/deep/nested/vendor/lib.go", "/project", map[string]bool{"vendor": true}, true},
		{"/project/src/main.go", "/project", map[string]bool{}, false},
	}

	for _, tt := range tests {
		t.Run(tt.absPath, func(t *testing.T) {
			got := pathContainsIgnored(tt.absPath, tt.root, tt.ignored)
			assert.Equal(t, tt.expected, got)
		})
	}
}

func TestGitRepoRoot(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not found in PATH")
	}

	// Create a temp git repo
	tmp := t.TempDir()
	cmd := exec.Command("git", "init", tmp)
	require.NoError(t, cmd.Run())

	root, ok := gitRepoRoot(tmp)
	assert.True(t, ok, "should detect git repo")
	assert.Equal(t, tmp, root)

	// Subdirectory should also resolve to repo root
	sub := filepath.Join(tmp, "src")
	require.NoError(t, os.MkdirAll(sub, 0755))
	root2, ok2 := gitRepoRoot(sub)
	assert.True(t, ok2)
	assert.Equal(t, tmp, root2)

	// Non-git directory
	nonGit := t.TempDir()
	_, ok3 := gitRepoRoot(nonGit)
	assert.False(t, ok3, "should not detect git repo in non-git dir")
}

func TestGitListFiles(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not found in PATH")
	}

	tmp := t.TempDir()

	// Init git repo
	run := func(args ...string) {
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Dir = tmp
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "cmd %v failed: %s", args, out)
	}

	run("git", "init")
	run("git", "config", "user.email", "test@test.com")
	run("git", "config", "user.name", "test")

	// Create files
	require.NoError(t, os.MkdirAll(filepath.Join(tmp, "src"), 0755))
	require.NoError(t, os.MkdirAll(filepath.Join(tmp, "vendor"), 0755))
	require.NoError(t, os.WriteFile(filepath.Join(tmp, "src", "main.go"), []byte("package main\n"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(tmp, "src", "lib.go"), []byte("package main\n"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(tmp, "vendor", "dep.go"), []byte("package dep\n"), 0644))

	// Create .gitignore to exclude vendor
	require.NoError(t, os.WriteFile(filepath.Join(tmp, ".gitignore"), []byte("vendor/\n"), 0644))

	// Add and commit
	run("git", "add", ".")
	run("git", "commit", "-m", "init")

	// List files
	paths, err := gitListFiles(tmp, tmp)
	require.NoError(t, err)

	// Convert to relative for easier assertion
	var relPaths []string
	for _, p := range paths {
		rel, _ := filepath.Rel(tmp, p)
		relPaths = append(relPaths, filepath.ToSlash(rel))
	}

	assert.Contains(t, relPaths, "src/main.go")
	assert.Contains(t, relPaths, "src/lib.go")
	assert.Contains(t, relPaths, ".gitignore")
	assert.NotContains(t, relPaths, "vendor/dep.go", "vendor should be excluded by .gitignore")
}

func TestGitListFiles_ScopeSubdir(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not found in PATH")
	}

	tmp := t.TempDir()

	run := func(args ...string) {
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Dir = tmp
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "cmd %v failed: %s", args, out)
	}

	run("git", "init")
	run("git", "config", "user.email", "test@test.com")
	run("git", "config", "user.name", "test")

	require.NoError(t, os.MkdirAll(filepath.Join(tmp, "src"), 0755))
	require.NoError(t, os.MkdirAll(filepath.Join(tmp, "docs"), 0755))
	require.NoError(t, os.WriteFile(filepath.Join(tmp, "src", "main.go"), []byte("package main\n"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(tmp, "docs", "readme.md"), []byte("# docs\n"), 0644))

	run("git", "add", ".")
	run("git", "commit", "-m", "init")

	// Only list files under src/
	scopeDir := filepath.Join(tmp, "src")
	paths, err := gitListFiles(tmp, scopeDir)
	require.NoError(t, err)

	assert.Len(t, paths, 1)
	assert.Contains(t, paths[0], "main.go")
}

func TestWalkDirectoryGit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not found in PATH")
	}

	tmp := t.TempDir()

	run := func(args ...string) {
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Dir = tmp
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "cmd %v failed: %s", args, out)
	}

	run("git", "init")
	run("git", "config", "user.email", "test@test.com")
	run("git", "config", "user.name", "test")

	// Create a .gitignore that excludes .venv
	require.NoError(t, os.WriteFile(filepath.Join(tmp, ".gitignore"), []byte(".venv/\n"), 0644))

	// Create source files
	require.NoError(t, os.MkdirAll(filepath.Join(tmp, "src"), 0755))
	require.NoError(t, os.MkdirAll(filepath.Join(tmp, ".venv", "lib"), 0755))
	require.NoError(t, os.WriteFile(filepath.Join(tmp, "src", "main.go"), []byte("package main\n"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(tmp, "src", "main_test.go"), []byte("package main\n"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(tmp, ".venv", "lib", "dep.py"), []byte("pass\n"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(tmp, "readme.txt"), []byte("hello\n"), 0644))

	run("git", "add", ".")
	run("git", "commit", "-m", "init")

	idx := &Indexer{workers: 4, logger: nopLogger()}
	req := IndexRequest{
		Path: tmp,
	}

	entries, err := idx.walkDirectory(req)
	require.NoError(t, err)

	var relPaths []string
	for _, e := range entries {
		rel, _ := filepath.Rel(tmp, e.Path)
		relPaths = append(relPaths, filepath.ToSlash(rel))
	}

	assert.Contains(t, relPaths, "src/main.go")
	assert.NotContains(t, relPaths, "src/main_test.go", "test files should be skipped")
	assert.NotContains(t, relPaths, ".venv/lib/dep.py", ".venv should be excluded by .gitignore")
	assert.NotContains(t, relPaths, "readme.txt", "non-source files should be skipped")
}

// ── Parallel Embedding Tests ─────────────────────────────────────────

type mockEmbedder struct {
	dim       int
	callCount int
	mu        sync.Mutex
	failCalls map[int]error // call index (0-based) → error to return
}

func (m *mockEmbedder) Embed(_ context.Context, texts []string) ([][]float32, error) {
	m.mu.Lock()
	idx := m.callCount
	m.callCount++
	err := m.failCalls[idx]
	m.mu.Unlock()

	if err != nil {
		return nil, err
	}

	result := make([][]float32, len(texts))
	for i := range texts {
		vec := make([]float32, m.dim)
		for j := range vec {
			vec[j] = float32(i+1) * 0.001
		}
		result[i] = vec
	}
	return result, nil
}

func (m *mockEmbedder) Dimension() int { return m.dim }

func TestEmbedAll_SingleBatch(t *testing.T) {
	emb := &mockEmbedder{dim: 4}
	texts := []string{"hello", "world"}

	result, errs := embedAll(context.Background(), emb, texts, 32)
	require.NoError(t, errFrom(errs))
	assert.Len(t, result, 2)
	assert.Len(t, result[0], 4)
	assert.Equal(t, 1, emb.callCount, "small input = single batch call")
	for _, e := range errs {
		assert.NoError(t, e)
	}
}

func TestEmbedAll_SequentialChunks(t *testing.T) {
	emb := &mockEmbedder{dim: 4}
	texts := make([]string, 100) // 4 chunks at batchSize=32

	result, errs := embedAll(context.Background(), emb, texts, 32)
	require.NoError(t, errFrom(errs))
	assert.Len(t, result, 100)
	for i, r := range result {
		assert.Len(t, r, 4, "embedding %d should have correct dimension", i)
	}
	assert.Equal(t, 4, emb.callCount, "100 texts @ 32/batch = 4 sequential calls")
}

// The regression this guards against: concurrent embedding + all-or-nothing
// discarded an ENTIRE run when one chunk timed out. embedAll must retry a
// failed chunk and keep every other chunk's work.
func TestEmbedAll_RetriesFailedChunk(t *testing.T) {
	emb := &mockEmbedder{dim: 4, failCalls: map[int]error{1: fmt.Errorf("timeout")}}
	texts := make([]string, 64) // 2 chunks; chunk #1 fails once then succeeds on retry

	result, errs := embedAll(context.Background(), emb, texts, 32)
	require.NoError(t, errFrom(errs))
	assert.Len(t, result, 64)
	for i, r := range result {
		assert.NotNil(t, r, "embedding %d must be present after retry", i)
	}
	assert.Equal(t, 3, emb.callCount, "2 chunks + 1 retry")
}

func TestEmbedAll_PartialRetention(t *testing.T) {
	// Call order: chunk0→call0(ok) · chunk1→call1(fail),retry call2(fail)=exhausted · chunk2→call3(ok)
	emb := &mockEmbedder{dim: 4, failCalls: map[int]error{
		1: fmt.Errorf("timeout"),
		2: fmt.Errorf("timeout"),
	}}
	texts := make([]string, 96) // 3 chunks of 32

	result, errs := embedAll(context.Background(), emb, texts, 32)

	for i := 0; i < 32; i++ {
		assert.NoError(t, errs[i], "chunk 0 has no error")
		assert.NotNil(t, result[i])
	}
	for i := 32; i < 64; i++ {
		assert.Error(t, errs[i], "exhausted chunk reports per-text error")
		assert.Nil(t, result[i], "failed chunk leaves nil vectors, not garbage")
	}
	for i := 64; i < 96; i++ {
		assert.NoError(t, errs[i], "chunk 2 recovered independently")
		assert.NotNil(t, result[i])
	}
	assert.Equal(t, 4, emb.callCount)
}

// errFrom collapses a per-text error slice into testify-friendly form.
func errFrom(errs []error) error {
	for _, e := range errs {
		if e != nil {
			return e
		}
	}
	return nil
}

// ── Float32 Conversion Test ──────────────────────────────────────────

func TestFloat32SliceToAny(t *testing.T) {
	// Empty slice
	result := float32SliceToAny(nil)
	assert.Empty(t, result)
	assert.NotNil(t, result)

	result2 := float32SliceToAny([]float32{})
	assert.Empty(t, result2)
	assert.NotNil(t, result2)

	// Normal conversion
	result3 := float32SliceToAny([]float32{1.0, 2.5, 3.7})
	assert.Len(t, result3, 3)
	assert.InDelta(t, 1.0, result3[0], 0.001)
	assert.InDelta(t, 2.5, result3[1], 0.001)
	assert.InDelta(t, 3.7, result3[2], 0.001)

	// Verify type is float64
	_, ok := result3[0].(float64)
	assert.True(t, ok, "elements should be float64")
}

// ── Describe For Embedding Test ──────────────────────────────────────

func TestDescribeForEmbedding(t *testing.T) {
	tests := []struct {
		name     string
		sym      CodeNode
		contains []string
	}{
		{
			name: "function with doc",
			sym: CodeNode{
				Kind:       "function",
				Name:       "HandleLogin",
				Signature:  "(ctx context.Context, req *LoginRequest) error",
				DocComment: "HandleLogin authenticates a user",
				FilePath:   "api/handler.go",
			},
			contains: []string{"HandleLogin authenticates a user", "function", "HandleLogin", "api/handler.go"},
		},
		{
			name: "method with receiver",
			sym: CodeNode{
				Kind:     "method",
				Name:     "Get",
				Receiver: "*Cache",
				FilePath: "cache/redis.go",
			},
			contains: []string{"method", "Get", "on", "*Cache"},
		},
		{
			name: "bare struct",
			sym: CodeNode{
				Kind: "struct",
				Name: "Config",
			},
			contains: []string{"struct", "Config"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			desc := describeForEmbedding(&tt.sym)
			for _, want := range tt.contains {
				assert.Contains(t, desc, want)
			}
		})
	}
}
