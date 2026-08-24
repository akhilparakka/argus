package argus

import (
	"os"
	"path/filepath"
	"strings"
)

// VerifyComponentImports checks each claimed component dependency
// (fromComponent → toComponent) against the claiming component's sources:
// does ANY file under the from-directory import the to-package's path?
//
// Import path derivation (Go-first): module name from go.mod at root +
// "/" + toDir relative path. Root-level components map to the bare module.
// If go.mod is absent (non-Go workspace), nothing can be corroborated —
// every pair is returned as verified=true to preserve legacy behavior,
// since dropping real edges is worse than tolerating phantoms.
//
// Returns a set of "from/to" keys that passed corroboration.
func VerifyComponentImports(root string, components []ComponentNode, pairs map[string]map[string]int) map[string]bool {
	out := make(map[string]bool)
	if root == "" || len(pairs) == 0 {
		// unverifiable: trust everything (legacy behavior)
		for from, tos := range pairs {
			for to := range tos {
				out[from+"/"+to] = true
			}
		}
		return out
	}

	module, ok := goModuleName(root)
	if !ok || module == "" {
		for from, tos := range pairs {
			for to := range tos {
				out[from+"/"+to] = true
			}
		}
		return out
	}

	dirOf := make(map[string]string, len(components))
	for _, c := range components {
		dirOf[c.Name] = c.FilePath
	}

	importPathFor := func(compName string) (string, bool) {
		fp, ok := dirOf[compName]
		if !ok || fp == "" {
			return "", false
		}
		if filepath.IsAbs(fp) {
			rel, err := filepath.Rel(root, fp)
			if err != nil || rel == "." {
				return module, true
			}
			fp = rel
		}
		fp = filepath.ToSlash(fp)
		if fp == "." || fp == "" {
			return module, true
		}
		return module + "/" + fp, true
	}

	// Cache per from-component: concatenated source bytes of its files.
	srcCache := map[string][]byte{}
	loadSrc := func(fromComp string) []byte {
		if b, ok := srcCache[fromComp]; ok {
			return b
		}
		dir, ok := dirOf[fromComp]
		if !ok || dir == "" {
			srcCache[fromComp] = nil
			return nil
		}
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(root, dir)
		}
		var buf strings.Builder
		_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				if defaultIgnoreDirs[d.Name()] && path != dir {
					return filepath.SkipDir
				}
				return nil
			}
			ext := filepath.Ext(d.Name())
			if _, ok := LookupByExtension(ext); !ok {
				return nil
			}
			b, err := os.ReadFile(path)
			if err != nil {
				return nil
			}
			buf.Write(b)
			buf.WriteByte('\n')
			return nil
		})
		srcCache[fromComp] = []byte(buf.String())
		return srcCache[fromComp]
	}

	for from, tos := range pairs {
		src := loadSrc(from)
		for to := range tos {
			ip, ok := importPathFor(to)
			key := from + "/" + to
			if !ok {
				out[key] = true // target has no derivable package: don't judge
				continue
			}
			needle := `"` + ip + `"`
			out[key] = len(src) > 0 && strings.Contains(string(src), needle)
		}
	}
	return out
}

// goModuleName reads `module X` from <root>/go.mod.
func goModuleName(root string) (string, bool) {
	data, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		return "", false
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "module ") {
			m := strings.TrimSpace(strings.TrimPrefix(line, "module "))
			if m != "" {
				return m, true
			}
		}
	}
	return "", false
}
