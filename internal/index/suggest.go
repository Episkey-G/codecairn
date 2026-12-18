package index

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/gitx"
	"github.com/Episkey-G/codecairn/internal/match"
)

// A suggestion has no authority in the retrieval index. It is never stamped,
// written back to the entry, or added to the model's prompt.
type Suggestion struct {
	LineHash string `json:"line_hash,omitempty"`
	Symbol   string `json:"symbol,omitempty"`
	Quote    int    `json:"quote,omitempty"`
	Entry    string `json:"entry"`
	Claim    string `json:"claim_id"`
	File     string `json:"file"`
	Line     int    `json:"line,omitempty"`
	Before   string `json:"before,omitempty"`
	After    string `json:"after,omitempty"`
	State    string `json:"review"`
	Reason   string `json:"reason"`
	Commit   string `json:"commit,omitempty"`
}

// Reviewer shares the audit log across entries in a single CLI invocation.
type Reviewer struct {
	ws       *core.Workspace
	receipts map[string][]receipt
}

func NewReviewer(ws *core.Workspace) *Reviewer { return &Reviewer{ws: ws, receipts: reviewed(ws)} }

func (rev *Reviewer) Suggest(e *match.Entry, src match.Source) (Suggestion, error) {
	ws := rev.ws
	r := Suggestion{Entry: e.ID, Claim: src.ID, File: src.File, State: "REVIEW", Reason: "Recheck the cited file and replace the missing or ambiguous fingerprint."}
	doc, err := (&core.Store{WS: ws}).Load(e.Pack, e.ID)
	if err != nil {
		return r, err
	}
	if src.Symbol == "" {
		if src.Line > 0 {
			r.Line = src.Line
			r.Reason = "Reconcile the disputed statement with this citation and the latest repository check."
			return r, nil
		}
		if src.Receipt {
			for _, record := range rev.receipts[e.ID] {
				if fmt.Sprintf("%x", sha256.Sum256([]byte(record.ID+"\x00"+record.New))) != src.ID {
					continue
				}
				for i, q := range record.Quotes {
					file := q.Repo + ":" + q.Path
					b := sourceFile(ws, file)
					fp := bytes.TrimSpace([]byte(q.Text))
					if bytes.Count(b, fp) == 1 && len(bytes.Join(bytes.Fields(fp), nil)) >= 8 && !bytes.Contains(fp, []byte("...")) {
						continue
					}
					r.File = file
					r.Quote = i + 1
					rev.locate(&r, fp, b)
					return r, nil
				}
			}
			r.Reason = "Review all citations together. A quote no longer passes the complete-line or uniqueness check."
		} else {
			for _, a := range doc.Anchors {
				for _, c := range a.Claims {
					if ClaimID(a.Repo, a.Verified, c) == src.ID {
						b := sourceFile(ws, r.File)
						if v, old, ok := claimValue(c, r.File, b); ok {
							rev.proposeValue(&r, e, v, old)
						} else {
							rev.locate(&r, []byte(c.Fingerprint), b)
						}
						return r, nil
					}
				}
			}
		}
		return r, nil
	}
	// Only propose an edit to an unambiguous standalone assignment. Do not
	// rewrite prose, code blocks or runtime settings inferred from examples.
	var old string
	for _, part := range match.Sections(doc.ID, doc.Body(), 1) {
		for _, f := range part.Section.Facts {
			pair := standaloneValue.FindStringSubmatch(f.Text)
			if pair == nil || pair[1] != src.Symbol {
				continue
			}
			if old != "" {
				r.Reason = "Resolve competing values in the entry before changing this key."
				return r, nil
			}
			old = pair[2]
		}
	}
	if old == "" || privateName.MatchString(src.Symbol) {
		return r, nil
	}
	for _, v := range derive(ws, doc) {
		if v.Symbol != src.Symbol || v.File != src.File {
			continue
		}
		rev.proposeValue(&r, e, v, old)
	}
	return r, nil
}

// Independent of the extractor: check a committed blob, its object identity
// and a complete literal line. Never trust an uncommitted suggestion.
func committed(ws *core.Workspace, s match.Source) (string, []byte) {
	repo, path, ok := strings.Cut(s.File, ":")
	dir := ws.Repos[repo]
	if !ok || !fs.ValidPath(path) || !gitx.IsRepo(dir) {
		return "", nil
	}
	run := func(args ...string) gitx.Result {
		return gitx.RunTimeout(dir, 3*time.Second, append([]string{"--no-lazy-fetch", "--literal-pathspecs"}, args...)...)
	}
	head := run("rev-parse", "--verify", "HEAD")
	sha := strings.TrimSpace(head.Stdout)
	if !head.OK() || !commitID.MatchString(sha) {
		return "", nil
	}
	tree := run("ls-tree", "-z", sha, "--", path)
	meta, name, ok := strings.Cut(tree.Stdout, "\t")
	fields := strings.Fields(meta)
	if !tree.OK() || !ok || name != path+"\x00" || len(fields) != 3 || !strings.HasPrefix(fields[0], "100") || fields[1] != "blob" {
		return "", nil
	}
	data := sourceFile(ws, s.File)
	if len(data) == 0 || fmt.Sprintf("%x", sha256.Sum256(data)) != s.Digest || !sameBlob(data, fields[2]) {
		return "", nil
	}
	return sha, data
}

func reviewLiteral(ws *core.Workspace, s match.Source) string {
	sha, data := committed(ws, s)
	if sha == "" {
		return ""
	}
	_, path, _ := strings.Cut(s.File, ":")
	key, val, ok := strings.Cut(s.Text, " = ")
	if !ok || key != s.Symbol || !literal.MatchString(val) {
		return ""
	}
	key = regexp.QuoteMeta(key)
	var pattern string
	switch filepath.Ext(path) {
	case ".go":
		pattern = `^const[ \t]+` + key + `[ \t]*=[ \t]*` + val + `$`
	case ".yml", ".yaml":
		pattern = "^" + key + `:[ \t]+` + val + "$"
	case ".json":
		pattern = `^[{]?[ \t]*"` + key + `"[ \t]*:[ \t]*` + val + `[ \t]*[,}]?$`
	default:
		return ""
	}
	lines := bytes.Split(data, []byte("\n"))
	if s.Line < 1 || s.Line > len(lines) {
		return ""
	}
	check := regexp.MustCompile(pattern)
	matches := 0
	for i, line := range lines {
		if check.Match(bytes.TrimSpace(line)) {
			if i+1 != s.Line {
				return ""
			}
			matches++
		}
	}
	if matches != 1 {
		return ""
	}
	return sha
}

// A location can guide review, but cannot validate a sentence.
func (rev *Reviewer) locate(r *Suggestion, fp, data []byte) {
	if len(data) == 0 {
		r.Reason = "Restore the missing local checkout or update the cited path before checking this claim."
		return
	}
	if bytes.Count(data, fp) > 1 {
		r.Reason = "Replace the repeated fragment with a unique declaration or longer citation."
		return
	}
	m := functionName.FindSubmatch(bytes.TrimSpace(fp))
	if m == nil {
		rev.locatePair(r, fp, data)
		return
	}
	name := string(m[1])
	found := definitions(r.File, data, map[string]bool{name: true})
	if len(found) != 1 {
		return
	}
	s := found[0]
	r.Line = s.Line
	r.LineHash = s.LineHash
	r.Symbol = name
	r.Reason = "Inspect the new signature and recheck every dependent statement before replacing this citation."
	sha, b := committed(rev.ws, s)
	if sha == "" {
		return
	}
	line := bytes.TrimSpace(bytes.Split(b, []byte("\n"))[s.Line-1])
	decl := functionName.FindSubmatch(line)
	if len(decl) == 2 && string(decl[1]) == name && LineHash(line) == s.LineHash {
		r.Commit = sha
		r.State = "LOCATION_ONLY"
	}
}

func (rev *Reviewer) proposeValue(r *Suggestion, e *match.Entry, v match.Source, old string) {
	r.Before = v.Symbol + " = " + old
	if r.Before == v.Text {
		r.Reason = "Value agrees locally. Recheck the changed citation or remote revision."
		return
	}
	r.After = v.Text
	r.Line = v.Line
	r.LineHash = v.LineHash
	r.Reason = "Confirm this literal against committed code before updating the entry."
	if e.Verified && !e.Disputed {
		if commit := reviewLiteral(rev.ws, v); commit != "" {
			r.State = "CONFIRMED"
			r.Commit = commit
			r.Reason = "Static literal matches the local Git commit. Review the surrounding conditions before editing."
		}
	}
}

// Both the old text and its fingerprint must explicitly identify the same
// value. The current declaration must also be unique in that exact file.
func claimValue(c core.Claim, file string, b []byte) (match.Source, string, bool) {
	pair := standaloneValue.FindStringSubmatch(c.Text)
	fp := strings.TrimPrefix(strings.TrimSpace(c.Fingerprint), "const ")
	prior := standaloneValue.FindStringSubmatch(fp)
	if pair == nil || prior == nil || pair[1] != prior[1] || pair[2] != prior[2] || privateName.MatchString(pair[1]) {
		return match.Source{}, "", false
	}
	var current declaration
	for _, d := range declarations(c.File, b) {
		if d.name != pair[1] {
			continue
		}
		if current.name != "" {
			return match.Source{}, "", false
		}
		current = d
	}
	if current.value == "" {
		return match.Source{}, "", false
	}
	row := bytes.Split(b, []byte("\n"))[current.line-1]
	return match.Source{File: file, Symbol: current.name, Text: current.name + " = " + current.value, Line: current.line, LineHash: LineHash(row), Digest: fmt.Sprintf("%x", sha256.Sum256(b))}, pair[2], true
}

// For a changed call or fragment a pair of distinctive identifiers can point
// to one line. Never quote its contents or infer that the old meaning holds.
func (rev *Reviewer) locatePair(r *Suggestion, old, data []byte) {
	names := core.Identifiers("`"+string(old)+"`", 60)
	if len(names) < 2 {
		return
	}
	var candidate match.Source
	var pair []string
	for i, line := range bytes.Split(data, []byte("\n")) {
		text := string(bytes.TrimSpace(line))
		if strings.HasPrefix(text, "//") || strings.HasPrefix(text, "#") || strings.HasPrefix(text, "/*") || strings.HasPrefix(text, "*") {
			continue
		}
		var matched []string
		for _, name := range names {
			if !privateName.MatchString(name) && core.Redact(name) == name && core.ContainsWord(text, name) {
				matched = append(matched, name)
			}
		}
		if len(matched) < 2 {
			continue
		}
		if candidate.Line != 0 {
			return
		}
		candidate = match.Source{File: r.File, Line: i + 1, LineHash: LineHash(line)}
		pair = matched[:2]
	}
	if candidate.Line == 0 {
		return
	}
	candidate.Digest = fmt.Sprintf("%x", sha256.Sum256(data))
	r.Line, r.LineHash = candidate.Line, candidate.LineHash
	r.Reason = "Compare this candidate line with the old citation. Two identifiers still coincide, but the implementation may have changed."
	sha, b := committed(rev.ws, candidate)
	if sha == "" {
		return
	}
	count := 0
	for _, line := range bytes.Split(b, []byte("\n")) {
		if bytes.Contains(line, []byte(pair[0])) && bytes.Contains(line, []byte(pair[1])) {
			count++
		}
	}
	if count == 1 {
		r.Commit = sha
		r.State = "LOCATION_ONLY"
	}
}
