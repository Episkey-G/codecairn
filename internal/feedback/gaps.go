package feedback

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/distill"
	"github.com/Episkey-G/codecairn/internal/gaps"
	"github.com/Episkey-G/codecairn/internal/ledger"
)

const gapSys = `几个编码会话里问过相近的问题，知识库里没有对应的条目。给你这些提问，以及提问之后的会话记录（【用户】【助手】【工具】）。判断：
- chat：不是在问以后还会用到的知识：让 Agent 继续干活、汇报进度、确认、闲聊，或者只和当次任务有关；
- none：是在问以后还会用到的知识，但会话里没有得到有依据的答案；
- found：会话里得到了答案。items 写答案：claim 写成可以直接放进知识库的一句话（写清主体，URL、命令、字段名逐字照抄），
  evidence 写会话里的依据（命令、文件路径、输出或用户原话，尽量原文）。
只写会话里有明确依据的，不要猜；只和当次任务有关的细节（具体单号、临时文件、某次的数字）、口令和密钥不要写。最多 3 条。
拿不准是不是在问知识时答 chat。reason 用中文写一句。只输出 JSON。`

var gapSchema = map[string]any{"type": "object", "properties": map[string]any{
	"verdict": map[string]any{"type": "string", "enum": []string{gaps.ReviewChat, gaps.ReviewNone, gaps.ReviewFound}},
	"items": map[string]any{"type": "array", "items": map[string]any{"type": "object", "properties": map[string]any{
		"claim": map[string]any{"type": "string"}, "evidence": map[string]any{"type": "string"}}, "required": []string{"claim", "evidence"}}},
	"reason": map[string]any{"type": "string"}}, "required": []string{"verdict", "reason"}}

// GapSummary 是一次看缺口的结果。
type GapSummary struct {
	Chat, None, Found int
	CostUSD           float64
}

func (s GapSummary) String() string {
	return fmt.Sprintf("知识缺口：看了 %d 类，%d 类有答案、写成候选交给分诊，%d 类会话里也没有答案，%d 类不是在问知识，$%.4f",
		s.Chat+s.None+s.Found, s.Found, s.None, s.Chat, s.CostUSD)
}

// ReviewGaps 让模型看反复被问、没有条目的提问：不是在问知识的以后不再列出；会话里有答案的写成候选卡（目标 new），
// 由分诊对照代码核实后并入已有条目、新建条目或草稿。每类只看一次；没找到答案的，有新会话再问时重看。
func ReviewGaps(ws *core.Workspace, store *core.Store, ask Asker, out func(string)) (GapSummary, error) {
	var sum GapSummary
	caps := captures(ws)
	d := distill.New(ws, store, nil)
	for _, g := range gaps.Build(ws, time.Now(), gaps.Options{}).Missing {
		if !g.Due() {
			continue
		}
		if overMonth(ws) {
			out("本月沉淀花费到了上限，知识缺口先不看")
			break
		}
		// 最近 3 个会话里，提问之后的那一段
		var logs []string
		source := ""
		seen := map[string]bool{}
		for i := len(g.Asked) - 1; i >= 0 && len(logs) < 3; i-- {
			a := g.Asked[i]
			c, ok := caps[a.SessionID]
			if !ok || seen[a.SessionID] {
				continue
			}
			seen[a.SessionID] = true
			// 提问写进会话记录的时间可能比 hook 记的早几秒
			if text := distill.TranscriptWindow(c.TranscriptPath, 8000, a.T.Add(-time.Minute), a.T.Add(gaps.OpenWindow)); text != "" {
				logs = append(logs, text)
				if source == "" {
					source = a.SessionID
				}
			}
		}
		prompt := "提问：\n- " + strings.Join(g.Questions, "\n- ") + "\n\n会话记录：\n" + strings.Join(logs, "\n----\n")
		res, cost := ask(gapSys, distill.Redact(prompt), gapSchema)
		sum.CostUSD += cost
		if res == nil {
			out(fmt.Sprintf("缺口 %s：模型调用失败，下次再看", g.Key))
			continue
		}
		rec := gaps.Review{Time: ledger.UTC(), Keys: g.Keys(), Sessions: g.Sessions, Verdict: str(res, "verdict"),
			Reason: distill.Redact(str(res, "reason")), CostUSD: cost}
		var items []distill.Item
		if rec.Verdict == gaps.ReviewFound {
			list, _ := res["items"].([]any)
			for _, x := range list {
				m, _ := x.(map[string]any)
				claim, evidence := strings.TrimSpace(distill.Redact(str(m, "claim"))), strings.TrimSpace(distill.Redact(str(m, "evidence")))
				if claim != "" && evidence != "" && len(items) < 3 {
					items = append(items, distill.Item{Claim: claim, Evidence: evidence, Target: "new", Confidence: "medium", Verdict: "new",
						Note: fmt.Sprintf("%d 个会话问过：%s", g.Sessions, core.Head(distill.Redact(g.Questions[0]), 60))})
				}
			}
			if len(items) == 0 {
				rec.Verdict = gaps.ReviewNone
			}
		}
		switch rec.Verdict {
		case gaps.ReviewFound:
			sum.Found++
			path, err := d.WriteCard(distill.Source{Kind: "gap", Key: source, Label: "知识缺口 " + g.Key}, items)
			if err != nil {
				return sum, err
			}
			rec.Card = filepath.Base(path)
		case gaps.ReviewNone:
			sum.None++
		default:
			rec.Verdict = gaps.ReviewChat
			sum.Chat++
		}
		ledger.Append(ws, gaps.ReviewLog, rec)
		ledger.Append(ws, "distill-log.jsonl", map[string]any{"time": ledger.UTC(), "source": "知识缺口 " + g.Key,
			"model": ws.Settings.Distill.Model, "items": len(items), "cost_usd": cost})
		out(fmt.Sprintf("缺口 %s “%s” → %s：%s", g.Key, core.Head(g.Questions[0], 40), rec.Verdict, core.Head(rec.Reason, 100)))
	}
	return sum, nil
}

// overMonth 是这个月的沉淀花费到了上限、而且到上限要停。
func overMonth(ws *core.Workspace) bool {
	cfg := ws.Settings.Distill
	return cfg.MonthlyBudgetUSD > 0 && cfg.OnBudgetExceeded != "warn" && distill.MonthSpent(ws, time.Now()) >= cfg.MonthlyBudgetUSD
}
