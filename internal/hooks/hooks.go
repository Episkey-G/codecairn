// Package hooks 处理 hook 事件：事件 → 要注入的文本（或空）。
//
// 热路径（prompt、tool）：只读预编译的 route.json 和 freshness.json，不跑 git、不调模型。
// session 是例外：它在异步 hook 里跑 git fetch 和增量巡检，不在热路径上。
// 任何错误都不能挡住用户的会话（fail-open）；失败原因记进账本 hook-errors.jsonl。
package hooks

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Episkey-G/codecairn/internal/agent"
	"github.com/Episkey-G/codecairn/internal/claim"
	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/fresh"
	"github.com/Episkey-G/codecairn/internal/index"
	"github.com/Episkey-G/codecairn/internal/ledger"
	"github.com/Episkey-G/codecairn/internal/match"
	"github.com/Episkey-G/codecairn/internal/render"
)

func onPrompt(ws *core.Workspace, ev *agent.Event) string {
	out := prompt(ws, ev, false)
	if c := changedNote(ws, ev.SessionID); c != "" {
		if out == "" {
			out = c
		} else {
			out += "\n\n" + c
		}
	}
	if s := steerOnce(ws, ev); s != "" {
		if out == "" {
			return s
		}
		return out + "\n\n" + s
	}
	return out
}

// changedKey 标记“条目在这个状态下已经告诉过 Agent”：锚定仓库又多了提交，key 就变了，会再说一次。
func changedKey(id string, st fresh.EntryStatus) string {
	var parts []string
	for _, a := range st.Anchors {
		if a.Commits > 0 {
			parts = append(parts, fmt.Sprintf("%s=%d", a.Repo, a.Commits))
		}
	}
	sort.Strings(parts)
	return "changed:" + id + ":" + strings.Join(parts, ",")
}

// markChanged 把这次提示里已经带着“有提交没复核”的条目记下，changedNote 就不会再重复说。
func markChanged(ws *core.Workspace, sessionID string, items []render.Item, statuses map[string]fresh.EntryStatus) {
	var keys []string
	for _, it := range items {
		if st, ok := statuses[it.Entry.ID]; ok && st.Status == fresh.Changed {
			keys = append(keys, changedKey(it.Entry.ID, st))
		}
	}
	if len(keys) > 0 {
		ledger.SeenFilter(ws, sessionID, keys)
	}
}

// changedNote 是长会话里的补救：条目只在第一次命中时提示一次，之后会话巡检（或每日巡检）发现
// 它依据的代码有了新提交，Agent 却还在照旧说法干活。这里对本会话提示过的条目，状态新变成 CHANGED 时说一次。
func changedNote(ws *core.Workspace, sessionID string) string {
	if sessionID == "" {
		return ""
	}
	statuses := fresh.LoadStatus(ws).Entries
	ids := map[string]bool{}
	for k := range ledger.Seen(ws, sessionID) {
		id := strings.TrimSuffix(k, "@edit")
		if st, ok := statuses[id]; ok && st.Status == fresh.Changed {
			ids[id] = true
		}
	}
	if len(ids) == 0 {
		return ""
	}
	var keys []string
	byKey := map[string]string{}
	for id := range ids {
		k := changedKey(id, statuses[id])
		keys = append(keys, k)
		byKey[k] = id
	}
	sort.Strings(keys)
	var lines []string
	for _, k := range ledger.SeenFilter(ws, sessionID, keys) {
		id := byKey[k]
		var repos []string
		for _, a := range statuses[id].Anchors {
			if a.Commits > 0 {
				repos = append(repos, fmt.Sprintf("%s %d 个提交", a.Repo, a.Commits))
			}
		}
		lines = append(lines, fmt.Sprintf("- `%s`：%s", id, strings.Join(repos, "、")))
	}
	if len(lines) == 0 {
		return ""
	}
	return "知识包提醒：本会话前面用过的条目，它依据的代码刚有新提交，条目还没复核，前面照它得出的结论可能要重看：\n" +
		strings.Join(lines, "\n") + "\n继续依赖它之前先跑 `codecairn check <id>` 读 diff；条目受影响就先改条目，再 `codecairn stamp <id> --note \"…\"`。"
}

// steerOnce 是这个会话第一次提问时附上的引导语（route.steer: off 关闭）。每个会话只给一次：
// 进了对话历史以后，后面每一轮都在缓存里，几乎不再花钱。没有会话 id 时不给，免得每轮重复。
func steerOnce(ws *core.Workspace, ev *agent.Event) string {
	if ws.Settings.Route.Steer == "off" || ev.SessionID == "" || !inRepos(ws, ev.Cwd) {
		return ""
	}
	if len(ledger.SeenFilter(ws, ev.SessionID, []string{"steer"})) == 0 {
		return ""
	}
	text := steerText(ws)
	ledger.LogRoute(ws, "steer", ev.SessionID, ev.Cwd, nil, map[string]any{"chars": utf8.RuneCountInString(text)})
	return text
}

// inRepos 是 cwd 在不在这个知识库登记的某个仓库里，或者是装着这些仓库的项目根目录（和条目的作用域一样算）：
// 别的目录里的会话不归它管，不加引导语。
func inRepos(ws *core.Workspace, cwd string) bool {
	if cwd == "" {
		return false
	}
	c := core.RealPath(cwd)
	for _, p := range realRepos(ws.Repos) {
		if match.NearRepo(c, p) {
			return true
		}
	}
	return false
}

// steerText 是要附上的引导语：route.steer_file 有效时用它，否则用默认文本。
func steerText(ws *core.Workspace) string {
	f := ws.Settings.Route.SteerFile
	if f == "" {
		return render.DefaultSteer
	}
	p := core.ExpandUser(f)
	if !filepath.IsAbs(p) {
		p = filepath.Join(ws.Root, p)
	}
	b, err := os.ReadFile(p)
	t := strings.TrimSpace(string(b))
	switch {
	case err != nil:
		ledger.Append(ws, "hook-errors.jsonl", map[string]any{"time": ledger.UTC(), "kind": "steer", "error": "读不了 route.steer_file：" + err.Error()})
	case t == "" || len(b) > render.SteerMaxBytes || !utf8.Valid(b):
		ledger.Append(ws, "hook-errors.jsonl", map[string]any{"time": ledger.UTC(), "kind": "steer", "error": fmt.Sprintf("route.steer_file 要是非空 UTF-8、不超过 %d 字节：%s", render.SteerMaxBytes, f)})
	default:
		return t
	}
	return render.DefaultSteer
}

// Preview 是这句话在 cwd 下会注入的提示，和真实 hook 的文字一样，但不记日志、不按会话去重：
// 对照测试（codecairn ab）拿它给“有知识库”组生成提示。
func Preview(ws *core.Workspace, text, cwd string) string {
	return prompt(ws, &agent.Event{Text: text, Cwd: cwd}, true)
}

// prompt 生成提问的提示；dry 时没有副作用（不写 route-log、不记已提示过）。
func prompt(ws *core.Workspace, ev *agent.Event, dry bool) string {
	if len([]rune(strings.TrimSpace(ev.Text))) < 4 {
		return ""
	}
	cfg := ws.Settings.Route
	route := index.LoadRoute(ws)
	inScope, outScope := match.SplitByScope(route.Entries, realOrEmpty(ev.Cwd), realRepos(ws.Repos))
	hits := match.FindText(inScope, ev.Text, cfg.TopK, cfg.MinScore, cfg.RelToTop)
	q := promptText(ws, ev.Text)
	via := ""
	if len(hits) == 0 {
		// 字面没命中：按关键词相近程度再找一次，只给本会话还没提示过的条目
		hits, via = fallback(ws, ev, inScope, dry)
	}
	// 范围外（锚定的仓库不含当前目录）本来会命中的条目不注入，只记进 route-log，界面上可以检查有没有误伤。
	var blocked map[string]float64
	for _, h := range match.FindText(outScope, ev.Text, cfg.TopK, cfg.MinScore, cfg.RelToTop) {
		if blocked == nil {
			blocked = map[string]float64{}
		}
		blocked[h.Entry.ID] = round1(h.Score)
	}
	if len(hits) == 0 {
		// 没命中也记一行（只在本机 state 里）：反复被问、却没有知识的提问就是知识缺口（codecairn gaps），
		// 之后 Agent 自己打开了哪条条目，就说明那条该补触发词（codecairn tune）。route.log_prompts: off 关掉。
		extra := map[string]any{"scores": map[string]float64{}, "skipped_seen": 0}
		if q != "" {
			extra["miss"], extra["q"] = true, q
		}
		out := ""
		if ws.Settings.Route.CatalogOnMiss != "off" && ev.Cwd != "" {
			if packs, cat := catalog(ws, ev.SessionID, route.Entries, realOrEmpty(ev.Cwd), ev.Text, dry); cat != "" {
				extra["catalog"], out = packs, cat
				extra["chars"] = utf8.RuneCountInString(out)
			}
		}
		if !dry && (blocked != nil || extra["miss"] != nil) {
			ledger.LogRoute(ws, "prompt", ev.SessionID, ev.Cwd, nil, withBlocked(extra, blocked))
		}
		return out
	}
	ids := make([]string, len(hits))
	for i, h := range hits {
		ids[i] = h.Entry.ID
	}
	newIDs := toSet(ids)
	if !dry {
		newIDs = toSet(ledger.SeenFilter(ws, ev.SessionID, ids))
	}
	var items []render.Item
	scores := map[string]float64{}
	for _, h := range hits {
		scores[h.Entry.ID] = round1(h.Score)
		if newIDs[h.Entry.ID] {
			why := h.Why
			if len(why) > 2 {
				why = why[:2]
			}
			items = append(items, render.Item{Entry: h.Entry, Note: strings.Join(why, "；")})
		}
	}
	extra := map[string]any{"scores": scores, "skipped_seen": len(hits) - len(items)}
	if q != "" {
		extra["q"] = q // 命中时也记原文：eval harvest 从真实提问里抽评测题
	}
	lead := "按你这句话匹配到"
	if via != "" {
		// 字面没命中（gaps、tune 照样把它当没命中的提问）；via 说明是怎么找到的
		extra["via"] = via
		if q != "" {
			extra["miss"] = true
		}
		lead = viaLead[via]
	}
	out := ""
	if len(items) > 0 {
		statuses := fresh.LoadStatus(ws).Entries
		out = withLag(render.Hint(items, lead, statuses, cfg.HintLimit, ""), lagNote(ws, items))
		extra["chars"] = utf8.RuneCountInString(out)
		if !dry {
			markChanged(ws, ev.SessionID, items, statuses)
		}
	}
	if !dry {
		ledger.LogRoute(ws, "prompt", ev.SessionID, ev.Cwd, itemIDs(items), withBlocked(extra, blocked))
	}
	return out
}

// lagMin 是本机检出落后远端多少个提交才提醒：少量落后不影响条目里说的位置。
const lagMin = 20

// lagMax 是落后说明里最多提几个仓库：回归测试里一句话列 5 个仓库、每个带命令，把条目和速览挤出了提示。
const lagMax = 2

// lagNote 在最靠前的命中条目锚定的仓库本机检出明显落后远端主分支时，给一句说明：条目按远端写，
// 和本地代码对不上时多半是本地旧。数字来自巡检记下的 repo-lag.json，不跑 git。
func lagNote(ws *core.Workspace, items []render.Item) string {
	if len(items) == 0 || ws.Settings.Route.LagNote != "on" {
		return ""
	}
	lag := fresh.LoadLag(ws)
	if len(lag) == 0 {
		return ""
	}
	type r struct {
		name string
		l    fresh.RepoLag
	}
	seen := map[string]bool{}
	var rs []r
	for _, cp := range items[0].Entry.CodePaths {
		l, ok := lag[cp.Repo]
		if !ok || seen[cp.Repo] || l.Behind < lagMin {
			continue
		}
		seen[cp.Repo] = true
		rs = append(rs, r{cp.Repo, l})
	}
	if len(rs) == 0 {
		return ""
	}
	sort.Slice(rs, func(i, j int) bool { return rs[i].l.Behind > rs[j].l.Behind })
	if len(rs) > lagMax {
		rs = rs[:lagMax]
	}
	var parts []string
	for _, x := range rs {
		parts = append(parts, fmt.Sprintf("`%s` 落后 %s %d 个提交", x.name, x.l.Branch, x.l.Behind))
	}
	return "本机检出比远端旧（" + strings.Join(parts, "、") + "）：条目按远端核实，和本地代码对不上多半是本地没更新，看远端用 `git -C <仓库> show " + rs[0].l.Branch + ":<文件>`；看不了远端时按条目回答，注明和本地哪里不同。"
}

// withLag 把落后说明接在提示后面：单独一行，不占条目和速览的字数。
func withLag(hint, lag string) string {
	if hint == "" || lag == "" {
		return hint
	}
	return hint + "\n" + lag
}

// catalogMax 是没命中时给出的目录最多列几条。对照测试里整包 19 条的目录让模型多读了 4 条不相关的条目，
// 但目录也确实救回了说法不同的提问（“日志详情页打不开”找到条目，38 步降到 5 步），所以不按字面删条目，
// 只按和提问字面相近的程度排序、少列几条，并要求最多读一两条。
const catalogMax = 12

// looseOverlap 是提问和条目（标题、触发词、问法、速览）共有的字二元组个数：比路由打分宽松得多，
// 只用来给目录排序、去掉完全不沾边的。
func looseOverlap(e *match.Entry, textBi map[string]bool) int {
	eb := match.Bigrams(e.Title + " " + strings.Join(e.Triggers, " ") + " " + strings.Join(e.Symptoms, " ") + " " + e.Gist)
	n := 0
	for k := range eb {
		if textBi[k] {
			n++
		}
	}
	return n
}

// catalog 是提问没命中时给 Agent 的条目目录：只列“当前目录落在它锚定的仓库里”的包，
// 每个会话每个包只给一次。零模型的匹配只认字面说法，说法不同（“情报接口”对“内网接口调用环境”）
// 就交给正在干活的模型自己从目录里挑。返回给了哪些包和要注入的文字。
func catalog(ws *core.Workspace, sessionID string, entries []*match.Entry, cwd, text string, dry bool) ([]string, string) {
	repos := realRepos(ws.Repos)
	// 当前目录在包锚定的某个仓库里，或者是装着这些仓库的项目根目录
	anchored := map[string]bool{}
	for _, e := range entries {
		if len(e.CodePaths) > 0 && e.Scope != "global" && match.InScope(e, cwd, repos) {
			anchored[e.Pack] = true
		}
	}
	var keys []string
	for p := range anchored {
		keys = append(keys, "catalog:"+p)
	}
	sort.Strings(keys)
	var packs []string
	if !dry {
		keys = ledger.SeenFilter(ws, sessionID, keys)
	}
	for _, k := range keys {
		packs = append(packs, strings.TrimPrefix(k, "catalog:"))
	}
	if len(packs) == 0 {
		return nil, ""
	}
	textBi := match.Bigrams(text)
	type cand struct {
		e *match.Entry
		n int
	}
	inPack := map[string]bool{}
	for _, p := range packs {
		inPack[p] = true
	}
	var cs []cand
	for _, e := range entries {
		if !inPack[e.Pack] {
			continue
		}
		cs = append(cs, cand{e, looseOverlap(e, textBi)})
	}
	sort.SliceStable(cs, func(i, j int) bool { return cs[i].n > cs[j].n })
	more := 0
	if len(cs) > catalogMax {
		more = len(cs) - catalogMax
		cs = cs[:catalogMax]
	}
	lines := []string{"知识包目录（你这句话没有按字面匹配到条目；下面是当前项目相关的条目，和你这句话字面越近越靠前，本会话只列一次）："}
	for _, c := range cs {
		lines = append(lines, fmt.Sprintf("- skill `%s` 的 `%s`：%s", c.e.Pack, c.e.ID, c.e.Title))
	}
	if more > 0 {
		lines = append(lines, fmt.Sprintf("（还有 %d 条，见各包 SKILL.md 的目录）", more))
	}
	lines = append(lines, "条目在 references/<id>.md。只有某条标题就是你要做的事（说法不同也算）时才读，最多读一两条；都不像就忽略，照常干活。")
	return packs, strings.Join(lines, "\n")
}

// promptText 是提问要记下的文字：斜杠命令、系统注入的内容、太短的闲聊不记，最多 200 字。
func promptText(ws *core.Workspace, text string) string {
	if ws.Settings.Route.LogPrompts == "off" {
		return ""
	}
	t := strings.TrimSpace(text)
	if strings.HasPrefix(t, "/") || strings.HasPrefix(t, "<") || len(match.Bigrams(t)) < 3 {
		return ""
	}
	t = strings.Join(strings.Fields(t), " ")
	return core.Head(t, 200)
}

// recordOpens 记下 Agent 打开了哪些条目（Read/Edit 条目文件，或命令里出现条目路径），
// report 用它算“提示之后有没有真的去读”，以及“没提示、自己读了”（路由漏掉的）。
func recordOpens(ws *core.Workspace, ev *agent.Event, entries []*match.Entry) {
	ledger.MarkOnce(ws, ledger.OpensTrackedSince) // 从这一刻起的提示才能判断有没有被打开
	known := map[string]bool{}
	for _, e := range entries {
		known[e.Pack+"/"+e.ID] = true
	}
	found := map[string]bool{}
	var ids []string
	add := func(pack, id string) {
		if known[pack+"/"+id] && !found[id] {
			found[id] = true
			ids = append(ids, id)
		}
	}
	packs := core.RealPath(ws.PacksDir()) + string(filepath.Separator)
	for _, f := range ev.Files {
		if ev.Cwd != "" && !filepath.IsAbs(f) {
			f = filepath.Join(ev.Cwd, f)
		}
		if p := core.RealPath(f); strings.HasPrefix(p, packs) {
			parts := strings.Split(strings.TrimPrefix(p, packs), string(filepath.Separator))
			if len(parts) == 3 && parts[1] == ws.Settings.EntriesDir && strings.HasSuffix(parts[2], ".md") {
				add(parts[0], strings.TrimSuffix(parts[2], ".md"))
			}
		}
	}
	if ev.Text != "" {
		for _, m := range entryPathRe(ws).FindAllStringSubmatch(ev.Text, -1) {
			add(m[1], m[2])
		}
		// 先 cd 进包或条目目录、再只写文件名的命令（cd …/skills/x/references; grep … a.md b.md）
		for _, m := range cdRe.FindAllStringSubmatch(ev.Text, -1) {
			dir := m[2]
			if ev.Cwd != "" && !filepath.IsAbs(dir) && !strings.HasPrefix(dir, "~") {
				dir = filepath.Join(ev.Cwd, dir)
			}
			p := core.RealPath(dir) + string(filepath.Separator)
			if !strings.HasPrefix(p, packs) {
				continue
			}
			parts := strings.Split(strings.Trim(strings.TrimPrefix(p, packs), string(filepath.Separator)), string(filepath.Separator))
			prefix := ""
			switch {
			case len(parts) == 2 && parts[1] == ws.Settings.EntriesDir:
			case len(parts) == 1 && parts[0] != "":
				prefix = regexp.QuoteMeta(ws.Settings.EntriesDir) + "/"
			default:
				continue
			}
			rx := regexp.MustCompile(`(?:^|[\s'"=])` + prefix + `([A-Za-z0-9_.-]+)\.md\b`)
			for _, f := range rx.FindAllStringSubmatch(ev.Text, -1) {
				add(parts[0], f[1])
			}
		}
	}
	if len(ids) > 0 {
		ledger.LogRoute(ws, "open", ev.SessionID, ev.Cwd, ids, map[string]any{"tool": ev.Tool})
	}
}

// cdRe 认出命令里的 cd 目标（可带引号）。
var cdRe = regexp.MustCompile(`(?:^|[;&|(\n]|\s)cd\s+(["']?)([^\s;&|"')]+)(["']?)`)

var entryPathCache = map[string]*regexp.Regexp{}

func entryPathRe(ws *core.Workspace) *regexp.Regexp {
	d := ws.Settings.EntriesDir
	if rx, ok := entryPathCache[d]; ok {
		return rx
	}
	rx := regexp.MustCompile(`(?:packs|skills)/([A-Za-z0-9_.-]+)/` + regexp.QuoteMeta(d) + `/([A-Za-z0-9_.-]+)\.md`)
	entryPathCache[d] = rx
	return rx
}

func onTool(ws *core.Workspace, ev *agent.Event) string {
	if ev.Text == "" && len(ev.Files) == 0 {
		return ""
	}
	entries := index.LoadRoute(ws).Entries
	recordOpens(ws, ev, entries)
	var hits []match.PathHit
	if len(ev.Files) > 0 {
		files := make([]string, len(ev.Files))
		for i, f := range ev.Files {
			if ev.Cwd != "" && !filepath.IsAbs(f) {
				f = filepath.Join(ev.Cwd, f)
			}
			files[i] = f
		}
		hits = match.FindFiles(entries, files, ws.Repos)
		if len(hits) == 0 && ev.Text != "" {
			hits = match.FindPathsInText(entries, ev.Text, ev.Cwd)
		}
	} else {
		hits = match.FindPathsInText(entries, ev.Text, ev.Cwd)
	}
	if len(hits) == 0 {
		return ""
	}
	editing := agent.EditTools[ev.Tool] && len(ev.Files) > 0
	// 读和改分开去重：先读后改是常态，改的时候还要再提示一次（带上 brief/review 的用法）
	key := func(id string) string {
		if editing {
			return id + "@edit"
		}
		return id
	}
	keys := make([]string, len(hits))
	for i, h := range hits {
		keys[i] = key(h.Entry.ID)
	}
	newKeys := toSet(ledger.SeenFilter(ws, ev.SessionID, keys))
	var freshHits []match.PathHit
	for _, h := range hits {
		if newKeys[key(h.Entry.ID)] && len(freshHits) < 3 {
			freshHits = append(freshHits, h)
		}
	}
	label := "命令里涉及 "
	if editing {
		label = "要改的文件 "
	} else if len(ev.Files) > 0 {
		label = "涉及文件 "
	}
	items := make([]render.Item, len(freshHits))
	for i, h := range freshHits {
		items[i] = render.Item{Entry: h.Entry, Note: label + h.Where}
	}
	logExtra := map[string]any{"tool": ev.Tool, "skipped_seen": len(hits) - len(items)}
	out := ""
	if len(items) > 0 {
		extra, reason := "", "你刚查看的代码"
		if editing {
			reason = "你要改的代码"
			// brief / review 的用法每个会话说一次就够：之后每次改文件都重复，只是在上下文里多占字数
			if len(ledger.SeenFilter(ws, ev.SessionID, []string{"devfooter"})) > 0 {
				extra = render.DevFooter(freshHits[0].Where)
			}
		}
		statuses := fresh.LoadStatus(ws).Entries
		out = withLag(render.Hint(items, reason, statuses, ws.Settings.Route.HintLimit, extra), lagNote(ws, items))
		markChanged(ws, ev.SessionID, items, statuses)
		logExtra["chars"] = utf8.RuneCountInString(out)
	}
	ledger.LogRoute(ws, "tool", ev.SessionID, ev.Cwd, itemIDs(items), logExtra)
	return out
}

// distilling 表示当前是沉淀调用的模型会话，它的结束不算新内容。
func distilling() bool { return os.Getenv("CODECAIRN_DISTILL") != "" || os.Getenv("KB_DISTILL") != "" }

// onStop 只记录“这个会话有新内容”，不调模型；每日 distill 再去读会话记录。
func onStop(ws *core.Workspace, ev *agent.Event) string {
	if distilling() {
		return ""
	}
	if tp, _ := ev.Raw["transcript_path"].(string); tp != "" {
		ledger.Append(ws, "capture.jsonl", struct {
			Time           string `json:"time"`
			SessionID      string `json:"session_id"`
			Cwd            string `json:"cwd"`
			TranscriptPath string `json:"transcript_path"`
		}{ledger.UTC(), ev.SessionID, ev.Cwd, tp})
	}
	return ""
}

// onSession 是会话开始时的后台增量巡检（异步 hook，不注入内容）：只看当前项目相关的仓库，
// 同一仓库最近拉过就不再拉，结果合并进 freshness.json，这个会话后面的提示就是最新状态。
// source=compact 时也清一次已提示记录（见 onCompact），兼容只配了这个异步 hook 的旧配置。
func onSession(ws *core.Workspace, ev *agent.Event) string {
	src, _ := ev.Raw["source"].(string)
	if src == "compact" {
		ledger.ResetSeen(ws, ev.SessionID)
	}
	res, err := fresh.SessionCheck(ws, &core.Store{WS: ws}, ev.Cwd, ws.Settings.Fresh.SessionFetchMinutes, time.Now())
	rec := map[string]any{"time": ledger.UTC(), "session_id": ev.SessionID, "cwd": ev.Cwd}
	if src != "" {
		rec["source"] = src
	}
	if res != nil {
		rec["repos"], rec["fetched"], rec["skipped"], rec["entries"], rec["reason"] = res.Repos, res.Fetched, res.Skipped, res.Entries, res.Reason
	}
	if err != nil {
		rec["error"] = err.Error()
	}
	ledger.Append(ws, "session-check.jsonl", rec)
	return ""
}

// onCompact 是会话压缩后的同步 hook：清掉这个会话的已提示记录。压缩摘要不保留条目正文，
// 同一条目要能再提示一次。必须同步执行，否则下一次提问可能赶在清理之前，提示照样被去重跳过。
// 不是压缩（插件里每次 SessionStart 都会调用）时什么也不做。
func onCompact(ws *core.Workspace, ev *agent.Event) string {
	if src, _ := ev.Raw["source"].(string); src == "compact" {
		ledger.ResetSeen(ws, ev.SessionID)
	}
	return ""
}

// onInstructions 记录每次 CLAUDE.md / 规则文件的加载，用来看路径规则有没有命中。只做观测。
func onInstructions(ws *core.Workspace, ev *agent.Event) string {
	rec := map[string]any{}
	for _, k := range []string{"session_id", "cwd", "file_path", "memory_type", "load_reason", "trigger_file_path", "globs"} {
		rec[k] = ev.Raw[k]
	}
	rec["time"] = time.Now().Format(time.RFC3339)
	ledger.Append(ws, "instructions-loaded.jsonl", rec)
	return ""
}

func realOrEmpty(p string) string {
	if p == "" {
		return ""
	}
	return core.RealPath(p)
}

func realRepos(repos map[string]string) map[string]string {
	out := make(map[string]string, len(repos))
	for k, v := range repos {
		out[k] = core.RealPath(v)
	}
	return out
}

func withBlocked(extra map[string]any, blocked map[string]float64) map[string]any {
	if blocked != nil {
		extra["out_of_scope"] = blocked
	}
	return extra
}

var handlers = map[string]func(*core.Workspace, *agent.Event) string{
	"prompt": onPrompt, "tool": onTool, "stop": onStop, "instructions": onInstructions, "session": onSession, "compact": onCompact,
}

// Run 是 hook 入口：读 stdin、处理、写 stdout。任何错误都静默（记进账本），调用方以退出码 0 结束。
func Run(kind string, stdin io.Reader, stdout io.Writer, adapterName, root string) {
	var data map[string]any
	if err := json.NewDecoder(stdin).Decode(&data); err != nil || data == nil {
		return
	}
	var ws *core.Workspace
	defer func() {
		if r := recover(); r != nil && ws != nil {
			ledger.Append(ws, "hook-errors.jsonl", map[string]any{"time": ledger.UTC(), "kind": kind, "error": fmt.Sprint(r)})
		}
	}()
	logErr := func(err error) {
		if ws != nil {
			ledger.Append(ws, "hook-errors.jsonl", map[string]any{"time": ledger.UTC(), "kind": kind, "error": err.Error()})
		}
	}
	ad, err := agent.Get(adapterName)
	if err != nil {
		return
	}
	ev, err := ad.Parse(kind, data)
	if err != nil {
		if ws, _ = core.OpenWorkspace(root, ""); ws != nil {
			logErr(err)
		}
		return
	}
	// 按会话所在仓库选库（见 core.Attribute）。认不出归属时不出提示，只在会话结束时记进待认领区。
	wsRoot, attr, err := core.DiscoverRootFor(root, ev.Cwd)
	if err != nil {
		if kind == "stop" && !distilling() {
			tp, _ := ev.Raw["transcript_path"].(string)
			claim.Log(attr, ev.SessionID, ev.Cwd, tp)
		}
		return
	}
	if ws, err = core.NewWorkspace(wsRoot, nil); err != nil {
		return
	}
	if attr.Why == "remote" && attr.RepoTop != "" {
		// 和库里的仓库同属一个组织的新仓库：登记进 repos.conf，条目锚定、按仓库限定提示都能用上。
		if name, added, err := core.RegisterRepo(ws, attr.RepoTop, attr.Owner); err != nil {
			logErr(err)
		} else if added {
			ledger.Journal(ws, "", "claim", name, "", "按组织 "+attr.Owner+" 自动登记仓库 "+core.Display(attr.RepoTop))
		}
	}
	h, ok := handlers[kind]
	if !ok {
		return
	}
	if out := h(ws, ev); out != "" {
		s, err := ad.Emit(kind, out)
		if err != nil {
			logErr(err)
			return
		}
		fmt.Fprintln(stdout, s)
	}
}

func toSet(xs []string) map[string]bool {
	m := map[string]bool{}
	for _, x := range xs {
		m[x] = true
	}
	return m
}

func itemIDs(items []render.Item) []string {
	ids := make([]string, len(items))
	for i, it := range items {
		ids[i] = it.Entry.ID
	}
	return ids
}

func round1(f float64) float64 { return float64(int(f*10+0.5)) / 10 }
