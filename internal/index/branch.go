package index

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Episkey-G/codecairn/internal/core"
)

// A calculation cited by a claim cannot establish every outcome of a later
// conditional. Track the local binding, not identifiers with the same spelling.
func branchRange(file string, data []byte, line int) (string, string, string) {
	if !strings.HasSuffix(file, ".go") || !bytes.Contains(bytes.Split(data, []byte("\n"))[line-1], []byte(":=")) {
		return "", "", ""
	}
	set := token.NewFileSet()
	f, err := parser.ParseFile(set, file, data, 0)
	if err != nil {
		return "", "", ""
	}
	number := func(pos token.Pos) int { return set.PositionFor(pos, false).Line }
	var variable *ast.Object
	var result, flow string
	var formula *ast.AssignStmt
	ast.Inspect(f, func(n ast.Node) bool {
		if result != "" {
			return false
		}
		switch x := n.(type) {
		case *ast.AssignStmt:
			if x.Tok == token.DEFINE && len(x.Lhs) == 1 && number(x.Pos()) == line {
				if id, ok := x.Lhs[0].(*ast.Ident); ok {
					variable = id.Obj
					formula = x
				}
			}
		case *ast.IfStmt:
			if variable == nil || number(x.Pos()) <= line {
				return true
			}
			uses := false
			ast.Inspect(x.Cond, func(part ast.Node) bool {
				if id, ok := part.(*ast.Ident); ok && id.Obj == variable {
					uses = true
				}
				return !uses
			})
			if !uses {
				return true
			}
			multiple := x.Else != nil
			ast.Inspect(x.Body, func(part ast.Node) bool {
				switch part.(type) {
				case *ast.FuncLit:
					return false
				case *ast.IfStmt, *ast.SwitchStmt:
					multiple = true
				}
				return !multiple
			})
			if multiple {
				flow = compactBranch(x)
				result = fmt.Sprintf("%d-%d", number(x.Pos()), number(x.End()))
			}
		}
		return true
	})
	if result != "" {
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if ok && fn.Body != nil && fn.Pos() < formula.Pos() && fn.End() > formula.End() {
				return result, guardedInput(fn.Body, formula, number), flow
			}
		}
	}
	return result, "", flow
}

// Keep an independently readable input to the calculation. Only recognize a
// simple preceding zero check on the same binding with a named integer literal.
func guardedInput(body *ast.BlockStmt, formula *ast.AssignStmt, number func(token.Pos) int) string {
	for i, stmt := range body.List {
		if stmt == formula {
			break
		}
		guard, ok := stmt.(*ast.IfStmt)
		if !ok {
			continue
		}
		if detail := guardInput(guard, body.List[i+1:], formula, number); detail != "" {
			return detail
		}
	}
	return ""
}

func guardInput(guard *ast.IfStmt, rest []ast.Stmt, formula *ast.AssignStmt, number func(token.Pos) int) string {
	if guard.Init != nil || guard.Else != nil || len(guard.Body.List) != 1 {
		return ""
	}
	cond, ok := guard.Cond.(*ast.BinaryExpr)
	if !ok || cond.Op != token.LEQ && cond.Op != token.EQL {
		return ""
	}
	input, ok := cond.X.(*ast.Ident)
	if !ok || input.Obj == nil || privateName.MatchString(input.Name) {
		return ""
	}
	zero, ok := cond.Y.(*ast.BasicLit)
	if !ok || zero.Value != "0" {
		return ""
	}
	a, ok := guard.Body.List[0].(*ast.AssignStmt)
	if !ok || a.Tok != token.ASSIGN || len(a.Lhs) != 1 || len(a.Rhs) != 1 {
		return ""
	}
	lhs, ok := a.Lhs[0].(*ast.Ident)
	if !ok || lhs.Obj != input.Obj {
		return ""
	}
	id, ok := a.Rhs[0].(*ast.Ident)
	if !ok || id.Obj == nil || id.Obj.Kind != ast.Con || privateName.MatchString(id.Name) {
		return ""
	}
	spec, ok := id.Obj.Decl.(*ast.ValueSpec)
	if !ok || len(spec.Names) != 1 || len(spec.Values) != 1 {
		return ""
	}
	value, ok := spec.Values[0].(*ast.BasicLit)
	if !ok || value.Kind != token.INT || !literal.MatchString(value.Value) {
		return ""
	}
	for _, stmt := range rest {
		if stmt == formula {
			break
		}
		touched := false
		ast.Inspect(stmt, func(n ast.Node) bool {
			if ref, ok := n.(*ast.Ident); ok && ref.Obj == input.Obj {
				touched = true
			}
			return !touched
		})
		if touched {
			return ""
		}
	}
	used := false
	ast.Inspect(formula.Rhs[0], func(n ast.Node) bool {
		if ref, ok := n.(*ast.Ident); ok && ref.Obj == input.Obj {
			used = true
		}
		return !used
	})
	if used {
		return fmt.Sprintf("L%d %s = %s，L%d %s %s 0 时赋给 %s", number(spec.Pos()), id.Name, value.Value, number(guard.Pos()), input.Name, cond.Op, input.Name)
	}
	return ""
}

// A return-only condition fits in the hint. Calls, literals containing
// text and assignments require reading the enclosing function instead.
func compactBranch(stmt *ast.IfStmt) string {
	safe := true
	ast.Inspect(stmt, func(n ast.Node) bool {
		if !safe {
			return false
		}
		switch x := n.(type) {
		case nil, *ast.IfStmt, *ast.BlockStmt, *ast.ReturnStmt, *ast.BinaryExpr, *ast.ParenExpr:
		case *ast.UnaryExpr:
			safe = x.Op == token.NOT || x.Op == token.SUB
		case *ast.Ident:
			safe = !privateName.MatchString(x.Name)
			for _, c := range x.Name {
				if c > unicode.MaxASCII {
					safe = false
				}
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
	var b bytes.Buffer
	if format.Node(&b, token.NewFileSet(), stmt) != nil {
		return ""
	}
	code := strings.ReplaceAll(b.String(), "\t", " ")
	if utf8.RuneCountInString(code) > 160 || core.Redact(code) != code {
		return ""
	}
	return code
}
