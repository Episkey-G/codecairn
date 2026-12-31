// Package gaps 从本机的路由日志和分诊记录里找“知识缺口”，全部不调模型：
//
//   - Clusters：反复被问、却没有条目命中的提问（hook 记下的 miss），按字面相近归成一类；
//     问完之后 Agent 自己打开了哪条条目也一并记下：打开了说明知识有、路由漏了（交给 tune 补触发词），
//     没打开说明知识库里确实没有；
//   - Recurring：同一条排障 / 坑类条目短期内被很多会话因为类似现象找上门：问题在反复出现；
//   - NewTopics：分诊时“找不到合适条目、先搁置”的新主题候选，被多次会话提到就值得建一条。
//
// 数据只来自 state 目录（route-log.jsonl、triage-log.jsonl），不进 git，也不离开本机。
package gaps

import (
	"bufio"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/inbox"
	"github.com/Episkey-G/codecairn/internal/match"
)

// Rec 是 route-log.jsonl 的一行。
type Rec struct {
	Time      string   `json:"time"`
	Event     string   `json:"event"`
	SessionID string   `json:"session_id"`
	Cwd       string   `json:"cwd"`
	IDs       []string `json:"ids"`
	Miss      bool     `json:"miss"`
	Q         string   `json:"q"`
	Tool      string   `json:"tool"`
	Catalog   []string `json:"catalog"`      // 没命中时给了哪些包的条目目录
	Skipped   int      `json:"skipped_seen"` // 命中了、但本会话已经提示过的条目数
	Chars     int      `json:"chars"`        // 这次注入了多少字（旧日志没有这个字段）
	Via       string   `json:"via"`          // tool 事件：locate 是后台找原文补进来的（route.locate_model），不是碰代码时的提示
	Usage     struct {
		CostUSD float64 `json:"total_cost_usd"`
	} `json:"usage"` // locate 事件：后台找原文这一次的花费
	T time.Time `json:"-"`
	// CatalogIDs 是 Catalog 里各包的条目（Load 时展开）：Agent 从目录里挑中的不算路由漏了
	CatalogIDs []string `json:"catalog_ids,omitempty"`
}

// writeTools 是改写文件的工具：Agent 改条目是在写知识，不是在用知识，不算“打开”。
var writeTools = map[string]bool{"Edit": true, "Write": true, "MultiEdit": true, "NotebookEdit": true, "apply_patch": true}

const stamp = "2006-01-02T15:04:05Z"

// Load 读路由日志，条目 id 按别名换成现在的 id（改过名的条目统计不断）。
//
// 不算知识使用的记录在这里去掉，所有统计（知识使用、该用没用、tune、会话复核）口径一致：
//   - 维护会话：会话在知识库目录里开（改条目、调 codecairn 本身），打开条目是在改它、不是在用它；
//   - 用 Edit / Write 改条目文件：Agent 在写知识，不算“打开”。
func Load(ws *core.Workspace) []Rec {
	all, _ := (&core.Store{WS: ws}).Entries("", false)
	resolve := core.Resolve(all)
	byPack := map[string][]string{}
	for _, e := range all {
		byPack[e.Pack] = append(byPack[e.Pack], e.ID)
	}
	root := ""
	if ws.Root != "" {
		root = core.RealPath(ws.Root)
	}
	under := func(p, dir string) bool {
		dir = strings.TrimRight(dir, "/")
		return dir != "" && (p == dir || strings.HasPrefix(p, dir+"/"))
	}
	realCwd := map[string]string{}
	inKB := func(cwd string) bool {
		if root == "" || cwd == "" {
			return false
		}
		if under(cwd, root) || under(cwd, ws.Root) {
			return true
		}
		rc, ok := realCwd[cwd]
		if !ok {
			rc = core.RealPath(cwd)
			realCwd[cwd] = rc
		}
		return under(rc, root)
	}
	maint := map[string]bool{}
	var out []Rec
	eachLine(ws.State("route-log.jsonl"), func(b []byte) {
		var r Rec
		if json.Unmarshal(b, &r) != nil {
			return
		}
		t, err := time.Parse(stamp, r.Time)
		if err != nil {
			return
		}
		r.T = t
		if inKB(r.Cwd) {
			if r.SessionID != "" {
				maint[r.SessionID] = true
			}
			return
		}
		if r.Event == "open" && writeTools[r.Tool] {
			return
		}
		for i, id := range r.IDs {
			r.IDs[i] = resolve(id)
		}
		if r.CatalogIDs == nil { // 旧日志只有包名
			for _, p := range r.Catalog {
				r.CatalogIDs = append(r.CatalogIDs, byPack[p]...)
			}
		} else {
			for j, id := range r.CatalogIDs {
				r.CatalogIDs[j] = resolve(id)
			}
		}
		out = append(out, r)
	})
	if len(maint) > 0 {
		kept := out[:0]
		for _, r := range out {
			if !maint[r.SessionID] {
				kept = append(kept, r)
			}
		}
		out = kept
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].T.Before(out[j].T) })
	return out
}

func eachLine(path string, fn func([]byte)) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 8*1024*1024)
	for sc.Scan() {
		if len(sc.Bytes()) > 0 {
			fn(sc.Bytes())
		}
	}
}

// OpenWindow 是提问之后多久内打开的条目算“为这个提问打开的”。
const OpenWindow = 30 * time.Minute

// After 是一条提问之后、同一会话 OpenWindow 内（到下一条提问为止）发生的事。
type After struct {
	Opened []string // Agent 打开的条目（读条目文件，或命令里出现条目路径）
	Tooled []string // 碰到锚定代码时 hook 提示的条目：Agent 去读了某条知识覆盖的代码
	// Located 是提问没命中、后台找原文（route.locate_model）找到并在下一次调工具时补进去的条目
	Located []string
}

// AfterPrompt 按日志下标给出每条带原文的提问之后发生的事。
func AfterPrompt(recs []Rec) map[int]After {
	bySess := map[string][]int{}
	for i, r := range recs {
		if r.SessionID != "" {
			bySess[r.SessionID] = append(bySess[r.SessionID], i)
		}
	}
	out := map[int]After{}
	for _, idx := range bySess {
		for k, i := range idx {
			r := recs[i]
			if r.Event != "prompt" || r.Q == "" {
				continue
			}
			var a After
			seenO, seenT := map[string]bool{}, map[string]bool{}
			for _, j := range idx[k+1:] {
				o := recs[j]
				if o.Event == "prompt" && o.Q != "" { // 下一个提问开始，就不再算这一个的
					break
				}
				if o.T.Sub(r.T) > OpenWindow {
					break
				}
				for _, id := range o.IDs {
					switch {
					case o.Event == "open" && !seenO[id]:
						seenO[id] = true
						a.Opened = append(a.Opened, id)
					case o.Event == "tool" && o.Via == "locate":
						if !contains(a.Located, id) {
							a.Located = append(a.Located, id)
						}
					case o.Event == "tool" && !seenT[id]:
						seenT[id] = true
						a.Tooled = append(a.Tooled, id)
					}
				}
			}
			if len(a.Opened)+len(a.Tooled)+len(a.Located) > 0 {
				out[i] = a
			}
		}
	}
	return out
}

// OpenedAfter 是每条提问之后、同一会话 OpenWindow 内打开过的条目（按日志下标）。
func OpenedAfter(recs []Rec) map[int][]string {
	out := map[int][]string{}
	for i, a := range AfterPrompt(recs) {
		if len(a.Opened) > 0 {
			out[i] = a.Opened
		}
	}
	return out
}

// Holdout 判断一个提问是不是留作评测的：按原文哈希固定抽五分之一。
// tune 永远不拿这些提问补触发词，eval harvest 只从这些提问里抽题，评测分数就不会被调参“背题”抬高。
func Holdout(q string) bool {
	h := fnv.New32a()
	_, _ = h.Write([]byte(strings.Join(strings.Fields(match.Norm(q)), " ")))
	return h.Sum32()%5 == 0
}

// Gap 是一类相近的、没命中条目的提问。
type Gap struct {
	Key       string         `json:"key"`       // 稳定的编号：第一条提问的哈希
	Questions []string       `json:"questions"` // 去重后的原文，最多 5 条
	Count     int            `json:"count"`     // 一共被问了几次
	Sessions  int            `json:"sessions"`  // 来自几个会话
	Terms     []string       `json:"terms"`     // 多数提问共有的词
	Last      string         `json:"last"`      // 最近一次（本地时间）
	Opened    map[string]int `json:"opened"`    // 问完之后 Agent 自己打开的条目 → 次数
	// Asked 是每次提问的会话和时间（从旧到新），去会话记录里找答案用
	Asked []Ask `json:"-"`
	// Review 是 AI 看过这些会话后的判断；还没看过是 nil
	Review   *Review `json:"review,omitempty"`
	bi       map[string]int
	members  []map[string]bool
	sessions map[string]bool
}

// Ask 是一次提问。
type Ask struct {
	SessionID string
	T         time.Time
}

// Kind 是缺口的类别：routing（知识有，路由漏了）或 missing（知识库里没有）。
func (g *Gap) Kind() string {
	if len(g.Opened) > 0 {
		return "routing"
	}
	return "missing"
}

// TopOpened 是被打开次数最多的条目。
func (g *Gap) TopOpened() string {
	best, n := "", 0
	for id, c := range g.Opened {
		if c > n || (c == n && id < best) {
			best, n = id, c
		}
	}
	return best
}

func jaccard(a, b map[string]bool) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	n := 0
	for k := range a {
		if b[k] {
			n++
		}
	}
	return float64(n) / float64(len(a)+len(b)-n)
}

// Similar 是两段文字按字二元组 / 词的相似度（0–1）。
func Similar(a, b string) float64 { return jaccard(match.Bigrams(a), match.Bigrams(b)) }

// Clusters 把 since 之后没命中的提问按相似度（和类里任意一条的 Jaccard ≥ 0.4）归类，
// 只返回来自至少 minSessions 个会话的类，问得多的在前。
// 只在指挥 Agent 的话（“继续”“提交并推送”）不是在问知识，不算；要不要知识库按 Needs 的口径：
// 客户端自己发的、后台已经把原文补给 Agent 的也不算。Needs 的 NeedNone 不能用来过滤：
// 后台模型返回空时，分不清是“不需要知识库”还是“库里没有”，后一种正是缺口，由 Review 再判断。
func Clusters(recs []Rec, since time.Time, minSessions int) []*Gap {
	opened := OpenedAfter(recs)
	needs, _ := Needs(recs)
	var gs []*Gap
	for i, r := range recs {
		if !r.Miss || r.Q == "" || r.T.Before(since) || needs[i] == NeedAuto || needs[i] == NeedGiven || match.Directive(r.Q) {
			continue
		}
		bi := match.Bigrams(r.Q)
		var g *Gap
		best := 0.0
		for _, c := range gs {
			for _, m := range c.members {
				if s := jaccard(bi, m); s >= 0.4 && s > best {
					g, best = c, s
				}
			}
		}
		if g == nil {
			g = &Gap{Key: key(r.Q), Opened: map[string]int{}, bi: map[string]int{}, sessions: map[string]bool{}}
			gs = append(gs, g)
		}
		g.Count++
		g.members = append(g.members, bi)
		for k := range bi {
			g.bi[k]++
		}
		sid := r.SessionID
		if sid == "" {
			sid = r.Time
		}
		g.sessions[sid] = true
		g.Asked = append(g.Asked, Ask{r.SessionID, r.T})
		if !contains(g.Questions, r.Q) && len(g.Questions) < 5 {
			g.Questions = append(g.Questions, r.Q)
		}
		g.Last = r.T.Local().Format("2006-01-02 15:04")
		for _, id := range opened[i] {
			g.Opened[id]++
		}
	}
	var out []*Gap
	for _, g := range gs {
		g.Sessions = len(g.sessions)
		if g.Sessions < minSessions {
			continue
		}
		for k, n := range g.bi {
			if n*2 >= g.Count && n >= 2 {
				g.Terms = append(g.Terms, k)
			}
		}
		sort.Strings(g.Terms)
		if len(g.Terms) > 8 {
			g.Terms = g.Terms[:8]
		}
		out = append(out, g)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Sessions != out[j].Sessions {
			return out[i].Sessions > out[j].Sessions
		}
		return out[i].Count > out[j].Count
	})
	return out
}

func key(s string) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(s))
	return fmt.Sprintf("g%07x", h.Sum32()&0xfffffff)
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

// Recur 是一条被反复找上门的排障 / 坑类条目。
type Recur struct {
	ID       string   `json:"id"`
	Sessions int      `json:"sessions"`
	Days     int      `json:"days"`
	Samples  []string `json:"samples"`
}

// RecurKinds 是会统计“反复出现”的条目种类：它们描述的是问题，问题反复出现说明解法可能只是治标。
var RecurKinds = map[string]bool{"troubleshoot": true, "pitfall": true}

// Recurring 找 days 天内按提问被 ≥ min 个不同会话命中的排障 / 坑类条目。
// kinds 是条目 id → kind（来自路由表）。
func Recurring(recs []Rec, kinds map[string]string, now time.Time, days, min int) []Recur {
	since := now.AddDate(0, 0, -days)
	sess := map[string]map[string]bool{}
	samples := map[string][]string{}
	for _, r := range recs {
		if r.Event != "prompt" || r.T.Before(since) || r.SessionID == "" {
			continue
		}
		for _, id := range r.IDs {
			if !RecurKinds[kinds[id]] {
				continue
			}
			if sess[id] == nil {
				sess[id] = map[string]bool{}
			}
			if !sess[id][r.SessionID] && r.Q != "" && len(samples[id]) < 3 {
				samples[id] = append(samples[id], r.Q)
			}
			sess[id][r.SessionID] = true
		}
	}
	var out []Recur
	for id, s := range sess {
		if len(s) >= min {
			out = append(out, Recur{ID: id, Sessions: len(s), Days: days, Samples: samples[id]})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Sessions != out[j].Sessions {
			return out[i].Sessions > out[j].Sessions
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// Topic 是一组分诊时搁置的新主题候选：找不到能放进去的已有条目。
type Topic struct {
	Key    string   `json:"key"`
	Claims []string `json:"claims"`
	Cards  int      `json:"cards"` // 来自几张候选卡（一张卡对应一个会话或记忆文件）
	Last   string   `json:"last"`
}

// heldNew 是 triage 搁置“建议新建”时写的原因开头（见 triage.Run）。
const heldNew = "没有合适的已有条目可以放"

// NewTopics 读 triage-log.jsonl 里因为没有合适条目而搁置的候选，按相似度（Jaccard ≥ 0.3）归类，
// 只返回来自至少 minCards 张卡的类。
func NewTopics(ws *core.Workspace, minCards int) []*Topic {
	type rec struct {
		Time, ID, Card, Target, Claim, Action, Reason string
	}
	latest := map[string]rec{} // 同一条候选可能被处理过几次，以最后一次为准
	var order []string
	eachLine(ws.State(inbox.TriageLog), func(b []byte) {
		var r rec
		if json.Unmarshal(b, &r) != nil || r.ID == "" {
			return
		}
		if _, ok := latest[r.ID]; !ok {
			order = append(order, r.ID)
		}
		latest[r.ID] = r
	})
	type group struct {
		t     *Topic
		bis   []map[string]bool
		cards map[string]bool
	}
	var gs []*group
	for _, id := range order {
		r := latest[id]
		if r.Action != "hold" || !strings.HasPrefix(r.Reason, heldNew) || strings.TrimSpace(r.Claim) == "" {
			continue
		}
		bi := match.Bigrams(r.Claim)
		var g *group
		for _, c := range gs {
			for _, m := range c.bis {
				if jaccard(bi, m) >= 0.3 {
					g = c
					break
				}
			}
			if g != nil {
				break
			}
		}
		if g == nil {
			g = &group{t: &Topic{Key: key(r.Claim)}, cards: map[string]bool{}}
			gs = append(gs, g)
		}
		g.bis = append(g.bis, bi)
		g.cards[r.Card] = true
		if !contains(g.t.Claims, r.Claim) {
			g.t.Claims = append(g.t.Claims, r.Claim)
		}
		if r.Time > g.t.Last {
			g.t.Last = r.Time
		}
	}
	var out []*Topic
	for _, g := range gs {
		g.t.Cards = len(g.cards)
		if g.t.Cards >= minCards {
			out = append(out, g.t)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Cards > out[j].Cards })
	return out
}

// Case 是一次“知识库没用好”的情况（只看路由日志，不调模型）：
//
//	missed  该用没用：提问没命中任何条目，之后 Agent 自己翻到了条目（How=open），
//	        或者用户追问“知识库里没有吗”之后才用上条目（How=user）
//	wrong   用错条目：提问命中了 Hinted 里的条目，Agent 一条都没打开，却自己打开了 Entry
//
// 去读了某条知识覆盖的代码不算：碰到代码时 hook 已经提示了那条，而且多数提问（“开始实现”）本来就和它无关。
// 客户端自己发的提示（代码审查、猜下一句）也不算。
type Case struct {
	Type, SessionID, Q, Entry, How, Time string
	Hinted                               []string
}

// Key 是去重用的编号：同一会话、同一提问、同一条目只算一次。
func (c Case) Key() string {
	return key(c.Type + "\x00" + c.SessionID + "\x00" + c.Q + "\x00" + c.Entry)
}

// complaintRe 认出用户在追问“知识库里没有吗”“怎么没先查知识库”这类话。
var complaintRe = regexp.MustCompile(`(?i)(知识库|知识包|\bkb\b|codecairn)[^。？?！!\n]{0,12}(没有吗|没有么|没写|有没有|不是有|里有)|(没|不|别)先?(去)?(查|用|读|看)(一下|下)?(知识库|知识包|kb|codecairn)`)

// Cases 从路由日志里找出 since 之后的 missed 和 wrong。
//
// 另有一种 missed（How=user）：提问没命中、Agent 也没翻知识库，用户下一句就追问“知识库里没有吗”，
// 追问之后打开的条目（没打开就用追问提示的条目）算上一句该用的。
func Cases(recs []Rec, since time.Time) []Case {
	var out []Case
	after := AfterPrompt(recs)
	// 提问之前，本会话已经提示过或打开过的条目（Agent 上下文里已经有了），和给过的目录里的条目：
	// 之后打开它们不算路由漏了 / 提示错了。
	hinted, opened, listed := knownBefore(recs)
	next := map[int]int{} // 提问下标 → 同一会话下一条提问的下标
	last := map[string]int{}
	for i, r := range recs {
		if r.Event != "prompt" || r.Q == "" || r.SessionID == "" {
			continue
		}
		if j, ok := last[r.SessionID]; ok {
			next[j] = i
		}
		last[r.SessionID] = i
	}
	for i, r := range recs {
		if _, ok := after[i]; ok || r.Event != "prompt" || !r.Miss || len(r.IDs) > 0 || r.T.Before(since) {
			continue
		}
		j, ok := next[i]
		if !ok || recs[j].T.Sub(r.T) > OpenWindow || !complaintRe.MatchString(recs[j].Q) {
			continue
		}
		entry := ""
		if a, ok := after[j]; ok && len(a.Opened) > 0 {
			entry = a.Opened[0]
		} else if len(recs[j].IDs) > 0 {
			entry = recs[j].IDs[0]
		}
		if entry != "" {
			out = append(out, Case{Type: "missed", SessionID: r.SessionID, Q: r.Q, Entry: entry, How: "user",
				Time: r.T.UTC().Format("2006-01-02T15:04:05Z")})
		}
	}
	for i, a := range after {
		r := recs[i]
		if r.T.Before(since) || r.SessionID == "" || match.FromApp(r.Q) {
			continue
		}
		base := Case{SessionID: r.SessionID, Q: r.Q, Time: r.T.UTC().Format("2006-01-02T15:04:05Z")}
		// 后台找原文补进来的条目（这条提问之后第一次调工具时）：原文已经给了 Agent，之后打开它不算漏了
		known := func(id string) bool {
			return hinted[i][id] || opened[i][id] || listed[i][id] || contains(a.Located, id)
		}
		if len(r.IDs) == 0 && r.Miss {
			c := base
			c.Type = "missed"
			for _, id := range a.Opened {
				if !known(id) {
					c.Entry, c.How = id, "open"
					break
				}
			}
			if c.Entry != "" {
				out = append(out, c)
			}
			continue
		}
		if len(r.IDs) == 0 || len(a.Opened) == 0 {
			continue
		}
		used := false
		for _, id := range r.IDs {
			used = used || contains(a.Opened, id)
		}
		if used {
			continue
		}
		for _, id := range a.Opened {
			if !contains(r.IDs, id) && !known(id) {
				c := base
				c.Type, c.Entry, c.How, c.Hinted = "wrong", id, "open", r.IDs
				out = append(out, c)
				break
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Time < out[j].Time })
	return out
}

// knownBefore 按日志下标给出每条提问时（含这条提问本身给的提示和目录），本会话里已经提示过、打开过的条目，
// 以及给过的条目目录里的条目。
func knownBefore(recs []Rec) (hinted, opened, listed map[int]map[string]bool) {
	hinted, opened, listed = map[int]map[string]bool{}, map[int]map[string]bool{}, map[int]map[string]bool{}
	h, o, l := map[string]map[string]bool{}, map[string]map[string]bool{}, map[string]map[string]bool{}
	add := func(m map[string]map[string]bool, sid string, ids []string) {
		if m[sid] == nil {
			m[sid] = map[string]bool{}
		}
		for _, id := range ids {
			m[sid][id] = true
		}
	}
	snap := func(m map[string]bool) map[string]bool {
		out := make(map[string]bool, len(m))
		for k := range m {
			out[k] = true
		}
		return out
	}
	for i, r := range recs {
		if r.SessionID == "" {
			continue
		}
		switch r.Event {
		case "prompt":
			if r.Q != "" {
				hinted[i], opened[i] = snap(h[r.SessionID]), snap(o[r.SessionID])
			}
			add(h, r.SessionID, r.IDs)
			add(l, r.SessionID, r.CatalogIDs)
			if r.Q != "" {
				listed[i] = snap(l[r.SessionID])
			}
		case "tool":
			add(h, r.SessionID, r.IDs)
		case "open":
			add(o, r.SessionID, r.IDs)
		}
	}
	return hinted, opened, listed
}
