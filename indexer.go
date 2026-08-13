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
	"os/exec"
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
	embedder Embedder    // required for semantic search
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
	".git":          true,
	"vendor":        true,
	"node_modules":  true,
	"target":        true,
	"dist":          true,
	"build":         true,
	"__pycache__":   true,
	".next":         true,
	".nuxt":         true,
	".venv":         true,
	"venv":          true,
	"env":           true,
	".env":          true,
	"site-packages": true,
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
	idx.logger.Info("indexing started", "path", req.Path, "workspace", req.WorkspaceID)

	// 1. Discover language roots (module paths)
	roots := idx.discoverRoots(req.Path)
	idx.logger.Info("phase 1: discover roots done", "elapsed", time.Since(start))

	// 2. Walk directory and collect files
	files, err := idx.walkDirectory(req)
	if err != nil {
		return nil, fmt.Errorf("walk directory: %w", err)
	}

	idx.logger.Info("phase 2: walk directory done", "files", len(files), "elapsed", time.Since(start))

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

	idx.logger.Info("phase 3-4: hash check + stale deletion done",
		"total_files", len(files), "changed_files", len(changedFiles), "elapsed", time.Since(start))

	if len(changedFiles) == 0 {
		idx.logger.Info("no changed files, skipping reindex")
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
	idx.logger.Info("phase 5: parse + extract done",
		"extracted_files", len(extracted), "elapsed", time.Since(start))

	// 6. Embed (parallel workers — embedder is never nil)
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

		embeddings, err := embedParallel(ctx, idx.embedder, texts, 4)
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

	idx.logger.Info("phase 6: embedding done",
		"symbols_embedded", len(allSymbols), "elapsed", time.Since(start))

	// 7. Store in FalkorDB (batch upsert)
	now := time.Now().Unix()

	type pendingNode struct {
		relPath string
		isFile  bool
	}

	var allPendingNodes []CodeNode
	var pendingMeta []pendingNode
	fileIndex := make(map[string]*fileData)

	for _, ef := range extracted {
		// File node
		allPendingNodes = append(allPendingNodes, CodeNode{
			Name:          filepath.Base(ef.relPath),
			QualifiedName: "file:" + ef.relPath,
			Kind:          "file",
			FilePath:      ef.relPath,
			Language:      string(ef.plugin.Name),
			WorkspaceID:   req.WorkspaceID,
			FileHash:      ef.hash,
			IndexedAt:     now,
		})
		pendingMeta = append(pendingMeta, pendingNode{relPath: ef.relPath, isFile: true})

		// Symbol nodes
		for _, sym := range ef.result.Symbols {
			sym.IndexedAt = now
			allPendingNodes = append(allPendingNodes, sym)
			pendingMeta = append(pendingMeta, pendingNode{relPath: ef.relPath, isFile: false})
		}

		fileIndex[ef.relPath] = &fileData{calls: ef.result.Calls}
		result.FilesProcessed++
	}

	// Batch upsert all nodes
	uids, err := idx.client.UpsertCodeNodeBatch(ctx, allPendingNodes)
	if err != nil {
		return nil, fmt.Errorf("batch upsert nodes: %w", err)
	}
	result.NodesCreated += len(uids)

	// Map UIDs back and build edge data structures
	symbolsByName := make(map[string][]storedSymbol)
	uidByQName := make(map[string]string)
	fileUIDs := make(map[string]string)

	for i, meta := range pendingMeta {
		uid := uids[i]
		node := allPendingNodes[i]

		if meta.isFile {
			fileUIDs[meta.relPath] = uid
		} else {
			uidByQName[node.QualifiedName] = uid
			ss := storedSymbol{
				uid:       uid,
				name:      node.Name,
				kind:      node.Kind,
				filePath:  meta.relPath,
				startLine: node.StartLine,
				endLine:   node.EndLine,
			}
			symbolsByName[node.Name] = append(symbolsByName[node.Name], ss)
			fd := fileIndex[meta.relPath]
			fd.symbols = append(fd.symbols, ss)
		}
	}

	// Build DEFINES edges (file → each symbol in that file)
	var allEdges []CodeEdge
	for i, meta := range pendingMeta {
		if meta.isFile {
			continue
		}
		allEdges = append(allEdges, CodeEdge{
			SourceUID: fileUIDs[meta.relPath],
			TargetUID: uids[i],
			Type:      "DEFINES",
		})
	}

	// Resolve and append CALLS edges
	callEdges := resolveCallEdges(fileIndex, symbolsByName)
	allEdges = append(allEdges, callEdges...)

	// Batch create all edges
	if err := idx.client.CreateCodeEdgeBatch(ctx, allEdges); err != nil {
		result.Errors = append(result.Errors, fmt.Errorf("batch create edges: %w", err))
	} else {
		result.EdgesCreated += len(allEdges)
	}

	idx.logger.Info("phase 7: store nodes + edges done",
		"nodes", result.NodesCreated, "edges", result.EdgesCreated, "elapsed", time.Since(start))

	// 8. Components — detect and store (batch)
	var allDetectedNodes []CodeNode
	for _, ef := range extracted {
		allDetectedNodes = append(allDetectedNodes, ef.result.Symbols...)
	}
	components := DetectComponents(allDetectedNodes, req.Path)

	if len(components) > 0 {
		compNodes := make([]CodeNode, len(components))
		for i := range components {
			components[i].WorkspaceID = req.WorkspaceID
			components[i].IndexedAt = now
			compNodes[i] = components[i]
		}

		compUIDs, err := idx.client.UpsertCodeNodeBatch(ctx, compNodes)
		if err != nil {
			result.Errors = append(result.Errors, fmt.Errorf("batch upsert components: %w", err))
		} else {
			result.NodesCreated += len(compUIDs)

			// Build PART_OF edges: symbol → component
			var partOfEdges []CodeEdge
			for ci, comp := range components {
				compDir := filepath.ToSlash(comp.FilePath)
				if filepath.IsAbs(compDir) {
					compDir = filepath.ToSlash(filepath.Clean(comp.FilePath))
				}
				for _, ef := range extracted {
					relDir := filepath.ToSlash(filepath.Dir(ef.relPath))
					if relDir == "." {
						relDir = filepath.ToSlash(filepath.Clean(req.Path))
					}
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
						partOfEdges = append(partOfEdges, CodeEdge{
							SourceUID: symUID,
							TargetUID: compUIDs[ci],
							Type:      "PART_OF",
						})
					}
				}
			}

			if err := idx.client.CreateCodeEdgeBatch(ctx, partOfEdges); err != nil {
				result.Errors = append(result.Errors, fmt.Errorf("batch create PART_OF edges: %w", err))
			} else {
				result.EdgesCreated += len(partOfEdges)
			}
		}
	}

	idx.logger.Info("phase 8: component detection + storage done",
		"components", len(components), "elapsed", time.Since(start))

	// 9. LLM enrichment — generate human-readable names, roles, descriptions
	if idx.provider != nil && len(components) > 0 {
		idx.logger.Info("phase 9: LLM enrichment starting", "components", len(components))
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
			idx.logger.Info("phase 9: LLM enrichment done", "enriched", len(enrichments), "elapsed", time.Since(start))
		}

		// 10. Embed enriched components so they surface in semantic search.
		if len(enrichments) > 0 {
			idx.logger.Info("phase 10: embedding enriched components", "components", len(components))
			for i := range components {
				if e, ok := enrichments[components[i].FilePath]; ok {
					components[i].Name = e.Name
					components[i].Role = e.Role
					components[i].DocComment = e.Description
				}
			}
			texts := make([]string, len(components))
			for i := range components {
				texts[i] = describeForEmbedding(&components[i])
			}
			embeddings, err := embedParallel(ctx, idx.embedder, texts, 4)
			if err != nil {
				idx.logger.Warn("component embedding failed", "error", err)
			} else if len(embeddings) == len(components) {
				for i := range components {
					components[i].Embedding = embeddings[i]
				}
				if _, err := idx.client.UpsertCodeNodeBatch(ctx, components); err != nil {
					idx.logger.Warn("component embedding update failed", "error", err)
				} else {
					idx.logger.Info("phase 10: component embedding done", "embedded", len(components), "elapsed", time.Since(start))
				}
			}
		}
	}

	idx.logger.Info("indexing complete",
		"files", result.FilesProcessed, "nodes", result.NodesCreated,
		"edges", result.EdgesCreated, "errors", len(result.Errors),
		"total_elapsed", time.Since(start))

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

// walkDirectory discovers source files. It uses git ls-files when inside a
// git repository (respecting .gitignore automatically) and falls back to
// a filesystem walk with defaultIgnoreDirs for non-git directories.
func (idx *Indexer) walkDirectory(req IndexRequest) ([]fileEntry, error) {
	if repoRoot, ok := gitRepoRoot(req.Path); ok {
		idx.logger.Info("using git ls-files for file discovery", "repo_root", repoRoot)
		files, err := idx.walkDirectoryGit(req, repoRoot)
		if err != nil {
			idx.logger.Warn("git ls-files failed, falling back to directory walk", "error", err)
		} else {
			return files, nil
		}
	}
	return idx.walkDirectoryFallback(req)
}

// gitRepoRoot returns the git repository root for dir, or ("", false) if
// the directory is not inside a git repository.
func gitRepoRoot(dir string) (string, bool) {
	cmd := exec.Command("git", "-C", dir, "rev-parse", "--show-toplevel")
	out, err := cmd.Output()
	if err != nil {
		return "", false
	}
	return strings.TrimSpace(string(out)), true
}

// gitListFiles returns all tracked and untracked-but-not-ignored files
// under scopeDir within the git repo rooted at repoRoot.
// All returned paths are absolute.
func gitListFiles(repoRoot, scopeDir string) ([]string, error) {
	cmd := exec.Command("git", "-C", repoRoot,
		"ls-files", "--cached", "--others", "--exclude-standard", "-z")
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git ls-files: %w", err)
	}

	raw := strings.TrimRight(string(out), "\x00")
	if raw == "" {
		return nil, nil
	}
	entries := strings.Split(raw, "\x00")

	scopeDir = filepath.Clean(scopeDir) + string(filepath.Separator)

	var paths []string
	for _, rel := range entries {
		abs := filepath.Join(repoRoot, rel)
		if !strings.HasPrefix(abs, scopeDir) && abs != strings.TrimSuffix(scopeDir, string(filepath.Separator)) {
			continue
		}
		paths = append(paths, abs)
	}
	return paths, nil
}

// walkDirectoryGit uses git ls-files to discover source files, applying the
// same language filtering and test file exclusion as walkDirectoryFallback.
func (idx *Indexer) walkDirectoryGit(req IndexRequest, repoRoot string) ([]fileEntry, error) {
	paths, err := gitListFiles(repoRoot, req.Path)
	if err != nil {
		return nil, err
	}

	langFilter := make(map[string]bool)
	for _, l := range req.Languages {
		langFilter[l] = true
	}

	ignoreSet := make(map[string]bool)
	for _, ig := range req.Ignore {
		ignoreSet[ig] = true
	}

	var files []fileEntry
	for _, absPath := range paths {
		base := filepath.Base(absPath)

		if isTestFile(base) {
			continue
		}

		if len(ignoreSet) > 0 && pathContainsIgnored(absPath, req.Path, ignoreSet) {
			continue
		}

		ext := filepath.Ext(base)
		plugin, ok := LookupByExtension(ext)
		if !ok {
			continue
		}

		if len(langFilter) > 0 && !langFilter[string(plugin.Name)] {
			continue
		}

		files = append(files, fileEntry{Path: absPath, Plugin: plugin})
	}
	return files, nil
}

// pathContainsIgnored checks if any directory component in the path
// (relative to root) matches an entry in the ignore set.
func pathContainsIgnored(absPath, root string, ignoreSet map[string]bool) bool {
	rel, err := filepath.Rel(root, absPath)
	if err != nil {
		return false
	}
	for _, part := range strings.Split(filepath.ToSlash(rel), "/") {
		if ignoreSet[part] {
			return true
		}
	}
	return false
}

// walkDirectoryFallback walks the project directory using filepath.WalkDir
// with hardcoded ignore directories. Used when git is not available.
func (idx *Indexer) walkDirectoryFallback(req IndexRequest) ([]fileEntry, error) {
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
	if sym.Kind == "component" {
		if sym.Role != "" {
			parts = append(parts, sym.Role)
		}
		parts = append(parts, "component", sym.Name)
		if sym.DocComment != "" {
			parts = append(parts, sym.DocComment)
		}
		return strings.Join(parts, ". ")
	}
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

// embedParallel splits texts across multiple goroutines for concurrent embedding.
func embedParallel(ctx context.Context, embedder Embedder, texts []string, workers int) ([][]float32, error) {
	if workers <= 1 || len(texts) < workers*2 {
		return embedder.Embed(ctx, texts)
	}

	chunkSize := (len(texts) + workers - 1) / workers

	type embedResult struct {
		idx        int
		embeddings [][]float32
		err        error
	}

	ch := make(chan embedResult, workers)
	chunks := 0

	for i := 0; i < len(texts); i += chunkSize {
		end := i + chunkSize
		if end > len(texts) {
			end = len(texts)
		}
		chunkIdx := chunks
		chunk := texts[i:end]
		chunks++
		go func() {
			embs, err := embedder.Embed(ctx, chunk)
			ch <- embedResult{idx: chunkIdx, embeddings: embs, err: err}
		}()
	}

	ordered := make([][]float32, len(texts))
	var firstErr error

	for i := 0; i < chunks; i++ {
		r := <-ch
		if r.err != nil {
			if firstErr == nil {
				firstErr = r.err
			}
			continue
		}
		offset := r.idx * chunkSize
		copy(ordered[offset:], r.embeddings)
	}

	if firstErr != nil {
		return nil, firstErr
	}
	return ordered, nil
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
