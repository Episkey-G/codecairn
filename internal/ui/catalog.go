package ui

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/inbox"
	"github.com/Episkey-G/codecairn/internal/organize"
)

// 首页是只读的分类总览：知识库里有哪些业务分类（知识包），每类有什么；以及 AI 最近自己做了什么。
// 原来要人确认的事都由 AI 处理了（见 internal/triage/auto.go），这里只展示，撤回给出命令。

type subjectView struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Count int    `json:"count"`
}

type packView struct {
	Name     string        `json:"name"`
	Desc     string        `json:"desc"`
	Prefix   string        `json:"prefix"`
	Entries  int           `json:"entries"`
	Drafts   int           `json:"drafts"`
	Stale    int           `json:"stale"`
	Subjects []subjectView `json:"subjects"`
	Repos    []string      `json:"repos"`
	NewWeek  int           `json:"new_week"`  // 本周 AI 新建的条目
	AutoMade string        `json:"auto_made"` // AI 新建这个包的时间（不是 AI 建的为空）
	Overview string        `json:"overview"`  // 整理写的首页（OVERVIEW.md 正文，按业务领域分组的先看条目）
}

type activityView struct {
	Time   string `json:"time"`
	Source string `json:"source"` // triage | reverify
	Action string `json:"action"`
	Label  string `json:"label"`
	Target string `json:"target"`
	Text   string `json:"text"`
	Reason string `json:"reason"`
	Commit string `json:"commit"`
	Undone bool   `json:"undone"`
	Undo   string `json:"undo"` // 撤回命令
}

var activityLabel = map[string]string{
	"create": "新建条目", "draft": "新建草稿", "promote": "草稿转正", "merge": "补充", "supersede": "改正",
	"dispute": "标注有出入", "archive": "归档候选", "stamp": "复核仍成立", "update": "按代码更新",
	// 整理（organize-log.jsonl）
	"overview": "整理首页", "summary": "写当前结论", "merge-entry": "合并重复", "contradiction": "发现矛盾",
}

func packViews(ws *core.Workspace, store *core.Store, es []entryView, now time.Time) []packView {
	by := map[string]*packView{}
	for _, p := range store.PackDirs(true) {
		pv := &packView{Name: p, Prefix: ws.PackNaming(p).Prefix, Subjects: []subjectView{}, Repos: []string{}}
		if f, err := core.ReadFront(filepath.Join(ws.PacksDir(), p, "SKILL.md")); err == nil {
			pv.Desc = core.PyStr(f.Meta.Get("description"))
		}
		if b, err := os.ReadFile(filepath.Join(ws.PacksDir(), p, organize.OverviewName)); err == nil {
			pv.Overview = strings.TrimSpace(core.BodyOf(string(b)))
		}
		by[p] = pv
	}
	subj := map[string]map[string]*subjectView{}
	repos := map[string]map[string]bool{}
	for _, e := range es {
		pv := by[e.Pack]
		if pv == nil {
			pv = &packView{Name: e.Pack, Subjects: []subjectView{}, Repos: []string{}}
			by[e.Pack] = pv
		}
		pv.Entries++
		if e.Status == "draft" {
			pv.Drafts++
		}
		if e.Fresh == "CHANGED" || e.Fresh == "GONE" {
			pv.Stale++
		}
		if subj[e.Pack] == nil {
			subj[e.Pack], repos[e.Pack] = map[string]*subjectView{}, map[string]bool{}
		}
		key, label := e.SubjectKey, e.Subject
		if key == "" {
			key, label = "-", "其他"
		}
		if label == "" {
			label = key
		}
		if s := subj[e.Pack][key]; s != nil {
			s.Count++
		} else {
			subj[e.Pack][key] = &subjectView{Key: key, Label: label, Count: 1}
		}
		for _, a := range e.Anchors {
			repos[e.Pack][a.Repo] = true
		}
	}
	packOf := map[string]string{}
	for _, e := range es {
		packOf[e.ID] = e.Pack
	}
	week := now.AddDate(0, 0, -7)
	undone := map[string]bool{}
	eachJSON(ws.State(inbox.TriageLog), func(d map[string]any) {
		if str(d, "action") == "undo" {
			undone[str(d, "commit")] = true
		}
	})
	eachJSON(ws.State(inbox.TriageLog), func(d map[string]any) {
		a := str(d, "action")
		if (a != "create" && a != "draft") || undone[str(d, "commit")] {
			return
		}
		t, err := time.Parse(time.RFC3339, str(d, "time"))
		if err != nil {
			return
		}
		if np := str(d, "new_pack"); np != "" && by[np] != nil {
			by[np].AutoMade = str(d, "time")
		}
		if pv := by[packOf[str(d, "target")]]; pv != nil && t.After(week) {
			pv.NewWeek++
		}
	})
	out := make([]packView, 0, len(by))
	for name, pv := range by {
		for _, s := range subj[name] {
			pv.Subjects = append(pv.Subjects, *s)
		}
		sort.Slice(pv.Subjects, func(i, j int) bool {
			if pv.Subjects[i].Count != pv.Subjects[j].Count {
				return pv.Subjects[i].Count > pv.Subjects[j].Count
			}
			return pv.Subjects[i].Key < pv.Subjects[j].Key
		})
		for r := range repos[name] {
			pv.Repos = append(pv.Repos, r)
		}
		sort.Strings(pv.Repos)
		out = append(out, *pv)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Entries != out[j].Entries {
			return out[i].Entries > out[j].Entries
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// activity 是 AI 最近写进知识库的动作（新到旧，最多 n 条）：分诊和复核的写入，不含搁置、去重这类没写的。
func activity(ws *core.Workspace, n int) []activityView {
	var out []activityView
	undone := map[string]bool{}
	add := func(src, logName string) {
		eachJSON(ws.State(logName), func(d map[string]any) {
			a := str(d, "action")
			if a == "undo" {
				undone[src+"|"+str(d, "commit")] = true
				return
			}
			if activityLabel[a] == "" {
				return
			}
			v := activityView{Time: str(d, "time"), Source: src, Action: a, Label: activityLabel[a], Target: str(d, "target"),
				Text: str(d, "claim"), Reason: core.Head(str(d, "reason"), 160), Commit: str(d, "commit")}
			if src == "reverify" {
				v.Target = str(d, "id")
			}
			if a == "supersede" && str(d, "new") != "" {
				v.Text = str(d, "new")
			}
			if np := str(d, "new_pack"); np != "" {
				v.Label = "新分类 " + np + " · " + v.Label
			}
			if v.Commit != "" {
				v.Undo = "codecairn " + src + " undo " + v.Commit
				if src == "organize" { // 整理的每一步是单独的提交：在知识库目录里 git revert
					v.Undo = "git -C " + ws.Root + " revert " + v.Commit
				}
			}
			out = append(out, v)
		})
	}
	add("triage", inbox.TriageLog)
	add("reverify", "reverify-log.jsonl")
	add("organize", organize.LogFile)
	for i := range out {
		out[i].Undone = out[i].Commit != "" && undone[out[i].Source+"|"+out[i].Commit]
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Time > out[j].Time })
	if len(out) > n {
		out = out[:n]
	}
	return out
}
