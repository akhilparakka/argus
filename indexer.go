package argus

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// IndexerOption configures optional Indexer behavior.
type IndexerOption func(*Indexer)

// WithProvider enables LLM-based component enrichment during indexing.
func WithProvider(p LLMProvider) IndexerOption {
	return func(idx *Indexer) { idx.provider = p }
}

// WithLogger sets a logger for diagnostic output.
// If nil, the indexer runs silently.
func WithLogger(l *slog.Logger) IndexerOption {
	return func(idx *Indexer) { idx.logger = l }
}

// Indexer orchestrates code indexing: walk → parse → extract → qualify → embed → store.
type Indexer struct {
	client   *FalkorClient
	embedder Embedder     // required for semantic search
	provider LLMProvider // optional — enables LLM component enrichment
	workers  int
	logger   *slog.Logger // optional — nil means silent
}

// storedSymbol tracks a symbol after it's been stored in FalkorDB.
type storedSymbol struct {
	uid       string
	name      string
	kind      string
	filePath  string
	startLine int
	endLine   int
}

// fileData tracks symbols and calls for a single file (used during call resolution).
type fileData struct {
	symbols []storedSymbol
	calls   []CallSite
}

// extractedFile holds parsed results for a single source file.
type extractedFile struct {
	relPath string
	hash    string
	plugin  *LanguagePlugin
	result  *ExtractResult
}

// NewIndexer creates a new indexer. embedder is required for semantic search.
func NewIndexer(client *FalkorClient, embedder Embedder, workers int, opts ...IndexerOption) (*Indexer, error) {
	if embedder == nil {
		return nil, fmt.Errorf("NewIndexer: embedder is required")
	}
	if workers <= 0 {
		workers = 8
	}
	idx := &Indexer{
		client:   client,
		embedder: embedder,
		workers:  workers,
		logger:   slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	for _, opt := range opts {
		opt(idx)
	}
	return idx, nil
}

// defaultIgnoreDirs are directories always skipped during indexing.
var defaultIgnoreDirs = map[string]bool{
	".git":        true,
	"vendor":      true,
	"node_modules": true,
	"target":      true,
	"dist":        true,
	"build":       true,
	"__pycache__": true,
	".next":       true,
	".nuxt":       true,
}

// testFileSuffixes are test file patterns skipped during indexing.
var testFileSuffixes = []string{
	"_test.go",
	".test.js", ".test.jsx", ".test.mjs",
	".spec.js", ".spec.jsx", ".spec.mjs",
}

var testFilePrefixes = []string{
	"test_",
}

// fileEntry holds a file discovered during directory walking.
type fileEntry struct {
	Path   string
	Plugin *LanguagePlugin
}

// Index indexes a directory of source code into FalkorDB.
func (idx *Indexer) Index(ctx context.Context, req IndexRequest) (*IndexResult, error) {
	start := time.Now()
	result := &IndexResult{}

	// 1. Discover language roots (module paths)
	roots := idx.discoverRoots(req.Path)

	// 2. Walk directory and collect files
	files, err := idx.walkDirectory(req)
	if err != nil {
		return nil, fmt.Errorf("walk directory: %w", err)
	}

	if len(files) == 0 {
		result.Duration = time.Since(start)
		return result, nil
	}

	// 3. Hash check (incremental indexing)
	existingHashes, err := idx.client.GetFileHashes(ctx, req.WorkspaceID)
	if err != nil {
		idx.logger.Warn("could not get file hashes, doing full reindex", "error", err)
		existingHashes = make(map[string]string)
	}

	var changedFiles []fileEntry
	currentHashes := make(map[string]string)
	for _, f := range files {
		hash, err := hashFile(f.Path)
		if err != nil {
			result.Errors = append(result.Errors, fmt.Errorf("hash %s: %w", f.Path, err))
			continue
		}
		relPath, _ := filepath.Rel(req.Path, f.Path)
		relPath = filepath.ToSlash(relPath)
		currentHashes[relPath] = hash

		if existingHashes[relPath] == hash {
			continue // unchanged, skip
		}
		changedFiles = append(changedFiles, f)
	}

	// 4. Delete stale nodes for changed/deleted files
	for relPath := range existingHashes {
		if _, exists := currentHashes[relPath]; !exists {
			// File was deleted
			if err := idx.client.DeleteCodeByFile(ctx, req.WorkspaceID, relPath); err != nil {
				result.Errors = append(result.Errors, fmt.Errorf("delete stale %s: %w", relPath, err))
			}
		}
	}
	for _, f := range changedFiles {
		relPath, _ := filepath.Rel(req.Path, f.Path)
		relPath = filepath.ToSlash(relPath)
		if err := idx.client.DeleteCodeByFile(ctx, req.WorkspaceID, relPath); err != nil {
			result.Errors = append(result.Errors, fmt.Errorf("delete changed %s: %w", relPath, err))
		}
	}

	if len(changedFiles) == 0 {
		result.Duration = time.Since(start)
		return result, nil
	}

	// 5. Parse + Extract (worker pool)
	extracted := make([]extractedFile, 0, len(changedFiles))
	var mu sync.Mutex
	var wg sync.WaitGroup

	fileCh := make(chan fileEntry, len(changedFiles))
	for _, f := range changedFiles {
		fileCh <- f
	}
	close(fileCh)

	workerCount := idx.workers
	if workerCount > len(changedFiles) {
		workerCount = len(changedFiles)
	}

	for i := 0; i < workerCount; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()

			// Each worker creates its own parser+extractor per language (not thread-safe)
			parsers := make(map[Language]*Parser)
			extractors := make(map[Language]*Extractor)
			defer func() {
				for _, p := range parsers {
					p.Close()
				}
			}()

			for f := range fileCh {
				lang := f.Plugin.Name

				// Lazy-init parser and extractor for this language
				if parsers[lang] == nil {
					p, err := f.Plugin.NewParser()
					if err != nil {
						mu.Lock()
						result.Errors = append(result.Errors, fmt.Errorf("create parser %s: %w", lang, err))
						mu.Unlock()
						continue
					}
					parsers[lang] = p
				}
				if extractors[lang] == nil {
					ext, err := f.Plugin.NewExtractor()
					if err != nil {
						mu.Lock()
						result.Errors = append(result.Errors, fmt.Errorf("create extractor %s: %w", lang, err))
						mu.Unlock()
						continue
					}
					extractors[lang] = ext
				}

				parseResult, err := parsers[lang].ParseFile(f.Path)
				if err != nil {
					mu.Lock()
					result.Errors = append(result.Errors, fmt.Errorf("parse %s: %w", f.Path, err))
					mu.Unlock()
					continue
				}

				er, err := extractors[lang].Extract(parseResult, req.WorkspaceID)
				if err != nil {
					mu.Lock()
					result.Errors = append(result.Errors, fmt.Errorf("extract %s: %w", f.Path, err))
					mu.Unlock()
					continue
				}

				relPath, _ := filepath.Rel(req.Path, f.Path)
				relPath = filepath.ToSlash(relPath)

				// Set file paths on extracted symbols
				for i := range er.Symbols {
					er.Symbols[i].FilePath = relPath
				}

				// Qualify names using the language plugin
				importPath := buildImportPath(roots, lang, req.Path, f.Path)
				for i := range er.Symbols {
					sym := &er.Symbols[i]
					sym.QualifiedName = f.Plugin.Qualifier.Qualify(
						importPath, sym.Receiver, sym.Name, sym.Kind,
					)
				}

				mu.Lock()
				extracted = append(extracted, extractedFile{
					relPath: relPath,
					hash:    currentHashes[relPath],
					plugin:  f.Plugin,
					result:  er,
				})
				mu.Unlock()
			}
		}()
	}
	wg.Wait()

	// 6. Embed (required — embedder is never nil)
	// Skip file and component nodes — they have no meaningful code to embed.
	var allSymbols []*CodeNode
	for i := range extracted {
		for j := range extracted[i].result.Symbols {
			sym := &extracted[i].result.Symbols[j]
			if sym.Kind == "file" || sym.Kind == "component" {
				continue
			}
			allSymbols = append(allSymbols, sym)
		}
	}

	if len(allSymbols) > 0 {
		texts := make([]string, len(allSymbols))
		for i, sym := range allSymbols {
			texts[i] = describeForEmbedding(sym)
		}

		embeddings, err := idx.embedder.Embed(ctx, texts)
		if err != nil {
			result.Errors = append(result.Errors, fmt.Errorf("embed: %w", err))
		} else if len(embeddings) != len(allSymbols) {
			result.Errors = append(result.Errors, fmt.Errorf("embed: expected %d embeddings, got %d", len(allSymbols), len(embeddings)))
		} else {
			for i, emb := range embeddings {
				allSymbols[i].Embedding = emb
			}
		}
	}

	// 7. Store in FalkorDB
	now := time.Now().Unix()

	symbolsByName := make(map[string][]storedSymbol)
	fileIndex := make(map[string]*fileData)
	uidByQName := make(map[string]string) // qualified_name → UID cache

	for _, ef := range extracted {
		// Create file node
		fileNode := CodeNode{
			Name:          filepath.Base(ef.relPath),
			QualifiedName: "file:" + ef.relPath,
			Kind:          "file",
			FilePath:      ef.relPath,
			Language:      string(ef.plugin.Name),
			WorkspaceID:   req.WorkspaceID,
			FileHash:      ef.hash,
			IndexedAt:     now,
		}

		fileUID, err := idx.client.UpsertCodeNode(ctx, fileNode)
		if err != nil {
			result.Errors = append(result.Errors, fmt.Errorf("upsert file node %s: %w", ef.relPath, err))
			continue
		}
		result.NodesCreated++

		fd := &fileData{calls: ef.result.Calls}

		// Create symbol nodes + DEFINES edges
		for _, sym := range ef.result.Symbols {
			sym.IndexedAt = now
			symUID, err := idx.client.UpsertCodeNode(ctx, sym)
			if err != nil {
				result.Errors = append(result.Errors, fmt.Errorf("upsert symbol %s: %w", sym.QualifiedName, err))
				continue
			}
			result.NodesCreated++
			uidByQName[sym.QualifiedName] = symUID

			ss := storedSymbol{
				uid:       symUID,
				name:      sym.Name,
				kind:      sym.Kind,
				filePath:  ef.relPath,
				startLine: sym.StartLine,
				endLine:   sym.EndLine,
			}
			symbolsByName[sym.Name] = append(symbolsByName[sym.Name], ss)
			fd.symbols = append(fd.symbols, ss)

			// DEFINES edge: file → symbol
			edge := CodeEdge{
				SourceUID: fileUID,
				TargetUID: symUID,
				Type:      "DEFINES",
			}
			if err := idx.client.CreateCodeEdge(ctx, edge); err != nil {
				result.Errors = append(result.Errors, fmt.Errorf("create DEFINES edge: %w", err))
				continue
			}
			result.EdgesCreated++
		}

		fileIndex[ef.relPath] = fd
		result.FilesProcessed++
	}

	// 7b. Resolve CALLS edges
	callEdges := resolveCallEdges(fileIndex, symbolsByName)
	for _, edge := range callEdges {
		if err := idx.client.CreateCodeEdge(ctx, edge); err != nil {
			result.Errors = append(result.Errors, fmt.Errorf("create CALLS edge: %w", err))
			continue
		}
		result.EdgesCreated++
	}

	// 8. Components — detect and store
	var allNodes []CodeNode
	for _, ef := range extracted {
		allNodes = append(allNodes, ef.result.Symbols...)
	}
	components := DetectComponents(allNodes, req.Path)
	for _, comp := range components {
		comp.WorkspaceID = req.WorkspaceID
		comp.IndexedAt = now
		compUID, err := idx.client.UpsertCodeNode(ctx, comp)
		if err != nil {
			result.Errors = append(result.Errors, fmt.Errorf("upsert component %s: %w", comp.Name, err))
			continue
		}
		result.NodesCreated++

		// Create PART_OF edges: symbol → component (using cached UIDs)
		// Normalize component and symbol directories to the same path base.
		compDir := filepath.ToSlash(comp.FilePath)
		if filepath.IsAbs(compDir) {
			compDir = filepath.ToSlash(filepath.Clean(comp.FilePath))
		}
		for _, ef := range extracted {
			relDir := filepath.ToSlash(filepath.Dir(ef.relPath))
			if relDir == "." {
				relDir = filepath.ToSlash(filepath.Clean(req.Path))
			}
			// Normalize: if compDir is absolute, make relDir absolute too
			symDir := relDir
			if filepath.IsAbs(compDir) && !filepath.IsAbs(symDir) {
				symDir = filepath.ToSlash(filepath.Join(req.Path, symDir))
			}
			if compDir != symDir {
				continue
			}
			for _, sym := range ef.result.Symbols {
				symUID, ok := uidByQName[sym.QualifiedName]
				if !ok {
					continue
				}
				edge := CodeEdge{
					SourceUID: symUID,
					TargetUID: compUID,
					Type:      "PART_OF",
				}
				if err := idx.client.CreateCodeEdge(ctx, edge); err != nil {
					result.Errors = append(result.Errors, fmt.Errorf("create PART_OF edge: %w", err))
				} else {
					result.EdgesCreated++
				}
			}
		}
	}

	// 9. LLM enrichment — generate human-readable names, roles, descriptions
	if idx.provider != nil && len(components) > 0 {
		symbolSummaries := buildComponentSummaries(extracted, req.Path)
		enrichments, err := EnrichComponents(ctx, idx.provider, components, symbolSummaries)
		if err != nil {
			idx.logger.Warn("component enrichment failed, keeping path names", "error", err)
		} else {
			for _, comp := range components {
				if e, ok := enrichments[comp.FilePath]; ok {
					if err := idx.client.UpdateComponentMeta(ctx, req.WorkspaceID, comp.QualifiedName, e.Name, e.Role, e.Description); err != nil {
						idx.logger.Warn("update component meta failed", "component", comp.Name, "error", err)
					}
				}
			}
		}
	}

	result.Duration = time.Since(start)
	return result, nil
}

// buildComponentSummaries groups symbol descriptions by directory for the LLM prompt.
// Keys are directory paths matching CodeNode.FilePath from DetectComponents.
func buildComponentSummaries(extracted []extractedFile, rootPath string) map[string][]string {
	summaries := make(map[string][]string)
	for _, ef := range extracted {
		dir := filepath.Dir(ef.relPath)
		if dir == "" || dir == "." {
			dir = rootPath
		}
		for _, sym := range ef.result.Symbols {
			if sym.Kind == "file" || sym.Kind == "component" {
				continue
			}
			desc := fmt.Sprintf("%s %s", sym.Kind, sym.Name)
			if sym.Signature != "" {
				desc += " " + sym.Signature
			}
			summaries[dir] = append(summaries[dir], desc)
		}
	}
	return summaries
}

// discoverRoots finds the module/package root for each language found in the project.
func (idx *Indexer) discoverRoots(projectPath string) map[Language]string {
	roots := make(map[Language]string)

	registryMu.RLock()
	seen := make(map[Language]*LanguagePlugin)
	for _, p := range defaultRegistry {
		if _, ok := seen[p.Name]; !ok {
			seen[p.Name] = p
		}
	}
	registryMu.RUnlock()

	for lang, plugin := range seen {
		root, err := plugin.Qualifier.DiscoverRoot(projectPath)
		if err != nil {
			idx.logger.Warn("discover root failed", "language", lang, "error", err)
			roots[lang] = projectPath
			continue
		}
		roots[lang] = root
	}
	return roots
}

// walkDirectory walks the project directory and collects source files.
func (idx *Indexer) walkDirectory(req IndexRequest) ([]fileEntry, error) {
	ignoreSet := make(map[string]bool)
	for k, v := range defaultIgnoreDirs {
		ignoreSet[k] = v
	}
	for _, ig := range req.Ignore {
		ignoreSet[ig] = true
	}

	langFilter := make(map[string]bool)
	for _, l := range req.Languages {
		langFilter[l] = true
	}

	var files []fileEntry

	err := filepath.WalkDir(req.Path, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // skip unreadable entries
		}

		if d.IsDir() {
			name := d.Name()
			if ignoreSet[name] {
				return filepath.SkipDir
			}
			return nil
		}

		// Skip test files
		base := d.Name()
		if isTestFile(base) {
			return nil
		}

		ext := filepath.Ext(base)
		plugin, ok := LookupByExtension(ext)
		if !ok {
			return nil // unsupported language
		}

		// Apply language filter if specified
		if len(langFilter) > 0 && !langFilter[string(plugin.Name)] {
			return nil
		}

		files = append(files, fileEntry{Path: path, Plugin: plugin})
		return nil
	})

	return files, err
}

// isTestFile checks if a filename is a test file.
func isTestFile(name string) bool {
	for _, suffix := range testFileSuffixes {
		if strings.HasSuffix(name, suffix) {
			return true
		}
	}
	for _, prefix := range testFilePrefixes {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

// hashFile computes SHA-256 hash of a file.
func hashFile(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

// buildImportPath constructs the import path for a file within a project.
func buildImportPath(roots map[Language]string, lang Language, projectPath, filePath string) string {
	root, ok := roots[lang]
	if !ok {
		root = projectPath
	}

	relPath, err := filepath.Rel(projectPath, filePath)
	if err != nil {
		return filepath.Base(filePath)
	}
	relPath = filepath.ToSlash(relPath)
	dir := filepath.ToSlash(filepath.Dir(relPath))

	switch lang {
	case LangGo:
		if dir == "." {
			return root
		}
		return root + "/" + dir
	case LangRust:
		// Convert directory path to Rust module path
		dir = strings.ReplaceAll(dir, "/", "::")
		if dir == "." || dir == "src" {
			return root
		}
		dir = strings.TrimPrefix(dir, "src::")
		return root + "::" + dir
	case LangJavaScript:
		return relPath
	default:
		if dir == "." {
			return root
		}
		return root + "/" + dir
	}
}

// describeForEmbedding builds a semantically rich text for embedding a code symbol.
// Doc comment goes first (most valuable), then structural context fills in.
// Pattern: [doc comment]. [kind] [name] [on receiver]. [signature]. [in file_path]
func describeForEmbedding(sym *CodeNode) string {
	var parts []string
	if sym.DocComment != "" {
		parts = append(parts, sym.DocComment+".")
	}
	if sym.Kind == "method" && sym.Receiver != "" {
		parts = append(parts, sym.Kind, sym.Name, "on", sym.Receiver)
	} else {
		parts = append(parts, sym.Kind, sym.Name)
	}
	if sym.Signature != "" {
		parts = append(parts, sym.Signature)
	}
	if sym.FilePath != "" {
		parts = append(parts, "in", sym.FilePath)
	}
	return strings.Join(parts, " ")
}

// resolveCallEdges resolves call sites to CALLS edges using name-based lookup.
// For each call, it finds the caller (by line containment) and callee (by name match).
// Deduplicates: one CALLS edge per unique caller→callee pair (keeps first line).
func resolveCallEdges(fileIndex map[string]*fileData, symbolsByName map[string][]storedSymbol) []CodeEdge {
	// Track unique caller→callee pairs to deduplicate
	type edgeKey struct{ callerUID, calleeUID string }
	seen := make(map[edgeKey]bool)
	var edges []CodeEdge

	for _, fd := range fileIndex {
		for _, call := range fd.calls {
			// 1. Find caller: which function/method in this file contains call.Line?
			callerUID := ""
			for _, sym := range fd.symbols {
				if (sym.kind == "function" || sym.kind == "method") &&
					sym.startLine <= call.Line && call.Line <= sym.endLine {
					callerUID = sym.uid
					break
				}
			}
			if callerUID == "" {
				continue // call is at package level or unresolvable
			}

			// 2. Find callee by name
			calleeUID := ""

			candidates := symbolsByName[call.CalleeName]
			if len(candidates) == 0 {
				continue // unresolved (stdlib, third-party, etc.)
			}

			if call.IsMethodCall {
				// For method calls, prefer method kind
				for _, c := range candidates {
					if c.kind == "method" {
						calleeUID = c.uid
						break
					}
				}
			}

			// Fallback: any function/method with matching name
			if calleeUID == "" {
				for _, c := range candidates {
					if c.kind == "function" || c.kind == "method" {
						calleeUID = c.uid
						break
					}
				}
			}

			if calleeUID == "" || callerUID == calleeUID {
				continue // skip self-calls and unresolved
			}

			// 3. Deduplicate
			key := edgeKey{callerUID, calleeUID}
			if seen[key] {
				continue
			}
			seen[key] = true

			edges = append(edges, CodeEdge{
				SourceUID: callerUID,
				TargetUID: calleeUID,
				Type:      "CALLS",
				Line:      call.Line,
			})
		}
	}

	return edges
}
