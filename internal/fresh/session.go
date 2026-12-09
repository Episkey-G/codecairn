package fresh

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/index"
)

// ---------- 会话开始时的后台增量巡检 ----------
//
// 每日巡检最多晚一天；会话开始时只针对当前项目相关的仓库再巡检一次，结果合并进 freshness.json，
// 这个会话后面的提示就带上了最新状态。它由异步 hook 触发，不挡会话；同一仓库 N 分钟内只 fetch 一次，
// 多个会话同时开也不会重复拉取。

// FetchLog 记每个仓库（本地路径）最近一次 fetch 成功的时间：state/fetch-log.json。
type FetchLog map[string]string

func loadFetchLog(ws *core.Workspace) FetchLog {
	fl := FetchLog{}
	if b, err := os.ReadFile(ws.State("fetch-log.json")); err == nil {
		_ = json.Unmarshal(b, &fl)
	}
	return fl
}

// RecordFetches 把这一轮 fetch 成功的仓库记进 fetch-log.json（每日巡检也记，会话巡检就不用再拉）。
func RecordFetches(ws *core.Workspace, fetched map[string]bool, at time.Time) {
	if len(fetched) == 0 {
		return
	}
	fl := loadFetchLog(ws)
	changed := false
	for repo, ok := range fetched {
		if ok {
			fl[repo] = at.Format(time.RFC3339)
			changed = true
		}
	}
	if changed {
		_ = os.MkdirAll(ws.StateDir(), 0o755)
		_ = index.WriteJSONAtomic(ws.State("fetch-log.json"), fl)
	}
}

// RelevantRepos 是和 cwd 有关的仓库名：cwd 在仓库里、仓库在 cwd 下，或两者在同一个项目根目录（repos 里 @ 开头的）下。
func RelevantRepos(ws *core.Workspace, cwd string) []string {
	if cwd == "" {
		return nil
	}
	d := core.RealPath(cwd)
	var roots []string
	for _, p := range ws.ProjectRoots() {
		if core.Within(d, p) {
			roots = append(roots, core.RealPath(p))
		}
	}
	var out []string
	for name, p := range ws.Repos {
		rp := core.RealPath(p)
		hit := core.Within(d, rp) || core.Within(rp, d)
		for _, r := range roots {
			if core.Within(rp, r) {
				hit = true
			}
		}
		if hit {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// SessionResult 是一次会话巡检做了什么，测试和日志用。
type SessionResult struct {
	Repos, Fetched, Skipped []string
	Entries                 int
	Reason                  string // 没做的原因
}

// SessionCheck 巡检 cwd 相关仓库上锚定的条目，合并写进 freshness.json。
// minutes 内 fetch 过的仓库不再 fetch；每日巡检正在跑或另一个会话巡检正在跑时跳过。
func SessionCheck(ws *core.Workspace, store *core.Store, cwd string, minutes int, now time.Time) (*SessionResult, error) {
	res := &SessionResult{}
	if minutes <= 0 {
		res.Reason = "fresh.session_fetch_minutes 为 0，关闭"
		return res, nil
	}
	res.Repos = RelevantRepos(ws, cwd)
	if len(res.Repos) == 0 {
		res.Reason = "当前目录和登记的仓库都无关"
		return res, nil
	}
	if fi, err := os.Stat(ws.State("schedule.lock")); err == nil && now.Sub(fi.ModTime()) < time.Hour {
		res.Reason = "每日巡检正在跑"
		return res, nil
	}
	if err := os.MkdirAll(ws.StateDir(), 0o755); err != nil {
		return res, err
	}
	lock := ws.State("session-check.lock")
	f, err := os.OpenFile(lock, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		fi, serr := os.Stat(lock)
		if serr == nil && now.Sub(fi.ModTime()) < 10*time.Minute {
			res.Reason = "另一个会话正在巡检"
			return res, nil
		}
		_ = os.Remove(lock) // 上次崩了没清掉
		if f, err = os.OpenFile(lock, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644); err != nil {
			res.Reason = "另一个会话正在巡检"
			return res, nil
		}
	}
	fmt.Fprintf(f, "%d\n", os.Getpid())
	f.Close()
	defer os.Remove(lock)

	want := map[string]bool{}
	for _, r := range res.Repos {
		want[r] = true
	}
	// 最近 fetch 过的仓库当作“本轮已 fetch”，checkAnchor 就不会再拉
	fetched := map[string]bool{}
	fl := loadFetchLog(ws)
	for _, r := range res.Repos {
		local := ws.Repos[r]
		if t, err := time.Parse(time.RFC3339, fl[local]); err == nil && now.Sub(t) < time.Duration(minutes)*time.Minute {
			fetched[local] = true
			res.Skipped = append(res.Skipped, r)
		}
	}
	before := map[string]bool{}
	for k := range fetched {
		before[k] = true
	}
	entries, err := store.Entries("", false)
	if err != nil {
		return res, err
	}
	var results []*Result
	for _, e := range entries {
		hit := false
		for _, a := range e.Watched() {
			if want[a.Repo] {
				hit = true
			}
		}
		if !hit {
			continue
		}
		results = append(results, CheckEntry(ws, e, true, fetched))
	}
	newly := map[string]bool{}
	for repo, ok := range fetched {
		if !before[repo] {
			newly[repo] = ok
			if ok {
				for name, p := range ws.Repos {
					if p == repo {
						res.Fetched = append(res.Fetched, name)
					}
				}
			}
		}
	}
	sort.Strings(res.Fetched)
	RecordFetches(ws, newly, now)
	RecordLag(ws, res.Repos, now)
	res.Entries = len(results)
	if len(results) == 0 {
		res.Reason = "这些仓库上没有锚定的条目"
		return res, nil
	}
	return res, SaveStatus(ws, results, false)
}

// String 是一行摘要。
func (r *SessionResult) String() string {
	if r.Reason != "" {
		return "会话巡检跳过：" + r.Reason
	}
	s := fmt.Sprintf("会话巡检：%d 条（仓库 %s", r.Entries, strings.Join(r.Repos, "、"))
	if len(r.Skipped) > 0 {
		s += "；最近拉过、这次不拉：" + strings.Join(r.Skipped, "、")
	}
	return s + "）"
}
