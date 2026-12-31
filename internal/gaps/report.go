package gaps

import (
	"fmt"
	"time"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/index"
)

// Options 是 gaps 的统计窗口和门槛。
type Options struct {
	Days        int // 看最近几天没命中的提问（默认 30）
	MinSessions int // 一类提问至少来自几个会话才算缺口（默认 2）
	RecurDays   int // 反复出现：看最近几天（默认 14）
	RecurMin    int // 反复出现：至少几个会话（默认 3）
	TopicCards  int // 新主题：至少几张候选卡（默认 2）
}

func (o *Options) defaults() {
	if o.Days <= 0 {
		o.Days = 30
	}
	if o.MinSessions <= 0 {
		o.MinSessions = 2
	}
	if o.RecurDays <= 0 {
		o.RecurDays = 14
	}
	if o.RecurMin <= 0 {
		o.RecurMin = 3
	}
	if o.TopicCards <= 0 {
		o.TopicCards = 2
	}
}

// Report 是一次缺口统计。
type Report struct {
	Missing  []*Gap   `json:"missing"`  // 知识库里没有
	Routing  []*Gap   `json:"routing"`  // 知识有，路由漏了
	Recur    []Recur  `json:"recur"`    // 反复出现的问题
	Topics   []*Topic `json:"topics"`   // 被多次提到、没地方放的新主题
	Logged   bool     `json:"logged"`   // 日志里有没有提问原文（老版本 hook 不记）
	Disabled bool     `json:"disabled"` // route.log_prompts: off
}

// Build 统计缺口。
func Build(ws *core.Workspace, now time.Time, o Options) *Report {
	o.defaults()
	recs := Load(ws)
	r := &Report{Disabled: ws.Settings.Route.LogPrompts == "off"}
	for _, x := range recs {
		if x.Q != "" {
			r.Logged = true
			break
		}
	}
	seen := reviews(ws)
	for _, g := range Clusters(recs, now.AddDate(0, 0, -o.Days), o.MinSessions) {
		if g.Kind() == "routing" {
			r.Routing = append(r.Routing, g)
			continue
		}
		for _, k := range g.Keys() {
			if g.Review == nil {
				g.Review = seen[k]
			}
		}
		if g.Review == nil || g.Review.Verdict != ReviewChat { // AI 看过、不是在问知识的不算缺口
			r.Missing = append(r.Missing, g)
		}
	}
	r.Recur = Recurring(recs, Kinds(ws), now, o.RecurDays, o.RecurMin)
	r.Topics = NewTopics(ws, o.TopicCards)
	return r
}

// Kinds 是路由表里条目 id → kind。
func Kinds(ws *core.Workspace) map[string]string {
	out := map[string]string{}
	for _, e := range index.LoadRoute(ws).Entries {
		if e.Kind != nil {
			out[e.ID] = *e.Kind
		}
	}
	return out
}

// Text 是给人看的报告。
func (r *Report) Text(prog string) []string {
	var out []string
	if r.Disabled {
		out = append(out, "route.log_prompts 是 off：hook 不记提问原文，找不到知识缺口。")
	} else if !r.Logged {
		out = append(out, "路由日志里还没有提问原文（这个版本的 hook 才开始记，只存在本机 state 目录），用几天再看。")
	}
	out = append(out, fmt.Sprintf("## 知识缺口：反复被问、知识库里没有（%d 类）", len(r.Missing)))
	for _, g := range r.Missing {
		out = append(out, fmt.Sprintf("- [%s] %d 个会话问过 %d 次，最近 %s", g.Key, g.Sessions, g.Count, g.Last))
		for _, q := range g.Questions {
			out = append(out, "    · "+core.Head(q, 80))
		}
	}
	out = append(out, fmt.Sprintf("\n## 路由漏了：问完之后 Agent 自己去翻到了条目（%d 类，%s tune 给出补触发词的提议）", len(r.Routing), prog))
	for _, g := range r.Routing {
		out = append(out, fmt.Sprintf("- [%s] %d 个会话问过，之后打开了 %s", g.Key, g.Sessions, g.TopOpened()))
		for _, q := range g.Questions {
			out = append(out, "    · "+core.Head(q, 80))
		}
	}
	out = append(out, fmt.Sprintf("\n## 反复出现：排障 / 坑类条目短期内被很多会话找上门（%d 条）", len(r.Recur)))
	for _, x := range r.Recur {
		out = append(out, fmt.Sprintf("- %s：%d 天内 %d 个会话。问题在反复出现，看看条目给的是不是治标的办法，根因是不是该修了", x.ID, x.Days, x.Sessions))
		for _, q := range x.Samples {
			out = append(out, "    · "+core.Head(q, 80))
		}
	}
	out = append(out, fmt.Sprintf("\n## 新主题：分诊找不到条目放、被多次提到的候选（%d 组）", len(r.Topics)))
	for _, t := range r.Topics {
		out = append(out, fmt.Sprintf("- [%s] %d 张候选卡提到，%d 条说法；建条目：%s gaps draft %s <包>/<id> --kind <种类>", t.Key, t.Cards, len(t.Claims), prog, t.Key))
		for _, c := range t.Claims {
			out = append(out, "    · "+core.Head(c, 80))
		}
	}
	return out
}

// FindTopic 按编号找新主题（门槛降到 1 张卡：人点名要建的，不再要求多次提到）。
func FindTopic(ws *core.Workspace, key string) *Topic {
	for _, t := range NewTopics(ws, 1) {
		if t.Key == key {
			return t
		}
	}
	return nil
}
