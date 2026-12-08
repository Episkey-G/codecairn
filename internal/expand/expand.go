// Package expand 用模型离线给条目扩写“用户可能怎么问”（doc2query），回放通过的才写进条目的 asks。
//
// 零模型路由只认字面：用户说“情报接口”，条目写的是“内网接口调用环境”，就对不上。这里在热路径之外
// 让便宜模型按条目内容写出用户口语里的问法，逐句检查：已经被别的条目稳稳接住的问法不要（会抢别人的题）；
// 加上之后各包 evals.md（和 holdout.md）的回放不能回退。写入时每条条目单独提交，git revert 即可撤回。
package expand

import (
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/distill"
	"github.com/Episkey-G/codecairn/internal/evals"
	"github.com/Episkey-G/codecairn/internal/gitx"
	"github.com/Episkey-G/codecairn/internal/index"
	"github.com/Episkey-G/codecairn/internal/ledger"
	"github.com/Episkey-G/codecairn/internal/match"
	"github.com/Episkey-G/codecairn/internal/rename"
)

// MaxAsks 是一条条目最多留几句问法。
const MaxAsks = 10

// Proposal 是给一条条目补的问法。
type Proposal struct {
	ID, Pack string
	Asks     []string // 通过检查、要写入的
	Dropped  []string // 没通过的，后面括号里是原因
	Cost     float64
	// evals.md 通过数，加之前 / 之后
	EvalBefore, EvalAfter int
}

const system = `你在给一个工程知识库做检索扩写。知识库按“提问里的字”匹配条目：用户的说法和条目里的词对不上时，条目就提示不出来。
给你一条条目，写出工程师在对话里真会这样问、而这条条目正好能回答的提问。要求：
- 10 到 14 句，简体中文口语，可以夹英文术语；每句 8 到 40 个字；
- 换着说法写：有人用业务叫法，有人用报错原文、告警标题、接口名、命令名，有人只描述现象；别都套用条目标题里的词；
- 只写这条条目真能回答的，不要泛泛的“怎么排查问题”；
- 不写具体 IP、密钥、人名、客户名。
只输出 JSON：{"asks": ["…", "…"]}`

var schema = map[string]any{"type": "object", "properties": map[string]any{
	"asks": map[string]any{"type": "array", "items": map[string]any{"type": "string"}}}, "required": []string{"asks"}}

// Targets 是要扩写的条目：指定了 id 就用指定的；否则挑还没有 asks 的，最多 max 条。
func Targets(store *core.Store, ids []string, max int) ([]*core.Entry, error) {
	if len(ids) > 0 {
		var out []*core.Entry
		for _, id := range ids {
			e, err := store.Find(id)
			if err != nil {
				return nil, err
			}
			out = append(out, e)
		}
		return out, nil
	}
	var out []*core.Entry
	for _, p := range store.PackDirs(true) {
		es, err := store.Entries(p, true)
		if err != nil {
			return nil, err
		}
		for _, e := range es {
			if len(e.Asks()) == 0 && e.S("status") != "draft" {
				out = append(out, e)
			}
		}
	}
	if max > 0 && len(out) > max {
		out = out[:max]
	}
	return out, nil
}

// Propose 给每条目标条目调一次模型，检查后返回提议，不改文件。
func Propose(ws *core.Workspace, store *core.Store, ask distill.Asker, targets []*core.Entry) ([]Proposal, error) {
	route := index.Refresh(ws)
	if route == nil || len(route.Entries) == 0 {
		route = index.LoadRoute(ws)
	}
	base := route.Entries
	evalBase, err := evals.Replay(ws, store, base, nil, "evals.md")
	if err != nil {
		return nil, err
	}
	passBase := evals.Passed(evalBase)
	holdBase, _ := evals.Replay(ws, store, base, nil, evals.Holdout)
	holdPass := evals.Passed(holdBase)
	cfg := ws.Settings.Route
	var out []Proposal
	for _, e := range targets {
		raw, u := ask(system, prompt(e), schema)
		p := Proposal{ID: e.ID, Pack: e.Pack, Cost: u.CostUSD, EvalBefore: len(passBase), EvalAfter: len(passBase)}
		have := map[string]bool{}
		for _, a := range e.Asks() {
			have[norm(a)] = true
		}
		for _, q := range asList(raw["asks"]) {
			q = strings.Join(strings.Fields(q), " ")
			n := []rune(q)
			switch {
			case len(n) < 6 || len(n) > 60:
				p.Dropped = append(p.Dropped, q+"（长度不合适）")
				continue
			case have[norm(q)]:
				continue
			}
			// 不扩写时就已经被别的条目稳稳接住（第一名不是它、分数过线），留着会抢别人的题
			if hs := match.FindText(base, q, cfg.TopK, cfg.MinScore, cfg.RelToTop); len(hs) > 0 && hs[0].Entry.ID != e.ID {
				p.Dropped = append(p.Dropped, q+"（已经路由到 "+hs[0].Entry.ID+"）")
				continue
			}
			have[norm(q)] = true
			p.Asks = append(p.Asks, q)
			if len(p.Asks)+len(e.Asks()) >= MaxAsks {
				break
			}
		}
		if len(p.Asks) == 0 {
			out = append(out, p)
			continue
		}
		// 回放：加上之后 evals.md 原来通过的必须仍然通过；holdout 只看不作条件，但回退了也不要
		trial := with(base, e.ID, p.Asks)
		after, err := evals.Replay(ws, store, trial, nil, "evals.md")
		if err != nil {
			return nil, err
		}
		pa := evals.Passed(after)
		p.EvalAfter = len(pa)
		hold, _ := evals.Replay(ws, store, trial, nil, evals.Holdout)
		ha := evals.Passed(hold)
		if lost := missing(passBase, pa); len(lost) > 0 {
			p.Dropped = append(p.Dropped, fmt.Sprintf("（整组没写：evals.md 回放回退 %s）", strings.Join(lost, "、")))
			p.Asks = nil
		} else if lost := missing(holdPass, ha); len(lost) > 0 {
			p.Dropped = append(p.Dropped, fmt.Sprintf("（整组没写：holdout.md 回放回退 %s）", strings.Join(lost, "、")))
			p.Asks = nil
		}
		out = append(out, p)
	}
	return out, nil
}

func prompt(e *core.Entry) string {
	body := []rune(e.Body())
	if len(body) > 3000 {
		body = append(body[:3000], []rune("\n…（后略）")...)
	}
	return fmt.Sprintf("条目 id：%s\n标题：%s\n已有触发词：%s\n已有现象：%s\n正文：\n%s",
		e.ID, e.Title(), strings.Join(e.Triggers(), "、"), strings.Join(e.Symptoms(), "；"), string(body))
}

func with(base []*match.Entry, id string, asks []string) []*match.Entry {
	out := make([]*match.Entry, len(base))
	for i, e := range base {
		c := *e
		if e.ID == id {
			c.Symptoms = append(append([]string(nil), e.Symptoms...), asks...)
		}
		out[i] = &c
	}
	return out
}

func missing(before, after map[string]bool) []string {
	var out []string
	for k := range before {
		if !after[k] {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

func norm(s string) string { return strings.Join(strings.Fields(match.Norm(s)), "") }

func asList(v any) []string {
	xs, _ := v.([]any)
	var out []string
	for _, x := range xs {
		if s, ok := x.(string); ok && strings.TrimSpace(s) != "" {
			out = append(out, strings.TrimSpace(s))
		}
	}
	return out
}

// Apply 把问法写进条目的 asks，记进 log.md；知识库是 git 仓库时单独提交一次（git revert 撤回）。
// 条目有没提交的改动时不写。
func Apply(ws *core.Workspace, store *core.Store, p Proposal) (commit, skipped string, err error) {
	if len(p.Asks) == 0 {
		return "", "没有通过检查的问法", nil
	}
	e, err := store.Find(p.ID)
	if err != nil {
		return "", "", err
	}
	root := ws.Root
	isGit := gitx.IsRepo(root) && gitx.TopLevel(root) != ""
	if isGit && strings.TrimSpace(gitx.Run(root, "status", "--porcelain", "--", e.Path).Stdout) != "" {
		return "", "条目有没提交的改动，先提交再 expand", nil
	}
	data, err := os.ReadFile(e.Path)
	if err != nil {
		return "", "", err
	}
	text := rename.SetFront(string(data), "asks", rename.FlowList(append(e.Asks(), p.Asks...)))
	if text == string(data) {
		return "", "frontmatter 写不进去（文件开头不是 ---）", nil
	}
	if err := os.WriteFile(e.Path, []byte(text), 0o644); err != nil {
		return "", "", err
	}
	// 写完读回来：frontmatter 坏了（读不出来，或问法数对不上）就恢复原文件，不提交
	want := len(e.Asks()) + len(p.Asks)
	if e2, err := store.Find(p.ID); err != nil || len(e2.Asks()) != want {
		_ = os.WriteFile(e.Path, data, 0o644)
		return "", "写入后 frontmatter 读不回来，已恢复原文件", nil
	}
	index.Refresh(ws)
	ledger.Journal(ws, "", "expand", e.ID, "", fmt.Sprintf("模型扩写问法 %d 句，evals.md 回放 %d → %d 没有回退：%s",
		len(p.Asks), p.EvalBefore, p.EvalAfter, strings.Join(p.Asks, "；")))
	if !isGit {
		return "", "", nil
	}
	files := []string{e.Path}
	if lf := ws.Settings.LogFile; lf != "" && lf != "-" {
		files = append(files, ws.Path(lf))
	}
	msg := fmt.Sprintf("expand: %s 补问法 %d 句", e.ID, len(p.Asks))
	if gitx.Run(root, append([]string{"add", "--"}, files...)...).OK() &&
		gitx.Run(root, append([]string{"commit", "-q", "--no-verify", "-m", msg, "--"}, files...)...).OK() {
		return strings.TrimSpace(gitx.Run(root, "rev-parse", "--short=12", "HEAD").Stdout), "", nil
	}
	return "（已写入，但 git 提交失败：改动留在工作区，看过 git status 后自己提交）", "", nil
}
