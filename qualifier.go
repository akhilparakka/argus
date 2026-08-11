package argus

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// SymbolQualifier builds language-specific qualified names.
type SymbolQualifier interface {
	// Qualify builds a globally unique qualified name.
	// Go:   "github.com/user/repo/internal/api.(*Server).HandleChat"
	// Rust: "crate::auth::service::AuthService::validate"
	// JS:   "src/api.js::handleLogin"
	Qualify(pkg, receiver, name, kind string) string

	// DiscoverRoot finds the project module/package root.
	// Go: reads go.mod → module path
	// Rust: reads Cargo.toml → crate name
	// JS: reads package.json → name (or uses directory)
	DiscoverRoot(projectPath string) (modulePath string, err error)
}

// GoQualifier produces Go-style qualified names: "module/pkg.(*Receiver).Name"
type GoQualifier struct{}

func (q *GoQualifier) Qualify(pkg, receiver, name, kind string) string {
	if kind == "method" && receiver != "" {
		return fmt.Sprintf("%s.%s.%s", pkg, receiver, name)
	}
	return fmt.Sprintf("%s.%s", pkg, name)
}

func (q *GoQualifier) DiscoverRoot(projectPath string) (string, error) {
	data, err := os.ReadFile(filepath.Join(projectPath, "go.mod"))
	if err != nil {
		return projectPath, nil // fallback to directory
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "module ") {
			return strings.TrimSpace(strings.TrimPrefix(line, "module ")), nil
		}
	}
	return projectPath, nil
}

// RustQualifier produces Rust-style qualified names: "crate::module::Name"
type RustQualifier struct{}

func (q *RustQualifier) Qualify(pkg, receiver, name, kind string) string {
	if kind == "method" && receiver != "" {
		return fmt.Sprintf("%s::%s::%s", pkg, receiver, name)
	}
	return fmt.Sprintf("%s::%s", pkg, name)
}

func (q *RustQualifier) DiscoverRoot(projectPath string) (string, error) {
	data, err := os.ReadFile(filepath.Join(projectPath, "Cargo.toml"))
	if err != nil {
		return "crate", nil // fallback
	}

	// Simple TOML parse: find name = "..." under [package]
	inPackage := false
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "[package]" {
			inPackage = true
			continue
		}
		if strings.HasPrefix(line, "[") {
			inPackage = false
			continue
		}
		if inPackage && strings.HasPrefix(line, "name") {
			parts := strings.SplitN(line, "=", 2)
			if len(parts) == 2 {
				name := strings.TrimSpace(parts[1])
				name = strings.Trim(name, "\"'")
				if name != "" {
					return name, nil
				}
			}
		}
	}
	return "crate", nil
}

// JSQualifier produces JS-style qualified names: "src/api.js::handleLogin"
type JSQualifier struct{}

func (q *JSQualifier) Qualify(pkg, receiver, name, kind string) string {
	if kind == "method" && receiver != "" {
		return fmt.Sprintf("%s::%s.%s", pkg, receiver, name)
	}
	return fmt.Sprintf("%s::%s", pkg, name)
}

func (q *JSQualifier) DiscoverRoot(projectPath string) (string, error) {
	data, err := os.ReadFile(filepath.Join(projectPath, "package.json"))
	if err != nil {
		return filepath.Base(projectPath), nil // fallback to directory name
	}

	var pkg struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(data, &pkg); err != nil {
		return filepath.Base(projectPath), nil
	}
	if pkg.Name != "" {
		return pkg.Name, nil
	}
	return filepath.Base(projectPath), nil
}

// PythonQualifier produces Python-style qualified names: "package.module.ClassName.method"
type PythonQualifier struct{}

func (q *PythonQualifier) Qualify(pkg, receiver, name, kind string) string {
	if kind == "method" && receiver != "" {
		return fmt.Sprintf("%s.%s.%s", pkg, receiver, name)
	}
	return fmt.Sprintf("%s.%s", pkg, name)
}

func (q *PythonQualifier) DiscoverRoot(projectPath string) (string, error) {
	// Try pyproject.toml first
	data, err := os.ReadFile(filepath.Join(projectPath, "pyproject.toml"))
	if err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "name") {
				parts := strings.SplitN(line, "=", 2)
				if len(parts) == 2 {
					name := strings.TrimSpace(parts[1])
					name = strings.Trim(name, "\"'")
					if name != "" {
						return name, nil
					}
				}
			}
		}
	}
	// Try setup.py
	data, err = os.ReadFile(filepath.Join(projectPath, "setup.py"))
	if err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			line = strings.TrimSpace(line)
			idx := strings.Index(line, "name=")
			if idx != -1 {
				rest := line[idx+5:]
				rest = strings.TrimSpace(rest)
				rest = strings.TrimPrefix(rest, "=")
				rest = strings.TrimSpace(rest)
				name := strings.Trim(rest, "\"',")
				if name != "" {
					return name, nil
				}
			}
		}
	}
	// Fallback to directory name
	return filepath.Base(projectPath), nil
}
