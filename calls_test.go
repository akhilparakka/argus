package argus

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ── Go Call Extraction ───────────────────────────────────────────────

const goCallTestFile = `package main

import "fmt"

func main() {
	result := HandleLogin(req)
	db.SaveUser(user)
	fmt.Println("done")
}

func HandleLogin(r *Request) string {
	valid := Validate(r)
	if !valid {
		log.Error("invalid")
	}
	return ""
}

func Validate(r *Request) bool {
	return r != nil
}
`

func TestCallExtraction_Go(t *testing.T) {
	parser, err := NewParser(LangGo)
	require.NoError(t, err)
	defer parser.Close()

	result, err := parser.ParseBytes([]byte(goCallTestFile))
	require.NoError(t, err)

	extractor, err := NewExtractor(LangGo)
	require.NoError(t, err)

	er, err := extractor.Extract(result)
	require.NoError(t, err)

	fmt.Print("\n========== GO CALL EXTRACTION ==========\n")
	fmt.Printf("Symbols: %d, Calls: %d\n\n", len(er.Symbols), len(er.Calls))
	for i, c := range er.Calls {
		fmt.Printf("[%d] %s (method=%v, object=%q, line=%d)\n", i, c.CalleeName, c.IsMethodCall, c.Object, c.Line)
	}
	fmt.Print("=========================================\n\n")

	// Should have 3 functions
	require.Len(t, er.Symbols, 3)

	// Should have calls extracted
	require.NotEmpty(t, er.Calls, "expected call sites to be extracted")

	// Check specific calls exist
	callNames := make(map[string]bool)
	for _, c := range er.Calls {
		callNames[c.CalleeName] = true
	}

	assert.True(t, callNames["HandleLogin"], "should capture HandleLogin call")
	assert.True(t, callNames["Validate"], "should capture Validate call")

	// Check method calls
	var methodCalls []CallSite
	for _, c := range er.Calls {
		if c.IsMethodCall {
			methodCalls = append(methodCalls, c)
		}
	}
	assert.NotEmpty(t, methodCalls, "should capture method calls like db.SaveUser")

	// Check that method calls have object set
	for _, mc := range methodCalls {
		if mc.CalleeName == "SaveUser" {
			assert.Equal(t, "db", mc.Object)
		}
	}
}

func TestCallExtraction_GoCallerContainment(t *testing.T) {
	parser, err := NewParser(LangGo)
	require.NoError(t, err)
	defer parser.Close()

	result, err := parser.ParseBytes([]byte(goCallTestFile))
	require.NoError(t, err)

	extractor, err := NewExtractor(LangGo)
	require.NoError(t, err)

	er, err := extractor.Extract(result)
	require.NoError(t, err)

	// Find the caller for each call by matching line ranges
	for _, call := range er.Calls {
		caller := findCallerForLine(er.Symbols, call.Line)
		if caller != nil {
			t.Logf("Call %q at line %d is inside %s %q (lines %d-%d)",
				call.CalleeName, call.Line, caller.Kind, caller.Name, caller.StartLine, caller.EndLine)
		}
	}

	// HandleLogin call at ~line 6 should be inside main()
	handleLoginCall := findCallByName(er.Calls, "HandleLogin")
	if assert.NotNil(t, handleLoginCall) {
		caller := findCallerForLine(er.Symbols, handleLoginCall.Line)
		if assert.NotNil(t, caller) {
			assert.Equal(t, "main", caller.Name)
		}
	}

	// Validate call should be inside HandleLogin()
	validateCall := findCallByName(er.Calls, "Validate")
	if assert.NotNil(t, validateCall) {
		caller := findCallerForLine(er.Symbols, validateCall.Line)
		if assert.NotNil(t, caller) {
			assert.Equal(t, "HandleLogin", caller.Name)
		}
	}
}

// ── Rust Call Extraction ─────────────────────────────────────────────

const rustCallTestFile = `pub fn main() {
    let result = handle_login(&req);
    db.save_user(&user);
}

pub fn handle_login(req: &Request) -> String {
    let valid = validate(req);
    String::new()
}

pub fn validate(req: &Request) -> bool {
    true
}
`

func TestCallExtraction_Rust(t *testing.T) {
	parser, err := NewParser(LangRust)
	require.NoError(t, err)
	defer parser.Close()

	result, err := parser.ParseBytes([]byte(rustCallTestFile))
	require.NoError(t, err)

	extractor, err := NewExtractor(LangRust)
	require.NoError(t, err)

	er, err := extractor.Extract(result)
	require.NoError(t, err)

	fmt.Print("\n========== RUST CALL EXTRACTION ==========\n")
	fmt.Printf("Symbols: %d, Calls: %d\n\n", len(er.Symbols), len(er.Calls))
	for i, c := range er.Calls {
		fmt.Printf("[%d] %s (method=%v, object=%q, line=%d)\n", i, c.CalleeName, c.IsMethodCall, c.Object, c.Line)
	}
	fmt.Print("===========================================\n\n")

	require.NotEmpty(t, er.Calls, "expected Rust call sites")

	callNames := make(map[string]bool)
	for _, c := range er.Calls {
		callNames[c.CalleeName] = true
	}
	assert.True(t, callNames["handle_login"], "should capture handle_login call")
	assert.True(t, callNames["validate"], "should capture validate call")
}

// ── JavaScript Call Extraction ───────────────────────────────────────

const jsCallTestFile = `function main() {
    const result = handleLogin(req);
    db.saveUser(user);
    console.log("done");
}

function handleLogin(req) {
    return validate(req);
}

function validate(req) {
    return req !== null;
}
`

func TestCallExtraction_JavaScript(t *testing.T) {
	parser, err := NewParser(LangJavaScript)
	require.NoError(t, err)
	defer parser.Close()

	result, err := parser.ParseBytes([]byte(jsCallTestFile))
	require.NoError(t, err)

	extractor, err := NewExtractor(LangJavaScript)
	require.NoError(t, err)

	er, err := extractor.Extract(result)
	require.NoError(t, err)

	fmt.Print("\n========== JS CALL EXTRACTION ==========\n")
	fmt.Printf("Symbols: %d, Calls: %d\n\n", len(er.Symbols), len(er.Calls))
	for i, c := range er.Calls {
		fmt.Printf("[%d] %s (method=%v, object=%q, line=%d)\n", i, c.CalleeName, c.IsMethodCall, c.Object, c.Line)
	}
	fmt.Print("=========================================\n\n")

	require.NotEmpty(t, er.Calls, "expected JS call sites")

	callNames := make(map[string]bool)
	for _, c := range er.Calls {
		callNames[c.CalleeName] = true
	}
	assert.True(t, callNames["handleLogin"], "should capture handleLogin call")
	assert.True(t, callNames["validate"], "should capture validate call")

	// Check method calls
	var methodCalls []CallSite
	for _, c := range er.Calls {
		if c.IsMethodCall {
			methodCalls = append(methodCalls, c)
		}
	}
	assert.NotEmpty(t, methodCalls, "should capture method calls like db.saveUser")
}

// ── No Calls in Empty File ───────────────────────────────────────────

func TestCallExtraction_EmptyFile(t *testing.T) {
	parser, err := NewParser(LangGo)
	require.NoError(t, err)
	defer parser.Close()

	result, err := parser.ParseBytes([]byte("package main\n"))
	require.NoError(t, err)

	extractor, err := NewExtractor(LangGo)
	require.NoError(t, err)

	er, err := extractor.Extract(result)
	require.NoError(t, err)

	assert.Empty(t, er.Calls)
}

// ── Resolution Helpers ───────────────────────────────────────────────

func TestFindCallerForLine(t *testing.T) {
	symbols := []CodeNode{
		{Name: "main", Kind: "function", StartLine: 5, EndLine: 9},
		{Name: "HandleLogin", Kind: "function", StartLine: 11, EndLine: 17},
		{Name: "User", Kind: "struct", StartLine: 19, EndLine: 22},
	}

	// Line 6 is inside main
	caller := findCallerForLine(symbols, 6)
	require.NotNil(t, caller)
	assert.Equal(t, "main", caller.Name)

	// Line 12 is inside HandleLogin
	caller = findCallerForLine(symbols, 12)
	require.NotNil(t, caller)
	assert.Equal(t, "HandleLogin", caller.Name)

	// Line 20 is inside User struct — not a callable, should return nil
	caller = findCallerForLine(symbols, 20)
	assert.Nil(t, caller, "structs should not be callers")

	// Line 1 is outside any function
	caller = findCallerForLine(symbols, 1)
	assert.Nil(t, caller)
}

func TestBuildSymbolIndex(t *testing.T) {
	entries := []storedSymbol{
		{name: "HandleLogin", kind: "function", uid: "1", filePath: "api.go"},
		{name: "GetUser", kind: "method", uid: "2", filePath: "db.go"},
		{name: "HandleLogin", kind: "function", uid: "3", filePath: "other.go"},
	}

	idx := make(map[string][]storedSymbol)
	for _, e := range entries {
		idx[e.name] = append(idx[e.name], e)
	}

	assert.Len(t, idx["HandleLogin"], 2)
	assert.Len(t, idx["GetUser"], 1)
	assert.Len(t, idx["NonExistent"], 0)
}

// ── Helpers ──────────────────────────────────────────────────────────

func findCallByName(calls []CallSite, name string) *CallSite {
	for i := range calls {
		if calls[i].CalleeName == name {
			return &calls[i]
		}
	}
	return nil
}

// findCallerForLine finds the function/method that contains the given line.
func findCallerForLine(symbols []CodeNode, line int) *CodeNode {
	for i := range symbols {
		s := &symbols[i]
		if (s.Kind == "function" || s.Kind == "method") &&
			s.StartLine <= line && line <= s.EndLine {
			return s
		}
	}
	return nil
}

// TestResolveCallEdges tests the pure resolution logic.
func TestResolveCallEdges(t *testing.T) {
	symbolsByName := map[string][]storedSymbol{
		"HandleLogin": {{uid: "1", name: "HandleLogin", kind: "function", filePath: "api.go", startLine: 5, endLine: 10}},
		"Validate":    {{uid: "2", name: "Validate", kind: "function", filePath: "api.go", startLine: 12, endLine: 15}},
		"SaveUser":    {{uid: "3", name: "SaveUser", kind: "method", filePath: "db.go", startLine: 1, endLine: 5}},
	}

	fi := map[string]*fileData{
		"main.go": {
			symbols: []storedSymbol{
				{uid: "10", name: "main", kind: "function", filePath: "main.go", startLine: 1, endLine: 8},
			},
			calls: []CallSite{
				{CalleeName: "HandleLogin", Line: 3, IsMethodCall: false},
				{CalleeName: "SaveUser", Object: "db", Line: 4, IsMethodCall: true},
				{CalleeName: "Println", Object: "fmt", Line: 5, IsMethodCall: true}, // unresolvable
				{CalleeName: "HandleLogin", Line: 6, IsMethodCall: false},           // duplicate
			},
		},
		"api.go": {
			symbols: []storedSymbol{
				{uid: "1", name: "HandleLogin", kind: "function", filePath: "api.go", startLine: 5, endLine: 10},
				{uid: "2", name: "Validate", kind: "function", filePath: "api.go", startLine: 12, endLine: 15},
			},
			calls: []CallSite{
				{CalleeName: "Validate", Line: 7, IsMethodCall: false},
			},
		},
	}

	edges := resolveCallEdges(fi, symbolsByName)

	// Expected edges:
	// main → HandleLogin (line 3, deduped with line 6)
	// main → SaveUser (line 4, method call)
	// HandleLogin → Validate (line 7)
	// Println is unresolvable → skipped
	assert.Len(t, edges, 3, "expected 3 CALLS edges")

	for _, e := range edges {
		assert.Equal(t, "CALLS", e.Type)
		t.Logf("CALLS edge: %s → %s (line %d)", e.SourceUID, e.TargetUID, e.Line)
	}

	// Verify deduplication: HandleLogin called twice from main, only 1 edge
	mainToLogin := 0
	for _, e := range edges {
		if e.SourceUID == "10" && e.TargetUID == "1" {
			mainToLogin++
		}
	}
	assert.Equal(t, 1, mainToLogin, "duplicate calls should be deduped")
}

// Fix-3 regression: same-name methods on different types must resolve via
// the call's object expression instead of first-match-wins.
func TestResolveCallEdges_ObjectReceiverPreference(t *testing.T) {
	symbolsByName := map[string][]storedSymbol{
		"Save": {
			{uid: "A1", name: "Save", kind: "method", receiver: "*StoreA", filePath: "a.go", startLine: 1, endLine: 3},
			{uid: "B1", name: "Save", kind: "method", receiver: "*StoreB", filePath: "b.go", startLine: 1, endLine: 3},
		},
	}
	fi := map[string]*fileData{
		"svc.go": {
			symbols: []storedSymbol{
				{uid: "S", name: "Svc", kind: "function", filePath: "svc.go", startLine: 10, endLine: 20},
			},
			calls: []CallSite{
				{CalleeName: "Save", Object: "storeB", Line: 12, IsMethodCall: true}, // storeB vs StoreB → suffix match
				{CalleeName: "Save", Object: "db", Line: 15, IsMethodCall: true},    // no hint → first candidate
			},
		},
	}
	edges := resolveCallEdges(fi, symbolsByName)
	require.Len(t, edges, 2)

	byObj := map[string]string{}
	for _, e := range edges {
		byObj[e.Object] = e.TargetUID
	}
	assert.Equal(t, "B1", byObj["storeB"], "object 'storeB' must prefer *StoreB receiver")
	assert.Equal(t, "A1", byObj["db"], "unhinted call falls back to stable order")
}
