package argus

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ── Test Data: What goes IN ─────────────────────────────────────────────

// simpleGoFile is a minimal Go file we will parse and extract.
const simpleGoFile = `package auth

// HandleLogin receives login requests and returns a JWT.
func HandleLogin(w http.ResponseWriter, r *http.Request) (string, error) {
	return "", nil
}

// User represents a user in the system.
type User struct {
	ID   int
	Name string
}

// userService provides user operations.
type userService struct{}

// GetUser retrieves a user by ID.
func (s *userService) GetUser(id int) (*User, error) {
	return nil, nil
}

// Authenticator defines authentication methods.
type Authenticator interface {
	Authenticate(token string) bool
}
`

// minimalQuery is the tree-sitter query used for extraction in tests.
// We embed it here so tests are self-contained (no file-system dependency).
const minimalQuery = `
(function_declaration
  name: (identifier) @name
  parameters: (parameter_list) @params
  result: (_)? @return
  body: (block) @body) @function

(method_declaration
  receiver: (parameter_list) @receiver
  name: (field_identifier) @name
  parameters: (parameter_list) @params
  result: (_)? @return
  body: (block) @body) @method

(type_declaration
  (type_spec
    name: (type_identifier) @name
    type: (struct_type) @body)) @struct

(type_declaration
  (type_spec
    name: (type_identifier) @name
    type: (interface_type) @body)) @interface
`

// ── Test: Extract from a single Go file ─────────────────────────────────

func TestExtractor_ExtractSimpleFile(t *testing.T) {
	// ── IN: Parse the Go source ──────────────────────────────────────
	parser, err := NewParser(LangGo)
	require.NoError(t, err)
	defer parser.Close()

	result, err := parser.ParseBytes([]byte(simpleGoFile))
	require.NoError(t, err)

	// ── IN: Create extractor with embedded query ─────────────────────
	extractor := NewExtractorFromBytes([]byte(minimalQuery))

	// ── RUN: Extract ────────────────────────────────────────────────
	er, err := extractor.Extract(result, "test-workspace-123")
	require.NoError(t, err)

	// ── OUT: Print what we extracted for human inspection ─────────────
	fmt.Print("\n========== EXTRACTOR OUTPUT ==========\n")
	fmt.Printf("Extracted %d symbols:\n\n", len(er.Symbols))

	for i, sym := range er.Symbols {
		fmt.Printf("[%d] Kind=%s  Name=%q  QName=%q\n", i, sym.Kind, sym.Name, sym.QualifiedName)
		fmt.Printf("     File=%s  Lines=%d:%d  Exported=%v\n", sym.FilePath, sym.StartLine, sym.EndLine, sym.IsExported)
		fmt.Printf("     Signature=%q\n", sym.Signature)
		fmt.Printf("     Receiver=%q  Doc=%q\n", sym.Receiver, sym.DocComment)
		fmt.Println()
	}

	fmt.Print("======================================\n\n")

	// ── OUT: Assertions ─────────────────────────────────────────────
	require.Len(t, er.Symbols, 5, "expected 5 symbols: 1 function, 2 structs, 1 method, 1 interface")

	// 1. HandleLogin — exported function
	login := findSymbol(t, er.Symbols, "function", "HandleLogin")
	assert.Equal(t, "HandleLogin", login.QualifiedName)
	assert.True(t, login.IsExported)
	assert.Contains(t, login.Signature, "func HandleLogin(")
	assert.Contains(t, login.DocComment, "receives login requests")
	assert.Greater(t, login.StartLine, 0)

	// 2. User — exported struct
	user := findSymbol(t, er.Symbols, "struct", "User")
	assert.True(t, user.IsExported)
	assert.Contains(t, user.DocComment, "represents a user")

	// 3. userService — unexported struct
	svc := findSymbol(t, er.Symbols, "struct", "userService")
	assert.False(t, svc.IsExported)

	// 4. GetUser — method on *userService
	getUser := findSymbol(t, er.Symbols, "method", "GetUser")
	assert.Equal(t, "*userService.GetUser", getUser.QualifiedName)
	assert.Equal(t, "*userService", getUser.Receiver)
	assert.True(t, getUser.IsExported)
	assert.Contains(t, getUser.DocComment, "retrieves a user")

	// 5. Authenticator — exported interface
	auth := findSymbol(t, er.Symbols, "interface", "Authenticator")
	assert.True(t, auth.IsExported)
	assert.Contains(t, auth.DocComment, "defines authentication")
}

// TestExtractor_EmptyFile verifies graceful handling of empty Go files.
func TestExtractor_EmptyFile(t *testing.T) {
	const emptyFile = `package main
`

	parser, err := NewParser(LangGo)
	require.NoError(t, err)
	defer parser.Close()

	result, err := parser.ParseBytes([]byte(emptyFile))
	require.NoError(t, err)

	extractor := NewExtractorFromBytes([]byte(minimalQuery))
	er, err := extractor.Extract(result, "ws-empty")
	require.NoError(t, err)

	fmt.Print("\n========== EMPTY FILE OUTPUT ==========\n")
	fmt.Printf("Symbols extracted: %d\n", len(er.Symbols))
	fmt.Print("========================================\n\n")

	assert.Empty(t, er.Symbols)
}

// TestExtractor_ComplexSignature verifies parameter and return extraction.
func TestExtractor_ComplexSignature(t *testing.T) {
	const src = `package api

func Process(data []byte, opts map[string]any) (result string, err error) {
	return "", nil
}
`
	parser, err := NewParser(LangGo)
	require.NoError(t, err)
	defer parser.Close()

	result, err := parser.ParseBytes([]byte(src))
	require.NoError(t, err)

	extractor := NewExtractorFromBytes([]byte(minimalQuery))
	er, err := extractor.Extract(result, "ws-sig")
	require.NoError(t, err)

	require.Len(t, er.Symbols, 1)

	fmt.Print("\n========== SIGNATURE OUTPUT ==========\n")
	fmt.Printf("Signature: %q\n", er.Symbols[0].Signature)
	fmt.Print("=======================================\n\n")

	assert.Contains(t, er.Symbols[0].Signature, "data []byte")
	assert.Contains(t, er.Symbols[0].Signature, "opts map[string]any")
	assert.Contains(t, er.Symbols[0].Signature, "(result string, err error)")
}

// TestExtractor_MultipleMethods verifies a struct with multiple methods.
func TestExtractor_MultipleMethods(t *testing.T) {
	const src = `package store

type DB struct{}

func (d *DB) Query(q string) error { return nil }
func (d *DB) Close() error         { return nil }
func (d DB) String() string        { return "" }
`
	parser, err := NewParser(LangGo)
	require.NoError(t, err)
	defer parser.Close()

	result, err := parser.ParseBytes([]byte(src))
	require.NoError(t, err)

	extractor := NewExtractorFromBytes([]byte(minimalQuery))
	er, err := extractor.Extract(result, "ws-methods")
	require.NoError(t, err)

	fmt.Print("\n========== MULTIPLE METHODS OUTPUT ==========\n")
	for i, sym := range er.Symbols {
		fmt.Printf("[%d] %s %s  receiver=%q\n", i, sym.Kind, sym.Name, sym.Receiver)
	}
	fmt.Print("=============================================\n\n")

	require.Len(t, er.Symbols, 4) // 1 struct + 3 methods

	methods := filterByKind(er.Symbols, "method")
	require.Len(t, methods, 3)

	receivers := []string{}
	for _, m := range methods {
		receivers = append(receivers, m.Receiver)
	}
	assert.Contains(t, receivers, "*DB")
	assert.Contains(t, receivers, "DB")
}

// ── Helpers ─────────────────────────────────────────────────────────────

func findSymbol(t *testing.T, symbols []CodeNode, kind, name string) CodeNode {
	t.Helper()
	for _, s := range symbols {
		if s.Kind == kind && s.Name == name {
			return s
		}
	}
	t.Fatalf("symbol not found: kind=%s name=%s", kind, name)
	return CodeNode{}
}

func filterByKind(symbols []CodeNode, kind string) []CodeNode {
	var out []CodeNode
	for _, s := range symbols {
		if s.Kind == kind {
			out = append(out, s)
		}
	}
	return out
}
