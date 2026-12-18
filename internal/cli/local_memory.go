package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/fresh"
	"github.com/Episkey-G/codecairn/internal/gaps"
	"github.com/Episkey-G/codecairn/internal/index"
	"github.com/Episkey-G/codecairn/internal/match"
)

func localMemory(env *Env, store *core.Store, sub string, args []string, clear, asJSON bool) (int, error) {
	ws := store.WS
	cwd := env.Cwd
	if cwd == "" {
		var err error
		cwd, err = os.Getwd()
		if err != nil {
			return 0, err
		}
	}
	cwd = core.RealPath(cwd)
	if sub == "handoff" {
		if clear && len(args) != 0 {
			return 0, core.Errorf("use --clear without text")
		}
		err := index.SaveHandoff(ws, cwd, strings.TrimSpace(strings.Join(args, " ")), clear)
		if err == nil {
			env.out(core.Display(index.Handoff(ws, cwd)))
		}
		return 0, err
	}
	if sub == "resume" || sub == "history" {
		q := strings.TrimSpace(strings.Join(args, " "))
		if sub == "history" && q == "" || sub == "resume" && len(args) > 0 {
			return 0, core.Errorf("memory history <query> | memory resume")
		}
		if sub == "resume" {
			data, err := os.ReadFile(index.Handoff(ws, cwd))
			if err != nil && !os.IsNotExist(err) {
				return 0, err
			}
			if len(data) > 0 {
				env.out(string(data))
			}
		}
		var notes []index.SessionNote
		if ws.Settings.Route.LogPrompts != "off" {
			dirs := map[string]string{}
			for _, r := range gaps.Load(ws) {
				if r.Event != "prompt" || r.Cwd == "" || r.Q == "" {
					continue
				}
				if dirs[r.Cwd] == "" {
					dirs[r.Cwd] = core.RealPath(r.Cwd)
				}
				notes = append(notes, index.SessionNote{Directory: dirs[r.Cwd], Session: r.SessionID, Time: r.Time, Question: r.Q, Entries: strings.Join(r.IDs, ", ")})
			}
		}
		found, err := index.History(ws, cwd, q, notes)
		if err != nil {
			return 0, err
		}
		if len(found) == 0 {
			env.out("No saved prompts for this directory.")
		}
		for _, n := range found {
			env.out(fmt.Sprintf("%s [%s] %s  %s", n.Time, n.Session, n.Question, n.Entries))
		}
		return 0, nil
	}
	repos := map[string]string{}
	for repo, path := range ws.Repos {
		repos[repo] = core.RealPath(path)
	}
	all := cwd == core.RealPath(ws.Root)
	allowed := map[string]bool{}
	byID := map[string]*match.Entry{}
	route := index.LoadRoute(ws)
	for _, e := range route.Entries {
		if all || match.InScope(e, cwd, repos) {
			allowed[e.ID] = true
			byID[e.ID] = e
		}
	}
	statuses := fresh.LoadStatus(ws).Entries
	describe := func(e *core.Entry) string {
		label := strings.TrimSpace(e.S("status") + " " + statuses[e.ID].Status)
		if byID[e.ID].Disputed {
			label += " · 待复核"
		}
		return "[" + label + "]"
	}
	switch sub {
	case "repairs":
		if len(args) > 1 || len(args) == 1 && !allowed[args[0]] {
			return 0, core.Errorf("memory repairs [id] [--json] (current project)")
		}
		var scope []*match.Entry
		for _, e := range route.Entries {
			if allowed[e.ID] && (len(args) == 0 || args[0] == e.ID) {
				scope = append(scope, e)
			}
		}
		rows, err := repairReport(ws, scope)
		if err != nil {
			return 0, err
		}
		if asJSON {
			b, err := json.MarshalIndent(rows, "", "  ")
			if err != nil {
				return 0, err
			}
			env.out(string(b))
			return 0, nil
		}
		for _, r := range rows {
			change := ""
			if r.Line > 0 {
				change = fmt.Sprintf(":%d %s", r.Line, r.Symbol)
			}
			if r.Quote > 0 {
				change += fmt.Sprintf(" (citation %d)", r.Quote)
			}
			if r.After != "" {
				change = fmt.Sprintf(":%d · %s → %s", r.Line, r.Before, r.After)
			}
			env.out(fmt.Sprintf("%s %s %s%s · %s %s", r.State, r.Entry, r.File, change, r.Reason, r.Commit))
		}
		if len(rows) == 0 {
			env.out("No evidence repairs pending.")
		}
		return 0, nil
	case "facts":
		if len(args) != 1 || !core.ValidID(args[0]) || !allowed[args[0]] {
			return 0, core.Errorf("memory facts <id> [--json] (current project)")
		}
		entry := byID[args[0]]
		facts := fresh.Facts(ws, entry, statuses[entry.ID])
		for _, s := range fresh.Discoveries(ws, entry, statuses[entry.ID], "") {
			facts = append(facts, fresh.Fact{Source: s, State: "DISCOVERED"})
		}
		symbols := map[string]bool{}
		for _, f := range facts {
			symbols[f.Source.Symbol] = true
		}
		for _, s := range index.LocalSymbols(ws, entry) {
			if symbols[s.Text] {
				continue
			}
			state := "LOCATED"
			if s.Line == 0 {
				state = fresh.Changed
			}
			facts = append(facts, fresh.Fact{Source: s, State: state})
		}
		if asJSON {
			data, err := json.MarshalIndent(facts, "", "  ")
			if err != nil {
				return 0, err
			}
			env.out(string(data))
			return 0, nil
		}
		if len(facts) == 0 {
			env.out("No independently supported claims. Add a code anchor or a literal declaration in a watched file.")
		}
		for _, f := range facts {
			label := "claim"
			switch {
			case f.State == "DISCOVERED":
				label = "static @" + f.Source.ID
			case f.Source.Receipt:
				label = "review"
			case f.Source.Symbol != "":
				label = "declaration"
			case f.Source.ID == "":
				label = "symbol"
			}
			file := f.Source.File
			if f.Source.Line > 0 {
				file += fmt.Sprintf(":%d", f.Source.Line)
			}
			if f.Source.MovedFrom != "" {
				file += " (moved from " + f.Source.MovedFrom + ")"
			}
			env.out(fmt.Sprintf("%s [%s] %s · %s", f.State, label, file, f.Source.Text))
		}
		return 0, nil
	case "search":
		q := strings.TrimSpace(strings.Join(args, " "))
		if q == "" {
			return 0, core.Errorf("memory search <query>")
		}
		hits, err := index.SearchFacts(ws, q, allowed, ws.Settings.Route.TopK)
		if err != nil {
			return 0, err
		}
		for _, h := range hits {
			if !core.ValidID(h.ID) {
				continue
			}
			e, err := store.Find(h.ID)
			if err != nil {
				return 0, err
			}
			item := byID[h.ID]
			facts := fresh.Facts(ws, item, statuses[h.ID])
			hold := item.Disputed || statuses[h.ID].Status == fresh.Changed || statuses[h.ID].Status == fresh.Gone || statuses[h.ID].Status == fresh.Unknown
			var lines []string
			for _, f := range facts {
				if !f.Usable() {
					hold = true
					continue
				}
				if f.Source.Symbol != "" && core.ContainsWord(q, f.Source.Symbol) || f.Source.Symbol == "" && strings.Contains(match.Norm(f.Source.Text), match.Norm(q)) {
					lines = append(lines, fmt.Sprintf("  %s %s:%d %s", f.State, f.Source.File, f.Source.Line, f.Source.Text))
				}
			}
			if len(lines) > 0 {
				h.Text = strings.Join(lines, "\n")
			} else if hold {
				h.Text = "需核对 / check source: codecairn memory facts " + e.ID
			}
			env.out(fmt.Sprintf("%s:%d %s %s\n  %s", core.Display(e.Path), h.Line, h.Heading, describe(e), core.Truncate(h.Text, 240)))
		}
		// 标题、短名或触发词可能只存在于文件头；这些命中只给目录入口。
		shown := map[string]bool{}
		for _, h := range hits {
			shown[h.ID] = true
		}
		for _, e := range route.Entries {
			if len(shown) >= ws.Settings.Route.TopK {
				break
			}
			if !allowed[e.ID] || shown[e.ID] {
				continue
			}
			meta := strings.Join([]string{e.ID, e.Short, e.Title, e.Gist, strings.Join(e.Triggers, " "), strings.Join(e.Symptoms, " ")}, " ")
			if strings.Contains(match.Norm(meta), match.Norm(q)) {
				shown[e.ID] = true
				env.out(fmt.Sprintf("%s/%s · %s (codecairn memory read %s)", e.Pack, e.ID, e.Title, e.ID))
			}
		}
		if len(shown) == 0 {
			env.out("No matching facts.")
		}
		return 0, nil
	case "read":
		if len(args) < 1 || len(args) > 2 || !core.ValidID(args[0]) || !allowed[args[0]] {
			return 0, core.Errorf("memory read <id> [line] (current project)")
		}
		e, err := store.Find(args[0])
		if err != nil {
			return 0, err
		}
		data, err := os.ReadFile(e.Path)
		if err != nil {
			return 0, err
		}
		source := string(data)
		body := core.BodyOf(source)
		first := strings.Count(source[:len(source)-len(body)], "\n") + 1
		line := 0
		if len(args) == 2 {
			line, err = strconv.Atoi(args[1])
			if err != nil || line < first {
				return 0, core.Errorf("invalid Markdown line")
			}
		}
		env.out(fmt.Sprintf("%s %s %s", e.Title(), describe(e), core.Display(e.Path)))
		if line == 0 {
			env.out(core.Gist(body, 160))
		}
		for _, part := range match.Sections(e.ID, body, first) {
			s := part.Section
			if line == 0 {
				label := s.Heading
				if label == "" {
					label = e.Title()
				}
				env.out(fmt.Sprintf("L%d–%d %s", s.Start, s.End, label))
				continue
			}
			if line >= s.Start && line <= s.End {
				env.out(part.Body)
				return 0, nil
			}
		}
		if line != 0 {
			return 0, core.Errorf("line outside Markdown body")
		}
		return 0, nil
	}
	return 0, core.Errorf("unknown memory command")
}

func repairReport(ws *core.Workspace, scope []*match.Entry) ([]index.Suggestion, error) {
	rows := []index.Suggestion{}
	reviewer := index.NewReviewer(ws)
	st := fresh.LoadStatus(ws).Entries
	for _, e := range scope {
		for _, f := range fresh.Facts(ws, e, st[e.ID]) {
			if f.Usable() && f.Source.Branch != "" {
				s := f.Source
				rows = append(rows, index.Suggestion{Entry: e.ID, Claim: s.ID, File: s.File, Line: s.Line, State: "REVIEW", Reason: "Check the conditional at lines " + s.Branch + " for exceptions and add a separate citation for the outcome."})
				continue
			}
			if f.Usable() {
				continue
			}
			r, err := reviewer.Suggest(e, f.Source)
			if err != nil {
				return nil, err
			}
			rows = append(rows, r)
		}
	}
	return rows, nil
}
