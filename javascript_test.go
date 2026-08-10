package argus

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const jsTestFile = `function handleLogin(req, res) {
    return null;
}

const processData = (data) => {
    return data;
};

class UserService {
    constructor(db) {
        this.db = db;
    }

    getUser(id) {
        return null;
    }

    deleteUser(id) {
        return true;
    }
}
`

func TestExtractor_JavaScript(t *testing.T) {
	parser, err := NewParser(LangJavaScript)
	require.NoError(t, err)
	defer parser.Close()

	result, err := parser.ParseBytes([]byte(jsTestFile))
	require.NoError(t, err)

	extractor, err := NewExtractor(LangJavaScript)
	require.NoError(t, err)

	er, err := extractor.Extract(result, "ws-js-test")
	require.NoError(t, err)

	fmt.Print("\n========== JAVASCRIPT EXTRACTOR OUTPUT ==========\n")
	fmt.Printf("Extracted %d symbols:\n\n", len(er.Symbols))
	for i, sym := range er.Symbols {
		fmt.Printf("[%d] Kind=%s  Name=%q  QName=%q\n", i, sym.Kind, sym.Name, sym.QualifiedName)
		fmt.Printf("     Lang=%s  Lines=%d:%d  Receiver=%q\n", sym.Language, sym.StartLine, sym.EndLine, sym.Receiver)
		fmt.Printf("     Signature=%q\n", sym.Signature)
		fmt.Println()
	}
	fmt.Print("==================================================\n\n")

	// All symbols should be JavaScript
	for _, sym := range er.Symbols {
		assert.Equal(t, "javascript", sym.Language, "all symbols should be language=javascript")
	}

	// handleLogin — function declaration
	fns := filterByKind(er.Symbols, "function")
	if assert.GreaterOrEqual(t, len(fns), 1, "expected at least 1 function") {
		var names []string
		for _, f := range fns {
			names = append(names, f.Name)
		}
		assert.Contains(t, names, "handleLogin")
	}

	// UserService — class (mapped to "class" kind)
	classes := filterByKind(er.Symbols, "class")
	if assert.NotEmpty(t, classes, "expected at least 1 class") {
		assert.Equal(t, "UserService", classes[0].Name)
	}

	// Methods on UserService
	methods := filterByKind(er.Symbols, "method")
	if len(methods) > 0 {
		for _, m := range methods {
			assert.Equal(t, "UserService", m.Receiver, "methods should have UserService as receiver")
		}
	}
}

func TestExtractor_JavaScriptEmptyFile(t *testing.T) {
	const src = ``

	parser, err := NewParser(LangJavaScript)
	require.NoError(t, err)
	defer parser.Close()

	result, err := parser.ParseBytes([]byte(src))
	require.NoError(t, err)

	extractor, err := NewExtractor(LangJavaScript)
	require.NoError(t, err)

	er, err := extractor.Extract(result, "ws-js-empty")
	require.NoError(t, err)

	assert.Empty(t, er.Symbols)
}

func TestExtractor_JavaScriptArrowFunctions(t *testing.T) {
	const src = `const add = (a, b) => {
    return a + b;
};

const multiply = (x, y) => x * y;
`
	parser, err := NewParser(LangJavaScript)
	require.NoError(t, err)
	defer parser.Close()

	result, err := parser.ParseBytes([]byte(src))
	require.NoError(t, err)

	extractor, err := NewExtractor(LangJavaScript)
	require.NoError(t, err)

	er, err := extractor.Extract(result, "ws-js-arrow")
	require.NoError(t, err)

	fmt.Print("\n========== JS ARROW FUNCTIONS OUTPUT ==========\n")
	for i, sym := range er.Symbols {
		fmt.Printf("[%d] %s %s  sig=%q\n", i, sym.Kind, sym.Name, sym.Signature)
	}
	fmt.Print("================================================\n\n")

	fns := filterByKind(er.Symbols, "function")
	if assert.GreaterOrEqual(t, len(fns), 1, "expected at least 1 arrow function") {
		var names []string
		for _, f := range fns {
			names = append(names, f.Name)
		}
		assert.Contains(t, names, "add")
	}
}
