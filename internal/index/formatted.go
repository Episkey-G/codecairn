package index

import (
	"bytes"
	"go/format"
	"go/parser"
	"go/token"
)

// Match a complete one-line Go declaration to an actual syntax node. Formatting
// may change, literals and comments may not. Never search inside strings.
func formattedDeclaration(data, quote []byte) (int, bool) {
	if bytes.ContainsAny(quote, "\r\n") || !(bytes.HasPrefix(quote, []byte("const ")) || bytes.HasPrefix(quote, []byte("var ")) || bytes.HasPrefix(quote, []byte("func ")) || bytes.HasPrefix(quote, []byte("type "))) {
		return -1, false
	}
	canonical, err := format.Source(quote)
	if err != nil {
		return -1, false
	}
	// Only complete declarations qualify. Partial quotes keep their exact-match rules.
	sample, err := parser.ParseFile(token.NewFileSet(), "", append([]byte("package example\n"), quote...), parser.SkipObjectResolution)
	if err != nil || len(sample.Decls) != 1 {
		return -1, false
	}
	fs := token.NewFileSet()
	f, err := parser.ParseFile(fs, "", data, parser.SkipObjectResolution)
	if err != nil {
		return -1, true
	}
	match := -1
	compact := bytes.Join(bytes.Fields(quote), nil)
	for _, decl := range f.Decls {
		a, b := fs.PositionFor(decl.Pos(), false), fs.PositionFor(decl.End(), false)
		if a.Line != b.Line {
			continue
		}
		left := bytes.LastIndexByte(data[:a.Offset], '\n') + 1
		right := b.Offset
		if i := bytes.IndexByte(data[right:], '\n'); i >= 0 {
			right += i
		} else {
			right = len(data)
		}
		raw := data[a.Offset:b.Offset]
		if !bytes.Equal(bytes.TrimSpace(data[left:right]), raw) || !bytes.Equal(bytes.Join(bytes.Fields(raw), nil), compact) {
			continue
		}
		if formatted, err := format.Source(raw); err == nil && bytes.Equal(formatted, canonical) {
			if match >= 0 {
				return -1, true
			}
			match = a.Offset
		}
	}
	return match, true
}
