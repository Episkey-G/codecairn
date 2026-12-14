// Package auditrun 是每日巡检里的漏写审查：先 0 token 找线索，再对新线索做有针对性的深审，写成候选卡。
package auditrun

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/Episkey-G/codecairn/internal/audit"
	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/distill"
	"github.com/Episkey-G/codecairn/internal/ledger"
)

// Log 记每个“条目 × 名字”审过的结果：state/audit-log.jsonl。审过的名字不再审，新出现的才审。
const Log = "audit-log.jsonl"

type record struct {
	Time   string   `json:"time"`
	Entry  string   `json:"entry"`
	Names  []string `json:"names"`
	Claims int      `json:"claims"`
	Card   string   `json:"card,omitempty"`
	Cost   float64  `json:"cost_usd"`
}

func seen(ws *core.Workspace) map[string]bool {
	out := map[string]bool{}
	f, err := os.Open(ws.State(Log))
	if err != nil {
		return out
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 8*1024*1024)
	for sc.Scan() {
		var r record
		if json.Unmarshal(sc.Bytes(), &r) == nil {
			for _, n := range r.Names {
				out[r.Entry+"\x00"+n] = true
			}
		}
	}
	return out
}

// Summary 是一次运行的结果。
type Summary struct {
	Entries, Leads, Reviewed, Cards int
	CostUSD                         float64
}

func (s Summary) String() string {
	msg := fmt.Sprintf("漏写审查：看了 %d 个条目，%d 个跨仓库的名字没讲清", s.Entries, s.Leads)
	if s.Reviewed > 0 {
		msg += fmt.Sprintf("，深审 %d 个条目，%d 张候选卡交给分诊", s.Reviewed, s.Cards)
	}
	if s.CostUSD > 0 {
		msg += fmt.Sprintf("，$%.4f", s.CostUSD)
	}
	return msg
}

// Run 审全部条目：线索 0 token；有没审过的新线索的条目，按新线索多的在前最多深审 maxEntries 个。
func Run(ws *core.Workspace, store *core.Store, ask audit.Asker, maxEntries int, out func(string)) (Summary, error) {
	related := func(e *core.Entry) string { return audit.Related(store, e) }
	var sum Summary
	done := seen(ws)
	type cand struct {
		e     *core.Entry
		fresh []string
	}
	var cands []cand
	for _, p := range store.PackDirs(false) {
		es, err := store.Entries(filepath.Base(p), false)
		if err != nil {
			continue
		}
		for _, e := range es {
			if len(e.Watched()) == 0 {
				continue
			}
			sum.Entries++
			r := audit.Entry(ws, e, audit.Options{Related: related(e)})
			var fresh []string
			for _, f := range r.Findings {
				if f.Cross {
					sum.Leads++
					if !done[e.ID+"\x00"+f.Name] {
						fresh = append(fresh, f.Name)
					}
				}
			}
			if len(fresh) > 0 {
				cands = append(cands, cand{e, fresh})
			}
		}
	}
	if ask == nil || maxEntries <= 0 {
		return sum, nil
	}
	sort.SliceStable(cands, func(i, j int) bool { return len(cands[i].fresh) > len(cands[j].fresh) })
	if len(cands) > maxEntries {
		cands = cands[:maxEntries]
	}
	d := distill.New(ws, store, nil)
	for _, c := range cands {
		if b := ws.Settings.Distill.MonthlyBudgetUSD; b > 0 && ws.Settings.Distill.OnBudgetExceeded != "warn" && distill.MonthSpent(ws, time.Now()) >= b {
			if out != nil {
				out(fmt.Sprintf("本月沉淀花费到了上限 $%.2f，漏写深审先不做", b))
			}
			break
		}
		r := audit.Entry(ws, c.e, audit.Options{Related: related(c.e), Deep: ask, DeepChars: 60000, Focus: c.fresh})
		sum.Reviewed++
		sum.CostUSD += r.CostUSD
		var items []distill.Item
		for _, f := range r.Findings {
			if f.Kind == "deep" {
				items = append(items, distill.Item{Claim: distill.Redact(f.Detail), Evidence: distill.Redact(f.Where), Target: c.e.ID,
					Confidence: "medium", Verdict: "new", Note: "漏写审查：条目锚定的多个仓库都用到、条目没讲清的名字"})
			}
		}
		rec := record{Time: ledger.UTC(), Entry: c.e.ID, Names: c.fresh, Claims: len(items), Cost: r.CostUSD}
		if len(items) > 0 {
			path, err := d.WriteCard(distill.Source{Kind: "audit", Key: c.e.ID, Label: "漏写审查：" + c.e.ID}, items)
			if err != nil {
				return sum, err
			}
			rec.Card = filepath.Base(path)
			sum.Cards++
		}
		ledger.Append(ws, Log, rec)
		ledger.Append(ws, "distill-log.jsonl", map[string]any{"time": ledger.UTC(), "source": "漏写审查 " + c.e.ID, "model": ws.Settings.Distill.Model,
			"items": len(items), "cost_usd": r.CostUSD})
		if out != nil {
			out(fmt.Sprintf("%s：追问 %v，%d 条说法", c.e.ID, c.fresh, len(items)))
		}
	}
	return sum, nil
}
