package hooks

import (
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/fresh"
	"github.com/Episkey-G/codecairn/internal/index"
	"github.com/Episkey-G/codecairn/internal/match"
)

// A translation alone is not a hit. Require agreement between a section and
// independently indexed entry metadata or a claim, then check local evidence.
func verifiedHits(ws *core.Workspace, text string, idx *match.BM25, entries []*match.Entry) []match.Hit {
	cfg := ws.Settings.Route
	if idx == nil || cfg.BM25 == "off" {
		return nil
	}
	statuses := fresh.LoadStatus(ws).Entries
	if h, ok := definitionHit(ws, text, idx, entries, statuses); ok {
		return []match.Hit{h}
	}
	allowed := map[string]bool{}
	docs := map[string]*match.Entry{}
	for _, e := range entries {
		if !e.Verified || e.Disputed || len(e.Sources) == 0 {
			continue
		}
		allowed[e.ID] = true
		docs[e.ID] = e
	}
	if len(docs) == 0 {
		return nil
	}
	q := directoryTerms(text)

	var result []match.Hit
	for _, part := range idx.Evidence(q, allowed) {
		e := docs[part.ID]
		st := statuses[e.ID]
		if st.Status != "" && st.Status != fresh.Fresh || fresh.UnverifiableAge(&st, time.Now()) > 0 {
			continue
		}
		excerpt := part.Section.Excerpt
		if excludedExample(text, excerpt) {
			continue
		}
		meta := e.Title + " " + e.Gist + " " + strings.Join(e.Triggers, " ")
		for _, s := range e.Sources {
			meta += " " + s.Text
		}
		_, line := overlap(q, excerpt)
		_, other := overlap(q, meta)
		_, joint := overlap(q, meta+" "+excerpt)
		if line < 2 || other < 1 || joint < cfg.BM25MinTerms {
			continue
		}
		score := part.Score + 2*float64(line+other)
		if score < cfg.BM25Min {
			continue
		}
		hit := match.Hit{Entry: e, Section: part.Section, Score: score, Why: []string{"小节与已核实依据"}}
		if !mentionsSymbols(text, hit) {
			continue
		}
		checked, partial := factHit(ws, q, hit, st)
		if partial || len(checked.Entry.Sources) == 0 {
			continue
		}
		result = append(result, hit)
	}
	sort.SliceStable(result, func(i, j int) bool { return result[i].Score > result[j].Score })
	for i, h := range result {
		if i >= cfg.TopK || h.Score < result[0].Score*cfg.RelToTop {
			return result[:i]
		}
	}
	return result
}

var identifier = regexp.MustCompile(`[a-zA-Z_][a-zA-Z_0-9]*(?:\.[a-zA-Z_][a-zA-Z_0-9]*)*`)

// Exact lookups require a unique documented definition in an unchanged file.
// Never strip a qualifier and assume that two packages mean the same thing.
func definitionHit(ws *core.Workspace, text string, idx *match.BM25, entries []*match.Entry, statuses map[string]fresh.EntryStatus) (match.Hit, bool) {
	var hit match.Hit
	words := map[string]bool{}
	for _, name := range identifier.FindAllString(text, -1) {
		if explicitSymbol.MatchString(name) || strings.Contains(name, ".") {
			words[name] = true
		}
	}
	if len(words) != 1 {
		return hit, false
	}
	for _, e := range entries {
		if !e.Verified || e.Disputed {
			continue
		}
		st := statuses[e.ID]
		if st.Status != "" && st.Status != fresh.Fresh || fresh.UnverifiableAge(&st, time.Now()) > 0 {
			continue
		}
		for _, s := range e.Symbols {
			if s.End == 0 || !(words[s.Text] || s.Package != "" && words[s.Package+"."+s.Text]) || !index.CurrentSource(ws, s) {
				continue
			}
			if hit.Entry != nil && hit.Entry != e {
				return match.Hit{}, false
			}
			h := match.Hit{Entry: e, Score: ws.Settings.Route.MinScore, Why: []string{"唯一函数定义:" + s.Text}}
			if _, partial := factHit(ws, text, h, st); partial {
				continue
			}
			for _, d := range idx.Docs {
				if d.ID != e.ID {
					continue
				}
				for _, line := range d.Section.Lines {
					if core.ContainsWord(line, s.Text) {
						h.Section = d.Section
						h.Section.Excerpt = line
						if !procedure.MatchString(text) {
							h.Section.FullLines = false
							h.Section.Version += "@symbol:" + s.Text
						}
						break
					}
				}
				if h.Section.Excerpt != "" {
					break
				}
			}
			hit = h
		}
	}
	return hit, hit.Entry != nil
}

// Documentation sometimes quotes queries specifically as counterexamples.
// Match the quoted phrase, so a question about the surrounding rule still works.
var counterexample = regexp.MustCompile(`(?i)反例|无关提问|不应命中|不应触发|negative example|unrelated quer|should not match`)
var quotedExample = regexp.MustCompile("[“‘\"'`「]([^”’\"'`」]+)[”’\"'`」]")

var sampleInput = regexp.MustCompile(`(?i)"(?:prompt|query|question|input)"\s*:\s*"([^"]+)"`)

func excludedExample(text, line string) bool {
	q := strings.TrimSpace(strings.ToLower(text))
	for _, m := range sampleInput.FindAllStringSubmatch(line, -1) {
		sample := strings.ToLower(strings.TrimSpace(m[1]))
		if sample == q || len([]rune(sample)) >= 4 && strings.Contains(q, sample) {
			return true
		}
	}
	if !counterexample.MatchString(line) {
		return false
	}
	clauses := strings.FieldsFunc(q, func(c rune) bool { return strings.ContainsRune("，,。？！!?；;", c) })
	for _, m := range quotedExample.FindAllStringSubmatch(line, -1) {
		phrase := strings.TrimSpace(strings.ToLower(m[1]))
		for _, clause := range clauses {
			clause = strings.TrimSpace(clause)
			if len([]rune(clause)) >= 4 && strings.Contains(phrase, clause) {
				return true
			}
		}
		if phrase != "" && strings.Contains(q, phrase) {
			return true
		}
	}
	return false
}

// Only return a checked-in declaration for an exact symbol. Never
// combine it with the old narrative or choose between conflicting scopes.
func recentSetting(ws *core.Workspace, cwd, text string, entries []*match.Entry, statuses map[string]fresh.EntryStatus) *match.Hit {
	if !filepath.IsAbs(cwd) {
		return nil
	}
	var hit *match.Hit
	for _, e := range entries {
		for _, s := range fresh.Discoveries(ws, e, statuses[e.ID], text) {
			repo, _, _ := strings.Cut(s.File, ":")
			dir := realOrEmpty(ws.Repos[repo])
			if dir == "" || cwd != dir && !strings.HasPrefix(cwd, dir+string(filepath.Separator)) {
				continue
			}
			if hit != nil {
				return nil
			}
			current := *e
			current.Gist, current.Title, current.Short = "", e.ID, ""
			s.Text += "（巡检提交 " + s.ID + "，仅静态声明）"
			current.Sources = []match.Source{s}
			hit = &match.Hit{Entry: &current, Score: ws.Settings.Route.MinScore, Why: []string{"巡检声明"}}
		}
	}
	return hit
}
