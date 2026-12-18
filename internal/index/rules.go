package index

import (
	"bytes"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/Episkey-G/codecairn/internal/core"
)

// Only an entire, self-contained predicate can stand in for a code read.
// Inspect syntax without running code or copying comments or string literals.
func rules(path string, b []byte) []declaration {
	if filepath.Ext(path) != ".go" || strings.HasSuffix(path, "_test.go") {
		return nil
	}
	fs := token.NewFileSet()
	f, err := parser.ParseFile(fs, path, b, parser.SkipObjectResolution)
	if err != nil {
		return nil
	}
	var result []declaration
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || !fn.Name.IsExported() {
			continue
		}
		// Keep a placeholder for unsupported definitions to reject duplicate names.
		result = append(result, declaration{fn.Name.Name, predicate(fn), fs.PositionFor(fn.Pos(), false).Line})
	}
	return result
}

func predicate(fn *ast.FuncDecl) string {
	sig := fn.Type
	if sig.TypeParams != nil || sig.Results == nil || len(sig.Results.List) != 1 || len(sig.Results.List[0].Names) > 0 || fn.Body == nil || len(fn.Body.List) != 1 {
		return ""
	}
	typ, ok := sig.Results.List[0].Type.(*ast.Ident)
	if !ok || typ.Name != "bool" {
		return ""
	}
	ret, ok := fn.Body.List[0].(*ast.ReturnStmt)
	if !ok || len(ret.Results) != 1 {
		return ""
	}
	args := map[string]bool{}
	for _, p := range sig.Params.List {
		t, ok := p.Type.(*ast.Ident)
		if !ok || len(p.Names) == 0 {
			return ""
		}
		switch t.Name {
		case "bool", "int", "int32", "int64", "uint", "uint32", "uint64":
		default:
			return ""
		}
		for _, n := range p.Names {
			if privateName.MatchString(n.Name) || privateSetting.MatchString(n.Name) || args[n.Name] {
				return ""
			}
			args[n.Name] = true
		}
	}
	if len(args) == 0 {
		return ""
	}
	safe := true
	ast.Inspect(ret.Results[0], func(n ast.Node) bool {
		if !safe {
			return false
		}
		switch x := n.(type) {
		case nil, *ast.ParenExpr:
		case *ast.Ident:
			safe = args[x.Name] || x.Name == "true" || x.Name == "false"
		case *ast.UnaryExpr:
			safe = x.Op == token.NOT || x.Op == token.SUB
		case *ast.BinaryExpr:
			switch x.Op {
			case token.LAND, token.LOR, token.EQL, token.NEQ, token.LSS, token.LEQ, token.GTR, token.GEQ:
			default:
				safe = false
			}
		case *ast.BasicLit:
			safe = x.Kind == token.INT && literal.MatchString(x.Value) && len(x.Value) <= 6
		default:
			safe = false
		}
		return safe
	})
	if !safe {
		return ""
	}
	var out bytes.Buffer
	if format.Node(&out, token.NewFileSet(), fn) != nil {
		return ""
	}
	text := strings.Join(strings.Fields(out.String()), " ")
	if utf8.RuneCountInString(text) > 160 || core.Redact(text) != text {
		return ""
	}
	return text
}
