package argus

import (
	"context"
	"fmt"
	"os"

	sitter "github.com/smacker/go-tree-sitter"
	"github.com/smacker/go-tree-sitter/golang"
	"github.com/smacker/go-tree-sitter/javascript"
	"github.com/smacker/go-tree-sitter/python"
	"github.com/smacker/go-tree-sitter/rust"
)

// Language represents a supported programming language.
type Language string

const (
	LangGo         Language = "go"
	LangRust       Language = "rust"
	LangJavaScript Language = "javascript"
	LangPython     Language = "python"
)

// ParseResult holds the output of parsing a single file.
type ParseResult struct {
	Tree   *sitter.Tree
	Src    []byte
	Lang   Language
	TsLang *sitter.Language // raw tree-sitter language for query execution
}

// Parser wraps tree-sitter with language-specific setup.
type Parser struct {
	parser *sitter.Parser
	lang   *sitter.Language
	name   Language
}

// NewParser creates a parser for the given language.
func NewParser(lang Language) (*Parser, error) {
	p := sitter.NewParser()

	var tslang *sitter.Language
	switch lang {
	case LangGo:
		tslang = golang.GetLanguage()
	case LangRust:
		tslang = rust.GetLanguage()
	case LangJavaScript:
		tslang = javascript.GetLanguage()
	case LangPython:
		tslang = python.GetLanguage()
	default:
		return nil, fmt.Errorf("unsupported language: %s", lang)
	}

	p.SetLanguage(tslang)
	return &Parser{parser: p, lang: tslang, name: lang}, nil
}

// ParseFile reads and parses a single source file.
func (p *Parser) ParseFile(filePath string) (*ParseResult, error) {
	src, err := os.ReadFile(filePath)
	if err != nil {
		return nil, fmt.Errorf("read file %s: %w", filePath, err)
	}

	tree, err := p.parser.ParseCtx(context.Background(), nil, src)
	if err != nil {
		return nil, fmt.Errorf("parse file %s: %w", filePath, err)
	}

	return &ParseResult{Tree: tree, Src: src, Lang: p.name, TsLang: p.lang}, nil
}

// ParseBytes parses source code from a byte slice (useful for tests).
func (p *Parser) ParseBytes(src []byte) (*ParseResult, error) {
	tree, err := p.parser.ParseCtx(context.Background(), nil, src)
	if err != nil {
		return nil, fmt.Errorf("parse bytes: %w", err)
	}
	return &ParseResult{Tree: tree, Src: src, Lang: p.name, TsLang: p.lang}, nil
}

// Close releases the underlying tree-sitter parser.
func (p *Parser) Close() {
	p.parser.Close()
}

// DetectLanguage guesses the language from a file extension.
func DetectLanguage(ext string) (Language, bool) {
	switch ext {
	case ".go":
		return LangGo, true
	case ".rs":
		return LangRust, true
	case ".js", ".jsx", ".mjs":
		return LangJavaScript, true
	case ".py", ".pyw":
		return LangPython, true
	default:
		return "", false
	}
}
