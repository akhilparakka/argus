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
	receiver  string // e.g. "*PgPool" — enables object-name matching at resolution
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
// Note: plain "env" is deliberately NOT ignored — Go projects commonly have
// internal/env or pkg/env packages, and skipping by bare name silently drops
// them from the graph. Python virtualenvs are still covered via ".venv" and
// "venv" plus gitignore-aware discovery; a content-signature check
// (pyvenv.cfg) is future work if plain-"env" venv dirs become a problem.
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
	".env":          true,
	"site-packages": true,
}

// Test-file detection lives on each LanguagePlugin (TestFileSuffixes/
// TestFilePrefixes) so conventions stay per-language.

// fileEntry holds a file discovered during directory walking.
type fileEntry struct {
	Path   string
	Plugin *LanguagePlugin
}

// Index indexes a directory of source code into FalkorDB.
func (idx *Indexer) Index(ctx context.Context, req IndexRequest) (*IndexResult, error) {
	start := time.Now()
	result := &IndexResult{}
	idx.logger.Info("indexing started", "path", req.Path)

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
	existingHashes, err := idx.client.GetFileHashes(ctx)
	if err != nil {
		idx.logger.Warn("could not get file hashes, doing full reindex", "error", err)
		existingHashes = make(map[string]string)
	}

	var changedFiles []fileEntry
	currentHashes := make(map[string]string)
	// changedDirs tracks which component directories are affected this run,
	// keyed canonically via componentDirKey. Drives selective LLM enrichment.
	changedDirs := make(map[string]bool)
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
		changedDirs[componentDirKey(relPath, req.Path)] = true
		changedFiles = append(changedFiles, f)
	}

	// 4. Delete stale nodes for changed/deleted files
	for relPath := range existingHashes {
		if _, exists := currentHashes[relPath]; !exists {
			// File was deleted — its component dir is affected too.
			changedDirs[componentDirKey(relPath, req.Path)] = true
			if err := idx.client.DeleteCodeByFile(ctx, relPath); err != nil {
				result.Errors = append(result.Errors, fmt.Errorf("delete stale %s: %w", relPath, err))
			}
		}
	}
	for _, f := range changedFiles {
		relPath, _ := filepath.Rel(req.Path, f.Path)
		relPath = filepath.ToSlash(relPath)
		if err := idx.client.DeleteCodeByFile(ctx, relPath); err != nil {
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

				er, err := extractors[lang].Extract(parseResult)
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

		vecs, embedErrs := embedAll(ctx, idx.embedder, texts, 0)
		failed := 0
		var firstErr error
		for i, eerr := range embedErrs {
			if eerr != nil {
				failed++
				if firstErr == nil {
					firstErr = eerr
				}
				continue
			}
			allSymbols[i].Embedding = vecs[i]
		}
		// Partial failure is recorded and logged but never discards the
		// successful majority — all-or-nothing cost us full runs' embeddings.
		if failed > 0 {
			result.Errors = append(result.Errors,
				fmt.Errorf("embed: %d/%d symbols failed (%w)", failed, len(texts), firstErr))
			idx.logger.Warn("partial embedding failure",
				"failed", failed, "total", len(texts), "error", firstErr)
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
				receiver:  node.Receiver,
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
			components[i].IndexedAt = now
			compNodes[i] = components[i]
		}

		compUIDs, err := idx.client.UpsertCodeNodeBatch(ctx, compNodes)
		if err != nil {
			result.Errors = append(result.Errors, fmt.Errorf("batch upsert components: %w", err))
		} else {
			result.NodesCreated += len(compUIDs)

			// Build PART_OF edges: symbol → component, matched via the
			// canonical directory key (relative slashed dir; absolute
			// slashed root for root-level files — matching DetectComponents).
			var partOfEdges []CodeEdge
			for ci, comp := range components {
				ckey := compKey(comp.FilePath)
				for _, ef := range extracted {
					if componentDirKey(ef.relPath, req.Path) != ckey {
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

	// 8b. Remove ghost components left behind by deletions. File deletion
	// cascades to symbols but never touches directory-keyed component nodes,
	// so components whose last file vanished linger childless forever.
	// Runs unconditionally (even when this run detected no components) so
	// parse-failure runs still clean up.
	if deleted, err := idx.client.DeleteOrphanComponents(ctx); err != nil {
		result.Errors = append(result.Errors, fmt.Errorf("delete orphan components: %w", err))
	} else if deleted > 0 {
		idx.logger.Info("removed orphaned components", "count", deleted)
	}

	// 9. LLM enrichment — generate human-readable names, roles, descriptions.
	// Only components whose directories saw changes this run are enriched
	// (selective: token cost scales with change size, not project size).
	// Symbol summaries come from the graph — the current full symbol list —
	// not the in-memory extracted slice, which only covers changed files.
	if idx.provider != nil && len(components) > 0 {
		var affected []CodeNode
		for i := range components {
			if changedDirs[compKey(components[i].FilePath)] {
				affected = append(affected, components[i])
			}
		}

		switch {
		case len(affected) == 0:
			idx.logger.Info("phase 9: no affected components, skipping enrichment")
		default:
			idx.logger.Info("phase 9: LLM enrichment starting",
				"components_total", len(components), "components_affected", len(affected))

			summaries, err := idx.client.GetComponentsSymbolSummaries(ctx)
			if err != nil {
				idx.logger.Warn("component enrichment skipped: could not read current symbol lists", "error", err)
			} else if enrichments, err := EnrichComponents(ctx, idx.provider, affected, summaries); err != nil {
				idx.logger.Warn("component enrichment failed, keeping path names", "error", err)
			} else {
				// Name dedup: LLMs happily give two directories the same
				// friendly name (observed: "HTTP API Server" ×2), which
				// breaks card identity and makes scope-by-name ambiguous.
				// First component keeps the generated name; later collisions
				// get a directory hint appended, then a numeric suffix.
				seen := make(map[string]bool, len(affected))
				for i := range affected {
					e, ok := enrichments[affected[i].FilePath]
					if !ok {
						continue // unenriched comps keep unique path names — no collision source
					}
					name := uniqueComponentName(seen, e.Name, filepath.Base(compKey(affected[i].FilePath)))
					e.Name = name

					// UpdateComponentMeta matches on file_path (stable natural
					// key) so renames can never hijack a sibling node that
					// received the same name earlier in this loop. Then
					// mirror ALL enrichment fields onto our copy — phase 10
					// re-batches these structs and ON MATCH SET overwrites
					// name/role/description with whatever is here.
					if err := idx.client.UpdateComponentMeta(ctx, affected[i].FilePath, name, e.Role, e.Description); err != nil {
						idx.logger.Warn("update component meta failed", "component", affected[i].Name, "error", err)
						continue
					}
					affected[i].Name = name
					affected[i].Role = e.Role
					affected[i].DocComment = e.Description
					affected[i].QualifiedName = "component:" + name
				}
				idx.logger.Info("phase 9: LLM enrichment done", "enriched", len(enrichments), "elapsed", time.Since(start))

				// 10. Embed newly enriched components so they surface in
				// semantic search. Only affected components are embedded.
				var embedded []CodeNode
				for i := range affected {
					if _, ok := enrichments[affected[i].FilePath]; ok {
						embedded = append(embedded, affected[i])
					}
				}
				if len(embedded) > 0 {
					idx.logger.Info("phase 10: embedding enriched components", "count", len(embedded))
					texts := make([]string, len(embedded))
					for i := range embedded {
						texts[i] = describeForEmbedding(&embedded[i])
					}
					vecs, embedErrs := embedAll(ctx, idx.embedder, texts, 0)
					ready := make([]CodeNode, 0, len(embedded))
					var firstErr error
					for i := range embedded {
						if embedErrs[i] != nil {
							if firstErr == nil {
								firstErr = embedErrs[i]
							}
							continue
						}
						embedded[i].Embedding = vecs[i]
						ready = append(ready, embedded[i])
					}
					if skipped := len(embedded) - len(ready); skipped > 0 {
						idx.logger.Warn("partial component embedding failure",
							"skipped", skipped, "error", firstErr)
					}
					if len(ready) > 0 {
						if _, err := idx.client.UpsertCodeNodeBatch(ctx, ready); err != nil {
							idx.logger.Warn("component embedding update failed", "error", err)
						} else {
							idx.logger.Info("phase 10: component embedding done",
								"embedded", len(ready), "elapsed", time.Since(start))
						}
					}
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

// uniqueComponentName returns `want`, or a deterministic collision-free
// variant: first fallback is "want (dirHint)", then "want (2)", "want (3)"…
// seen is mutated to claim the returned name.
func uniqueComponentName(seen map[string]bool, want, dirHint string) string {
	if !seen[want] {
		seen[want] = true
		return want
	}
	if dirHint != "" {
		if candidate := want + " (" + dirHint + ")"; !seen[candidate] {
			seen[candidate] = true
			return candidate
		}
	}
	for i := 2; ; i++ {
		candidate := fmt.Sprintf("%s (%d)", want, i)
		if !seen[candidate] {
			seen[candidate] = true
			return candidate
		}
	}
}

// componentDirKey maps a workspace-relative file path to the canonical key
// used for component FilePath matching: the slashed parent directory, or the
// absolute (slashed) request root for root-level files. This mirrors how
// DetectComponents assigns FilePath — relative dir normally, absolute root
// when symbols sit at the repository root.
func componentDirKey(relFilePath, reqPath string) string {
	dir := filepath.ToSlash(filepath.Dir(relFilePath))
	if dir == "." || dir == "" {
		return filepath.ToSlash(filepath.Clean(reqPath))
	}
	return dir
}

// compKey normalizes a ComponentNode.FilePath for comparison against keys
// produced by componentDirKey (DetectComponents stores either a relative
// slashed directory or the absolute request root).
func compKey(p string) string {
	return filepath.ToSlash(filepath.Clean(p))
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

		ext := filepath.Ext(base)
		plugin, ok := LookupByExtension(ext)
		if !ok {
			continue
		}

		if plugin.IsTestFileName(base) {
			continue
		}

		if len(ignoreSet) > 0 && pathContainsIgnored(absPath, req.Path, ignoreSet) {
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

		base := d.Name()

		ext := filepath.Ext(base)
		plugin, ok := LookupByExtension(ext)
		if !ok {
			return nil // unsupported language
		}

		if plugin.IsTestFileName(base) {
			return nil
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

// hashFile computes the SHA-256 of a file, streaming so arbitrarily large
// files never load fully into memory.
func hashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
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

// embedAll computes embeddings for every text, chunking client-side and
// processing chunks SEQUENTIALLY. TEI on CPU serves requests serially, so
// firing concurrent POSTs adds zero throughput — requests queue server-side
// and blow the HTTP client timeout while waiting (this exact failure wiped
// an entire run's embeddings). Each chunk is retried once; a finally-failed
// chunk degrades to "no embedding" for just its texts and is reported via
// the returned errs slice, never discarding successful chunks' work.
// Returns one vector OR one error per input index.
func embedAll(ctx context.Context, embedder Embedder, texts []string, batchSize int) ([][]float32, []error) {
	vecs := make([][]float32, len(texts))
	errs := make([]error, len(texts))
	if batchSize <= 0 {
		batchSize = 32
	}

	for start := 0; start < len(texts); start += batchSize {
		end := min(start+batchSize, len(texts))
		chunk := texts[start:end]

		var embs [][]float32
		var err error
		for attempt := 0; attempt < 2; attempt++ {
			if attempt > 0 {
				select {
				case <-time.After(750 * time.Millisecond):
				case <-ctx.Done():
				}
				if ctx.Err() != nil {
					break
				}
			}
			embs, err = embedder.Embed(ctx, chunk)
			if err == nil {
				break
			}
		}

		if err != nil || len(embs) != len(chunk) {
			wrapped := fmt.Errorf("embed texts %d-%d: %w", start, end-1, err)
			for i := start; i < end; i++ {
				errs[i] = wrapped
			}
			continue
		}
		copy(vecs[start:end], embs)
	}
	return vecs, errs
}

// resolveCallEdges resolves call sites to CALLS edges using name-based lookup.
// For each call, it finds the caller (by line containment) and callee (by name match).
// Deduplicates: one CALLS edge per unique caller→callee pair (keeps first line).
// resolveCallEdges resolves call sites to CALLS edges using name-based lookup.
// For each call, it finds the caller (by line containment) and callee (by name
// match). When a method name has multiple candidate definitions, an exact
// object→receiver hint picks the winner conservatively (see inline comment).
func resolveCallEdges(fileIndex map[string]*fileData, symbolsByName map[string][]storedSymbol) []CodeEdge {
	type edgeKey struct{ callerUID, calleeUID string }
	seen := make(map[edgeKey]bool)
	var edges []CodeEdge

	pickCallee := func(call CallSite) (storedSymbol, bool) {
		candidates := symbolsByName[call.CalleeName]
		if len(candidates) == 0 {
			return storedSymbol{}, false
		}

		// Partition: methods first (for obj.Method()), then functions.
		methods, fns := []storedSymbol{}, []storedSymbol{}
		for _, c := range candidates {
			if c.kind == "method" {
				methods = append(methods, c)
			} else if c.kind == "function" {
				fns = append(fns, c)
			}
		}
		pool := methods
		if !call.IsMethodCall && len(fns) > 0 {
			pool = fns
		}
		if len(pool) == 0 {
			pool = candidates
		}

		// Exact object→receiver-base match beats order-based luck.
		obj := strings.ToLower(strings.TrimSpace(call.Object))
		if call.IsMethodCall && obj != "" {
			for _, c := range pool {
				base := strings.ToLower(strings.TrimPrefix(strings.TrimPrefix(c.receiver, "*"), "&"))
				if base != "" && base == obj {
					return c, true
				}
			}
		}
		return pool[0], true
	}

	for _, fd := range fileIndex {
		for _, call := range fd.calls {
			callerUID := ""
			for _, sym := range fd.symbols {
				if (sym.kind == "function" || sym.kind == "method") &&
					sym.startLine <= call.Line && call.Line <= sym.endLine {
					callerUID = sym.uid
					break
				}
			}
			if callerUID == "" {
				continue // call outside any tracked function body
			}

			callee, ok := pickCallee(call)
			if !ok || callee.uid == callerUID || callee.uid == "" {
				continue
			}

			key := edgeKey{callerUID, callee.uid}
			if seen[key] {
				continue
			}
			seen[key] = true

			edges = append(edges, CodeEdge{
				SourceUID: callerUID,
				TargetUID: callee.uid,
				Type:      "CALLS",
				Line:      call.Line,
				Object:    strings.TrimSpace(call.Object),
			})
		}
	}
	return edges
}
