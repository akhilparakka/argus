package argus

import (
	"embed"
	"fmt"
	"strings"

	sitter "github.com/smacker/go-tree-sitter"
)

//go:embed queries/*.scm
var queryFS embed.FS

// Extractor runs tree-sitter queries against parsed AST to produce CodeNodes and CodeEdges.
type Extractor struct {
	queryBytes []byte
	lang       Language
}

// NewExtractor creates an extractor for a given language.
func NewExtractor(lang Language) (*Extractor, error) {
	queryPath := fmt.Sprintf("queries/%s.scm", lang)
	b, err := queryFS.ReadFile(queryPath)
	if err != nil {
		return nil, fmt.Errorf("read query file %s: %w", queryPath, err)
	}
	return &Extractor{queryBytes: b, lang: lang}, nil
}

// NewExtractorFromBytes creates an extractor from raw query bytes (useful for tests).
func NewExtractorFromBytes(query []byte) *Extractor {
	return &Extractor{queryBytes: query, lang: LangGo}
}

// NewExtractorFromBytesWithLang creates an extractor from raw query bytes for a specific language.
func NewExtractorFromBytesWithLang(query []byte, lang Language) *Extractor {
	return &Extractor{queryBytes: query, lang: lang}
}

// CallSite represents a function or method call found in source code.
type CallSite struct {
	CalleeName   string // function/method name being called: "HandleLogin", "GetUser"
	Object       string // receiver/object for method calls: "db", "s", "" for bare calls
	Line         int    // line where the call happens (1-based)
	IsMethodCall bool   // true = obj.Method(), false = Function()
}

// ExtractResult holds everything extracted from a single file.
type ExtractResult struct {
	FileNode CodeNode   // kind: "file"
	Symbols  []CodeNode // functions, methods, structs, interfaces
	Edges    []CodeEdge // DEFINES edges (file → symbol)
	Calls    []CallSite // function/method call sites
}

// Extract runs the query against the parsed tree and builds nodes + edges.
func (e *Extractor) Extract(result *ParseResult, workspaceID string) (*ExtractResult, error) {
	query, err := sitter.NewQuery(e.queryBytes, result.TsLang)
	if err != nil {
		return nil, fmt.Errorf("new query: %w", err)
	}
	defer query.Close()

	cursor := sitter.NewQueryCursor()
	defer cursor.Close()
	cursor.Exec(query, result.Tree.RootNode())

	lang := string(e.lang)

	er := &ExtractResult{}

	// Track method line ranges to deduplicate against standalone function matches.
	// In Rust, impl block methods match both the method and function patterns.
	type lineKey struct{ start, end int }
	methodLines := make(map[lineKey]bool)

	// First pass: collect all symbol and call captures
	var pending []CodeNode
	for {
		match, ok := cursor.NextMatch()
		if !ok {
			break
		}

		// Apply predicate filtering
		match = cursor.FilterPredicates(match, result.Src)
		if match == nil {
			continue
		}

		// Build captures map once for both symbol and call extraction
		captures := make(map[string]*sitter.Node)
		for _, c := range match.Captures {
			name := query.CaptureNameForId(c.Index)
			captures[name] = c.Node
		}

		// Try call extraction FIRST — call patterns share capture names
		// with method declarations (@method), so we must check for calls
		// before symbols to avoid misinterpreting call sites as declarations.
		call := capturedToCall(captures, result.Src)
		if call != nil {
			er.Calls = append(er.Calls, *call)
			continue
		}

		// Try symbol extraction
		node := e.capturedToNode(captures, result.Src, workspaceID, "", lang)
		if node != nil {
			if node.Kind == "method" {
				methodLines[lineKey{node.StartLine, node.EndLine}] = true
			}
			pending = append(pending, *node)
		}
	}

	// Second pass: skip functions that overlap with methods (Rust impl dedup)
	for _, n := range pending {
		if n.Kind == "function" && methodLines[lineKey{n.StartLine, n.EndLine}] {
			continue
		}
		er.Symbols = append(er.Symbols, n)
	}

	return er, nil
}

// capturedToNode converts a captures map into a CodeNode if it matches a symbol pattern.
func (e *Extractor) capturedToNode(captures map[string]*sitter.Node, src []byte, workspaceID, filePath, lang string) *CodeNode {
	switch {
	case captures["function"] != nil:
		return extractFunction(captures, src, workspaceID, filePath, lang)
	case captures["method"] != nil:
		return extractMethod(captures, src, workspaceID, filePath, lang)
	case captures["struct"] != nil:
		return extractStruct(captures, src, workspaceID, filePath, lang)
	case captures["interface"] != nil:
		return extractInterface(captures, src, workspaceID, filePath, lang)
	}
	return nil
}

// capturedToCall converts a captures map into a CallSite if it matches a call pattern.
func capturedToCall(captures map[string]*sitter.Node, src []byte) *CallSite {
	switch {
	case captures["call"] != nil:
		calleeNode := captures["callee"]
		callNode := captures["call"]
		if calleeNode == nil || callNode == nil {
			return nil
		}
		return &CallSite{
			CalleeName:   calleeNode.Content(src),
			Line:         int(callNode.StartPoint().Row) + 1,
			IsMethodCall: false,
		}
	case captures["method_call"] != nil:
		methodNode := captures["method"]
		callNode := captures["method_call"]
		objectNode := captures["object"]
		if methodNode == nil || callNode == nil {
			return nil
		}
		return &CallSite{
			CalleeName:   methodNode.Content(src),
			Object:       safeContent(objectNode, src),
			Line:         int(callNode.StartPoint().Row) + 1,
			IsMethodCall: true,
		}
	}
	return nil
}

func extractFunction(captures map[string]*sitter.Node, src []byte, workspaceID, filePath, lang string) *CodeNode {
	nameNode := captures["name"]
	funcNode := captures["function"]
	paramsNode := captures["params"]
	returnNode := captures["return"]

	name := safeContent(nameNode, src)
	sig := buildSignature(name, paramsNode, returnNode, src, lang)

	return &CodeNode{
		Name:          name,
		QualifiedName: name, // simple for now; indexer will qualify later
		Kind:          "function",
		FilePath:      filePath,
		StartLine:     int(funcNode.StartPoint().Row) + 1, // tree-sitter is 0-based
		EndLine:       int(funcNode.EndPoint().Row) + 1,
		Signature:     sig,
		Language:      lang,
		IsExported:    isExportedForLang(name, lang),
		WorkspaceID:   workspaceID,
		DocComment:    extractDocComment(funcNode, src),
	}
}

func extractMethod(captures map[string]*sitter.Node, src []byte, workspaceID, filePath, lang string) *CodeNode {
	nameNode := captures["name"]
	methodNode := captures["method"]
	paramsNode := captures["params"]
	returnNode := captures["return"]
	recvNode := captures["receiver"]

	name := safeContent(nameNode, src)
	receiver := extractReceiverType(safeContent(recvNode, src), lang)
	sig := buildSignature(name, paramsNode, returnNode, src, lang)

	qualifiedName := fmt.Sprintf("%s.%s", receiver, name)
	if lang == "rust" {
		qualifiedName = fmt.Sprintf("%s::%s", receiver, name)
	}

	return &CodeNode{
		Name:          name,
		QualifiedName: qualifiedName,
		Kind:          "method",
		FilePath:      filePath,
		StartLine:     int(methodNode.StartPoint().Row) + 1,
		EndLine:       int(methodNode.EndPoint().Row) + 1,
		Signature:     sig,
		Receiver:      receiver,
		Language:      lang,
		IsExported:    isExportedForLang(name, lang),
		WorkspaceID:   workspaceID,
		DocComment:    extractDocComment(methodNode, src),
	}
}

// extractReceiverType strips the variable name from a receiver string.
// Go:   "(s *userService)" → "*userService"
// Rust: "User" (already just the type from impl block)
// JS:   "UserService" (class name)
func extractReceiverType(raw string, lang string) string {
	raw = strings.TrimSpace(raw)

	switch lang {
	case "go":
		raw = strings.TrimPrefix(raw, "(")
		raw = strings.TrimSuffix(raw, ")")
		raw = strings.TrimSpace(raw)
		parts := strings.Fields(raw)
		if len(parts) >= 2 {
			return strings.Join(parts[1:], " ")
		}
		return raw
	default:
		// Rust/JS: receiver is already the type name
		return raw
	}
}

func extractStruct(captures map[string]*sitter.Node, src []byte, workspaceID, filePath, lang string) *CodeNode {
	nameNode := captures["name"]
	structNode := captures["struct"]

	name := safeContent(nameNode, src)

	kind := "struct"
	if lang == "javascript" {
		kind = "class"
	}

	return &CodeNode{
		Name:          name,
		QualifiedName: name,
		Kind:          kind,
		FilePath:      filePath,
		StartLine:     int(structNode.StartPoint().Row) + 1,
		EndLine:       int(structNode.EndPoint().Row) + 1,
		Language:      lang,
		IsExported:    isExportedForLang(name, lang),
		WorkspaceID:   workspaceID,
		DocComment:    extractDocComment(structNode, src),
	}
}

func extractInterface(captures map[string]*sitter.Node, src []byte, workspaceID, filePath, lang string) *CodeNode {
	nameNode := captures["name"]
	ifaceNode := captures["interface"]

	name := safeContent(nameNode, src)

	kind := "interface"
	if lang == "rust" {
		kind = "trait"
	}

	return &CodeNode{
		Name:          name,
		QualifiedName: name,
		Kind:          kind,
		FilePath:      filePath,
		StartLine:     int(ifaceNode.StartPoint().Row) + 1,
		EndLine:       int(ifaceNode.EndPoint().Row) + 1,
		Language:      lang,
		IsExported:    isExportedForLang(name, lang),
		WorkspaceID:   workspaceID,
		DocComment:    extractDocComment(ifaceNode, src),
	}
}

// safeContent returns node content or empty string if nil.
func safeContent(node *sitter.Node, src []byte) string {
	if node == nil {
		return ""
	}
	return node.Content(src)
}

func buildSignature(name string, paramsNode, returnNode *sitter.Node, src []byte, lang string) string {
	var b strings.Builder

	switch lang {
	case "go":
		b.WriteString("func ")
	case "rust":
		b.WriteString("fn ")
	case "javascript":
		b.WriteString("function ")
	case "python":
		b.WriteString("def ")
	default:
		b.WriteString("func ")
	}

	b.WriteString(name)
	if paramsNode != nil {
		b.WriteString(paramsNode.Content(src))
	} else {
		b.WriteString("()")
	}
	if returnNode != nil {
		if lang == "rust" {
			b.WriteString(" -> ")
		} else if lang == "python" {
			b.WriteString(" -> ")
		} else {
			b.WriteString(" ")
		}
		b.WriteString(returnNode.Content(src))
	}
	return b.String()
}

// isExportedForLang determines if a symbol is exported based on language conventions.
// Returns false when export status cannot be determined from the AST capture.
func isExportedForLang(name string, lang string) bool {
	if len(name) == 0 {
		return false
	}
	switch lang {
	case "go":
		c := name[0]
		return c >= 'A' && c <= 'Z'
	case "rust":
		// Rust uses `pub` keyword which is not captured by our tree-sitter
		// query. We cannot determine export status from the declaration name alone.
		return false
	case "javascript":
		// JS exports are via `export` keyword at the module level, not
		// attached to individual declarations. We cannot determine it here.
		return false
	case "python":
		// Python exports are module-level (via __all__ or imports), not
		// declaration-level. We cannot determine it from the name alone.
		return false
	default:
		c := name[0]
		return c >= 'A' && c <= 'Z'
	}
}

// extractDocComment looks for comments immediately before the node.
func extractDocComment(node *sitter.Node, src []byte) string {
	if node == nil {
		return ""
	}
	// Walk up to find preceding comment nodes
	// Tree-sitter doesn't group comments with declarations,
	// so we look at siblings before this node in the parent
	parent := node.Parent()
	if parent == nil {
		return ""
	}

	var comments []string
	for i := 0; i < int(parent.ChildCount()); i++ {
		child := parent.Child(i)
		if child == nil {
			continue
		}
		// If we hit our target node, stop collecting
		if child.Equal(node) {
			break
		}
		// Collect consecutive comment nodes
		childType := child.Type()
		if childType == "comment" || childType == "line_comment" {
			text := child.Content(src)
			text = strings.TrimPrefix(text, "// ")
			text = strings.TrimPrefix(text, "/// ")
			text = strings.TrimPrefix(text, "//! ")
			comments = append(comments, text)
		} else if len(comments) > 0 {
			// Non-comment between comments and node — reset
			comments = nil
		}
	}

	if len(comments) == 0 {
		return ""
	}
	return strings.Join(comments, " ")
}
