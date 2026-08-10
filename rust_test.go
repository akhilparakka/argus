package argus

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const rustTestFile = `pub fn handle_login(req: &Request) -> Result<Token, Error> {
    todo!()
}

pub struct User {
    id: i64,
    name: String,
}

impl User {
    pub fn new(name: String) -> Self {
        User { id: 0, name }
    }

    fn validate(&self) -> bool {
        true
    }
}

pub trait Authenticator {
    fn authenticate(&self, token: &str) -> bool;
}
`

func TestExtractor_Rust(t *testing.T) {
	parser, err := NewParser(LangRust)
	require.NoError(t, err)
	defer parser.Close()

	result, err := parser.ParseBytes([]byte(rustTestFile))
	require.NoError(t, err)

	extractor, err := NewExtractor(LangRust)
	require.NoError(t, err)

	er, err := extractor.Extract(result, "ws-rust-test")
	require.NoError(t, err)

	fmt.Print("\n========== RUST EXTRACTOR OUTPUT ==========\n")
	fmt.Printf("Extracted %d symbols:\n\n", len(er.Symbols))
	for i, sym := range er.Symbols {
		fmt.Printf("[%d] Kind=%s  Name=%q  QName=%q\n", i, sym.Kind, sym.Name, sym.QualifiedName)
		fmt.Printf("     Lang=%s  Lines=%d:%d  Receiver=%q\n", sym.Language, sym.StartLine, sym.EndLine, sym.Receiver)
		fmt.Printf("     Signature=%q\n", sym.Signature)
		fmt.Println()
	}
	fmt.Print("============================================\n\n")

	// Expect: 1 function, 1 struct, 2 methods, 1 trait
	require.GreaterOrEqual(t, len(er.Symbols), 3, "expected at least function + struct + trait")

	// All symbols should be Rust
	for _, sym := range er.Symbols {
		assert.Equal(t, "rust", sym.Language, "all symbols should be language=rust")
	}

	// handle_login — function
	fns := filterByKind(er.Symbols, "function")
	if assert.NotEmpty(t, fns, "expected at least 1 function") {
		login := fns[0]
		assert.Equal(t, "handle_login", login.Name)
		assert.Contains(t, login.Signature, "fn handle_login")
	}

	// User — struct
	structs := filterByKind(er.Symbols, "struct")
	if assert.NotEmpty(t, structs, "expected at least 1 struct") {
		assert.Equal(t, "User", structs[0].Name)
	}

	// Methods on User
	methods := filterByKind(er.Symbols, "method")
	if len(methods) > 0 {
		for _, m := range methods {
			assert.Equal(t, "User", m.Receiver, "methods should have User as receiver")
			assert.Contains(t, m.QualifiedName, "User::")
		}
	}

	// Authenticator — trait
	traits := filterByKind(er.Symbols, "trait")
	if assert.NotEmpty(t, traits, "expected at least 1 trait") {
		assert.Equal(t, "Authenticator", traits[0].Name)
	}
}

func TestExtractor_RustEmptyFile(t *testing.T) {
	const src = ``

	parser, err := NewParser(LangRust)
	require.NoError(t, err)
	defer parser.Close()

	result, err := parser.ParseBytes([]byte(src))
	require.NoError(t, err)

	extractor, err := NewExtractor(LangRust)
	require.NoError(t, err)

	er, err := extractor.Extract(result, "ws-rust-empty")
	require.NoError(t, err)

	assert.Empty(t, er.Symbols)
}

func TestExtractor_RustMultipleImpls(t *testing.T) {
	const src = `pub struct DB {}

impl DB {
    pub fn query(&self, q: &str) -> Result<(), Error> {
        Ok(())
    }

    pub fn close(&mut self) -> Result<(), Error> {
        Ok(())
    }
}
`
	parser, err := NewParser(LangRust)
	require.NoError(t, err)
	defer parser.Close()

	result, err := parser.ParseBytes([]byte(src))
	require.NoError(t, err)

	extractor, err := NewExtractor(LangRust)
	require.NoError(t, err)

	er, err := extractor.Extract(result, "ws-rust-multi")
	require.NoError(t, err)

	fmt.Print("\n========== RUST MULTI-IMPL OUTPUT ==========\n")
	for i, sym := range er.Symbols {
		fmt.Printf("[%d] %s %s  receiver=%q\n", i, sym.Kind, sym.Name, sym.Receiver)
	}
	fmt.Print("=============================================\n\n")

	structs := filterByKind(er.Symbols, "struct")
	assert.Len(t, structs, 1)

	methods := filterByKind(er.Symbols, "method")
	assert.Len(t, methods, 2)
	for _, m := range methods {
		assert.Equal(t, "DB", m.Receiver)
	}
}
