package fresh

import (
	"strings"

	"github.com/Episkey-G/codecairn/internal/audit"
	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/index"
	"github.com/Episkey-G/codecairn/internal/match"
)

// Fact 是一次判断，不回写 Markdown。状态描述证据的可用性，不证明未锚定的业务语义。
type Fact struct {
	Source match.Source `json:"source"`
	State  string       `json:"state"`
}

const (
	Supported = "SUPPORTED"
	Resolved  = "RESOLVED"
	Conflict  = "CONFLICT"
)

func (f Fact) Usable() bool { return f.State == Supported || f.State == Resolved }

func Facts(ws *core.Workspace, e *match.Entry, st EntryStatus) []Fact {
	result := make([]Fact, 0, len(e.Sources))
	for _, s := range index.LocalSources(ws, e) {
		state := Supported
		repo, _, _ := strings.Cut(s.File, ":")
		remote := st.Status
		for _, a := range st.Anchors {
			if a.Repo == repo {
				remote = a.Status
				break
			}
		}
		switch {
		case s.Line == 0:
			state = Changed
		case s.Blocked || e.Disputed && s.Symbol == "" && !s.Independent:
			state = Conflict
		case remote == Gone || remote == Unknown:
			state = remote
		case st.Facts[s.ID] == Changed || remote == Changed && st.Facts[s.ID] != Fresh:
			state = Changed
		case s.Resolved:
			state = Resolved
		}
		result = append(result, Fact{Source: s, State: state})
	}
	return result
}

func equalClaimLine(before, after *string, fp string) bool {
	fp = strings.TrimSpace(fp)
	if core.CountFingerprint(before, fp) != 1 || core.CountFingerprint(after, fp) != 1 {
		return false
	}
	line := func(text string) string {
		for _, s := range strings.Split(text, "\n") {
			if strings.Contains(s, fp) {
				return strings.TrimSpace(s)
			}
		}
		return ""
	}
	return line(*before) == line(*after)
}

// Discoveries returns only checked-in declarations whose file still matches
// the last successful check. A prompt must name the key. An empty query is
// used only for the explicit memory facts report.
func Discoveries(ws *core.Workspace, e *match.Entry, st EntryStatus, q string) []match.Source {
	if !e.Verified || e.Disputed || len(st.Updates) == 0 || st.Status != Changed && st.Status != Touched {
		return nil
	}
	var active, ignored map[string]bool
	var out []match.Source
	valid := map[string]bool{}
	for _, s := range st.Updates {
		if s.Symbol == "" || q != "" && !core.ContainsWord(q, s.Symbol) {
			continue
		}
		if active == nil {
			doc, err := (&core.Store{WS: ws}).Load(e.Pack, e.ID)
			if err != nil || doc.S("status") != "verified" {
				return nil
			}
			ignored = audit.Ignored(doc)
			active = map[string]bool{}
			for _, a := range doc.Watched() {
				if a.Verified != "" {
					for _, p := range a.Watch {
						active[a.Repo+":"+p] = true
					}
				}
			}
		}
		if !active[s.File] || ignored[s.Symbol] {
			continue
		}
		if _, ok := valid[s.File]; !ok {
			valid[s.File] = index.CurrentSource(ws, s)
		}
		if valid[s.File] {
			out = append(out, s)
		}
	}
	return out
}
