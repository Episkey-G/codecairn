package index

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/match"
)

var functionName = regexp.MustCompile(`^(?:(?:export|default|async|pub|public|private|static)\s+)*(?:func(?:\s+\([^)]*\))?|def|function|fn)\s+([A-Za-z_][A-Za-z0-9_]*)\s*\(`)

// Definitions are navigation only. For Go use parser offsets (ignore //line);
// for other languages use simple declaration lines, not references at call sites.
func definitions(file string, data []byte, wanted map[string]bool) []match.Source {
	var out []match.Source
	lines := bytes.Split(data, []byte("\n"))
	digest := fmt.Sprintf("%x", sha256.Sum256(data))
	add := func(name string, start, end int) {
		if !wanted[name] || privateName.MatchString(name) || core.Redact(name) != name {
			return
		}
		out = append(out, match.Source{Text: name, File: file, Line: start, End: end, Digest: digest, LineHash: LineHash(lines[start-1])})
	}
	switch filepath.Ext(file) {
	case ".go":
		set := token.NewFileSet()
		f, err := parser.ParseFile(set, file, data, parser.SkipObjectResolution)
		if err != nil {
			return nil
		}
		for _, d := range f.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok {
				before := len(out)
				add(fn.Name.Name, set.PositionFor(fn.Pos(), false).Line, set.PositionFor(fn.End(), false).Line)
				if len(out) > before && fn.Body != nil {
					if fn.Recv == nil {
						out[before].Package = f.Name.Name
					}
					out[before].Calls = callNames(fn.Body)
				}
			}
		}
	case ".py", ".js", ".jsx", ".ts", ".tsx", ".rs":
		for i, line := range lines {
			if m := functionName.FindSubmatch(bytes.TrimSpace(line)); m != nil {
				add(string(m[1]), i+1, i+1)
			}
		}
	}
	return out
}

var selector = regexp.MustCompile("`" + `[a-zA-Z_][a-zA-Z_0-9]*\.([A-Z][a-zA-Z_0-9]+)` + "`")

func namedSymbols(e *core.Entry) ([]string, map[string]bool) {
	names := e.Identifiers()
	wanted := map[string]bool{}
	for _, n := range names {
		wanted[n] = true
	}
	for _, m := range selector.FindAllStringSubmatch(e.Body(), -1) {
		if !wanted[m[1]] {
			names = append(names, m[1])
			wanted[m[1]] = true
		}
	}
	for _, a := range e.Anchors {
		for _, c := range a.Claims {
			if m := functionName.FindStringSubmatch(strings.TrimSpace(c.Fingerprint)); m != nil && !wanted[m[1]] {
				names = append(names, m[1])
				wanted[m[1]] = true
			}
		}
	}
	return names, wanted
}

// Syntactic calls only, not a runtime call graph. Ignore arguments, nested
// closures and selectors that might expose credentials.
func callNames(body *ast.BlockStmt) []string {
	var names []string
	seen := map[string]bool{}
	ast.Inspect(body, func(n ast.Node) bool {
		if _, ok := n.(*ast.FuncLit); ok {
			return false
		}
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		var name string
		switch x := call.Fun.(type) {
		case *ast.Ident:
			name = x.Name
		case *ast.SelectorExpr:
			name = x.Sel.Name
			if id, ok := x.X.(*ast.Ident); ok {
				name = id.Name + "." + name
			}
		}
		if name != "" && !seen[name] && !privateName.MatchString(name) && core.Redact(name) == name && types.Universe.Lookup(name) == nil {
			names = append(names, name)
			seen[name] = true
		}
		return true
	})
	return names
}
