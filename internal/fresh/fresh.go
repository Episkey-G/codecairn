// Package fresh 判断新鲜度：条目核实之后，它锚定的代码有没有变。
//
// 每个锚点独立判断，条目的总状态取最严重的一个：
//
//	FRESH    核实以来 watch 路径没有新提交
//	UNKNOWN  无法判断：本机没有仓库、没记 verified、本地找不到那个提交、浅克隆
//	TOUCHED  有提交，但条目依据的代码都还在：说法锚点的指纹都还唯一找得到，
//	         或（没写说法锚点时）改动没碰到正文提到的标识符。大概仍成立，有空时复核，不弹通知
//	CHANGED  依据变了：列出提交并给出 diff 命令，只需读这些 diff 判断条目是否受影响
//	GONE     锚定的文件在远端主分支上已不存在（重命名的算 CHANGED，并给出新路径）
//
// 巡检结果除了给人看的文本，还写一份 freshness.json，hook 注入提示时直接读，不在热路径上跑 git。
package fresh

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/Episkey-G/codecairn/internal/audit"
	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/gitx"
	"github.com/Episkey-G/codecairn/internal/index"
	"github.com/Episkey-G/codecairn/internal/ledger"
	"github.com/Episkey-G/codecairn/internal/match"
)

// 状态。
const (
	Fresh   = "FRESH"
	Unknown = "UNKNOWN"
	Touched = "TOUCHED"
	Changed = "CHANGED"
	Gone    = "GONE"
)

// Rank 是状态的严重程度。
var Rank = map[string]int{Fresh: 0, Unknown: 1, Touched: 2, Changed: 3, Gone: 4}

// AnchorResult 是一个锚点的检查结果。
type AnchorResult struct {
	Updates      []match.Source
	Facts        map[string]string
	Repo, Status string
	Lines        []string
	Commits      int
	Note         string
	// From、To 是这次比对的范围（核实点和远端主分支的提交号），Changed 是其间触及关注路径的提交（“短号 日期 作者 标题”）。
	// check 把它们记成复核回执，stamp 只推进到回执看过的位置。
	From, To string
	Changed  []string
}

// Result 是一个条目的检查结果。
type Result struct {
	Entry       *core.Entry
	Anchors     []AnchorResult
	FetchFailed map[string]bool
	// AgedDays 是代码查不到的前提超期几天没复核（0 表示没超期或没有这类前提）
	AgedDays int
}

// Status 是条目的总状态：各锚点里最严重的。
func (r *Result) Status() string {
	s := Fresh
	for _, a := range r.Anchors {
		if Rank[a.Status] > Rank[s] {
			s = a.Status
		}
	}
	return s
}

// Lines 是所有锚点的明细行。
func (r *Result) Lines() []string {
	var out []string
	for _, a := range r.Anchors {
		out = append(out, a.Lines...)
		if len(a.Facts) > 0 {
			n := 0
			for _, status := range a.Facts {
				if status == Fresh {
					n++
				}
			}
			out = append(out, fmt.Sprintf("    独立证据 %d 条未变，%d 条需核对", n, len(a.Facts)-n))
		}
	}
	return out
}

// ClaimCount 是一条说法和它的指纹在新代码里出现的行数。
type ClaimCount struct {
	Claim core.Claim
	N     int
}

// Judge 在代码有改动时，判断这条知识是“碰到了但依据还在”（TOUCHED）还是“依据变了”（CHANGED）。
//
// 有说法锚点时只看它们：全部唯一找到 → TOUCHED。没有说法锚点时看正文提到的标识符有没有出现在改动内容里：
// 一个都没有 → TOUCHED。两样都没有（条目没写标识符）→ CHANGED，交给人看。
func Judge(claims []ClaimCount, idents []string, blob *string) (string, []string) {
	if len(claims) > 0 {
		var bad []ClaimCount
		for _, c := range claims {
			if c.N != 1 {
				bad = append(bad, c)
			}
		}
		if len(bad) == 0 {
			return Touched, []string{fmt.Sprintf("条目锚定的 %d 处代码都还在，说法大概仍成立；有空时复核", len(claims))}
		}
		var why []string
		for _, c := range bad {
			text := c.Claim.Text
			if text == "" {
				text = c.Claim.Fingerprint
			}
			state := "找不到了"
			if c.N != 0 {
				state = fmt.Sprintf("出现了 %d 处，不再唯一", c.N)
			}
			why = append(why, fmt.Sprintf("说法「%s」的依据%s：%s 里的 `%s`", text, state, c.Claim.File, c.Claim.Fingerprint))
		}
		return Changed, why
	}
	if len(idents) > 0 && blob != nil {
		var hits []string
		for _, i := range idents {
			if core.ContainsWord(*blob, i) {
				hits = append(hits, i)
			}
		}
		if len(hits) > 0 {
			if len(hits) > 8 {
				hits = hits[:8]
			}
			return Changed, []string{"改动涉及条目提到的：" + strings.Join(hits, "、")}
		}
		return Touched, []string{fmt.Sprintf("改动没有碰到条目提到的 %d 个标识符，大概不影响；有空时复核", len(idents))}
	}
	return Changed, nil
}

func checkAnchor(ws *core.Workspace, e *core.Entry, a core.Anchor, doFetch bool, fetched map[string]bool, failed map[string]bool, idents []string) AnchorResult {
	local, ok := ws.Repos[a.Repo]
	if !ok || !gitx.IsRepo(local) {
		return AnchorResult{Repo: a.Repo, Status: Unknown, Lines: []string{fmt.Sprintf("  %s: UNKNOWN（仓库登记里没有，或本机没有这个仓库）", a.Repo)}, Note: "no-repo"}
	}
	if a.Verified == "" {
		return AnchorResult{Repo: a.Repo, Status: Unknown, Lines: []string{fmt.Sprintf("  %s: UNKNOWN（条目里没有 verified_commits）", a.Repo)}, Note: "no-verified"}
	}
	note := ""
	if doFetch {
		if _, done := fetched[local]; !done {
			fetched[local] = gitx.Fetch(local)
		}
		if !fetched[local] {
			failed[a.Repo] = true
			note = "（fetch 失败，用的是本地已有的远端引用）"
		}
	}
	if gitx.IsShallow(local) {
		return AnchorResult{Repo: a.Repo, Status: Unknown, Lines: []string{fmt.Sprintf("  %s: UNKNOWN（浅克隆，历史不完整，无法判断）%s", a.Repo, note)}, Note: "shallow"}
	}
	branch := gitx.DefaultBranch(local)
	if branch == "" {
		if gitx.HasRemote(local) { // 有远端却解析不出主分支：不猜
			return AnchorResult{Repo: a.Repo, Status: Unknown, Lines: []string{fmt.Sprintf("  %s: UNKNOWN（解析不出远端主分支）%s", a.Repo, note)}, Note: "no-default-branch"}
		}
		branch = "HEAD" // 纯本地仓库：对照本地 HEAD，并说明
		note += "（没有远端，对照本地 HEAD）"
	}
	if !gitx.HasCommit(local, a.Verified) {
		return AnchorResult{Repo: a.Repo, Status: Unknown, Lines: []string{fmt.Sprintf("  %s: UNKNOWN（本地找不到 commit %s）%s", a.Repo, a.Verified, note)}, Note: "missing-commit"}
	}
	// 锚定的具体文件还在不在（通配符路径不判断）
	var plain, missing, gone []string
	moved := map[string]string{}
	for _, w := range a.Watch {
		if p := gitx.PlainPath(w); p != "" {
			plain = append(plain, p)
		}
	}
	for _, p := range plain {
		if !gitx.ExistsAt(local, branch, p) {
			missing = append(missing, p)
			moved[p] = gitx.RenamedTo(local, a.Verified, branch, p)
			if moved[p] == "" {
				gone = append(gone, p)
			}
		}
	}
	changed, ok := gitx.LogPaths(local, a.Verified, branch, a.Watch)
	if !ok {
		return AnchorResult{Repo: a.Repo, Status: Unknown, Lines: []string{fmt.Sprintf("  %s: UNKNOWN（git log %s..%s 执行失败）%s", a.Repo, a.Verified, branch, note)}, Note: "git-error"}
	}
	diffCmd := fmt.Sprintf("    查看：git -C %s diff %s %s -- %s", local, a.Verified, branch, strings.Join(a.Watch, " "))
	var lines []string
	status := Fresh
	checks := map[string]string{}
	var claims []ClaimCount
	if len(changed) > 0 || len(missing) > 0 {
		cache := map[string]*string{}
		for _, c := range a.Claims {
			text, ok := cache[c.File]
			if !ok {
				text = gitx.FileAt(local, branch, c.File)
				cache[c.File] = text
			}
			n := core.CountFingerprint(text, c.Fingerprint)
			claims = append(claims, ClaimCount{c, n})
			id := index.ClaimID(a.Repo, a.Verified, c)
			checks[id] = Changed
			if n == 1 && !failed[a.Repo] {
				old, ok := cache["old:"+c.File]
				if !ok {
					old = gitx.FileAt(local, a.Verified, c.File)
					cache["old:"+c.File] = old
				}
				if equalClaimLine(old, text, c.Fingerprint) {
					checks[id] = Fresh
				}
			}
		}
	}
	switch {
	case len(gone) > 0 && len(gone) == len(plain) && len(plain) == len(a.Watch):
		status = Gone
		lines = append(lines, fmt.Sprintf("  %s: GONE，关注的文件在 %s 上都不存在了：%s%s", a.Repo, branch, strings.Join(gone, " "), note))
	case len(missing) > 0: // 有文件被删或重命名：一定要人看
		status = Changed
		lines = append(lines, fmt.Sprintf("  %s: CHANGED，%s..%s 之间有 %d 个提交触及关注路径%s", a.Repo, a.Verified, branch, len(changed), note))
		for _, c := range changed {
			lines = append(lines, "    "+c)
		}
		for _, p := range missing {
			if moved[p] != "" {
				lines = append(lines, fmt.Sprintf("    %s → %s", p, moved[p]))
			} else {
				lines = append(lines, fmt.Sprintf("    %s 已删除", p))
			}
		}
		lines = append(lines, diffCmd)
	case len(changed) > 0:
		var blob *string
		if len(claims) == 0 {
			if t, ok := gitx.DiffText(local, a.Verified, branch, a.Watch); ok {
				blob = &t
			}
		}
		var reasons []string
		status, reasons = Judge(claims, idents, blob)
		if status == Touched {
			for _, state := range checks {
				if state == Changed {
					status = Changed
					reasons = []string{"指纹所在整行发生变化或未能独立核实"}
					break
				}
			}
		}
		// 改动没碰到条目提到的东西，但新加了对外可见的名字（字段、变量、配置键）而条目一个字没写：
		// 这正是“条目写成后才有、或写的时候就漏了”的事实，不能当 TOUCHED 静默放过
		if status == Touched {
			if added := audit.NewNames(local, a.Verified, branch, a.Watch, e); len(added) > 0 {
				status = Changed
				if len(added) > 8 {
					added = added[:8]
				}
				reasons = append(reasons, "新加了条目没写的名字："+strings.Join(added, "、")+"（看是否要补进条目；无关的用 `codecairn audit "+e.ID+" --ack 名字` 记下）")
			}
		}
		lines = append(lines, fmt.Sprintf("  %s: %s，%s..%s 之间有 %d 个提交触及关注路径%s", a.Repo, status, a.Verified, branch, len(changed), note))
		for _, c := range changed {
			lines = append(lines, "    "+c)
		}
		for _, r := range reasons {
			lines = append(lines, "    "+r)
		}
		lines = append(lines, diffCmd)
	default:
		lines = append(lines, fmt.Sprintf("  %s: FRESH（%s..%s）%s", a.Repo, a.Verified, branch, note))
	}
	tip := gitx.ShortHead(local, branch, 12)
	result := AnchorResult{Repo: a.Repo, Facts: checks, Status: status, Lines: lines, Commits: len(changed), From: a.Verified, To: tip, Changed: changed}
	if len(changed) > 0 && !failed[a.Repo] && len(missing) == 0 && e.S("status") == "verified" {
		result.Updates = index.RecentDeclarations(ws, a, tip, audit.Ignored(e))
	}
	return result
}

// CheckEntry 检查一个条目。fetched 记录本轮已经 fetch 过的仓库，保证一个仓库只 fetch 一次。
func CheckEntry(ws *core.Workspace, e *core.Entry, doFetch bool, fetched map[string]bool) *Result {
	if fetched == nil {
		fetched = map[string]bool{}
	}
	res := &Result{Entry: e, FetchFailed: map[string]bool{}}
	va, _ := core.Str(e.Get("verified_at"))
	if e.Get("verified_at") != nil && va == "" {
		va = core.PyStr(e.Get("verified_at"))
	}
	res.AgedDays = UnverifiableAge(&EntryStatus{VerifiedAt: va, Unverifiable: len(core.AsList(e.Get("unverifiable"))),
		UnverifiableDays: ws.Settings.Fresh.UnverifiableDays}, time.Now())
	var idents []string
	loaded := false
	for _, a := range e.Watched() {
		if !loaded && len(a.Claims) == 0 {
			idents, loaded = e.Identifiers(), true
		}
		res.Anchors = append(res.Anchors, checkAnchor(ws, e, a, doFetch, fetched, res.FetchFailed, idents))
	}
	return res
}

// FormatOne 是单个条目检查结果的文本。
func FormatOne(r *Result) string {
	e := r.Entry
	out := []string{fmt.Sprintf("%s %s（status: %s，verified_at: %s）", r.Status(), e.ID, e.S("status"), e.S("verified_at"))}
	out = append(out, r.Lines()...)
	if unv := core.AsList(e.Get("unverifiable")); len(unv) > 0 {
		head := "本机验证不到，需要提醒用户："
		if r.AgedDays > 0 {
			head = fmt.Sprintf("本机验证不到、已 %d 天没复核（verified_at %s），用前和用户确认：", r.AgedDays, e.S("verified_at"))
		}
		out = append(out, head)
		for _, u := range unv {
			out = append(out, "  - "+u)
		}
	}
	return strings.Join(out, "\n")
}

// ---------- freshness.json：给 hook 读的巡检结果 ----------

// AnchorStatus 是 freshness.json 里一个锚点的结果。
type AnchorStatus struct {
	Repo    string `json:"repo"`
	Status  string `json:"status"`
	Commits int    `json:"commits"`
	Note    string `json:"note"`
}

// EntryStatus 是 freshness.json 里一个条目的结果。
type EntryStatus struct {
	Updates    []match.Source    `json:"updates,omitempty"`
	Facts      map[string]string `json:"facts,omitempty"`
	Status     string            `json:"status"`
	VerifiedAt string            `json:"verified_at"`
	Anchors    []AnchorStatus    `json:"anchors"`
	CheckedAt  string            `json:"checked_at"`
	// Unverifiable 是条目里代码查不到的前提有几条；UnverifiableDays 是巡检时的提醒阈值（fresh.unverifiable_days）。
	// 这部分 git 判断不了，只能按核实日期老化。
	Unverifiable     int    `json:"unverifiable,omitempty"`
	UnverifiableDays int    `json:"unverifiable_days,omitempty"`
	VerifiedBy       string `json:"verified_by,omitempty"`
	// Dormant：过期了，又 fresh.dormant_days 天没被用到。不弹通知、不自动复核；一被用到下次巡检就醒
	Dormant bool `json:"dormant,omitempty"`
}

// IsDormant 判断一个过期条目是否休眠：最近一次被提示命中在 days 天前；从没命中过时，
// 要求命中记录已经攒够 days 天、且条目核实日期也在 days 天前（新功能刚上、新写的条目不算）。
func IsDormant(id, status, verifiedAt string, u ledger.Usage, days int, now time.Time) bool {
	if days <= 0 || (status != Changed && status != Touched && status != Gone) {
		return false
	}
	cutoff := now.AddDate(0, 0, -days)
	if last, ok := u.Last[id]; ok {
		return last.Before(cutoff)
	}
	if u.Since.IsZero() || !u.Since.Before(cutoff) || len(verifiedAt) < 10 {
		return false
	}
	t, err := time.ParseInLocation("2006-01-02", verifiedAt[:10], now.Location())
	return err == nil && t.Before(cutoff)
}

// UnverifiableAge 返回代码查不到的前提超期了几天（超过阈值才算，按 verified_at 算）；没超期或不适用时为 0。
func UnverifiableAge(st *EntryStatus, now time.Time) int {
	if st == nil || st.Unverifiable == 0 || st.UnverifiableDays <= 0 || len(st.VerifiedAt) < 10 {
		return 0
	}
	t, err := time.ParseInLocation("2006-01-02", st.VerifiedAt[:10], now.Location())
	if err != nil {
		return 0
	}
	days := int(now.Sub(t).Hours() / 24)
	if days < st.UnverifiableDays {
		return 0
	}
	return days
}

// StatusFile 是 freshness.json。
type StatusFile struct {
	Entries   map[string]EntryStatus `json:"entries"`
	CheckedAt string                 `json:"checked_at,omitempty"`
}

// LoadStatus 读 freshness.json；读不到时返回空结果。
func LoadStatus(ws *core.Workspace) *StatusFile {
	sf := &StatusFile{Entries: map[string]EntryStatus{}}
	data, err := os.ReadFile(ws.State("freshness.json"))
	if err == nil && json.Unmarshal(data, sf) == nil && sf.Entries != nil {
		return sf
	}
	return &StatusFile{Entries: map[string]EntryStatus{}}
}

// SaveStatus 把检查结果写进 freshness.json；replace 时整份替换（全量巡检）。
func SaveStatus(ws *core.Workspace, results []*Result, replace bool) error {
	sf := &StatusFile{Entries: map[string]EntryStatus{}}
	if !replace {
		sf = LoadStatus(ws)
	}
	now := time.Now()
	sf.CheckedAt = now.Format(time.RFC3339)
	usage := ledger.LoadUsage(ws, now)
	for _, r := range results {
		va := ""
		if v := r.Entry.Get("verified_at"); v != nil {
			va = core.PyStr(v)
		}
		checks := map[string]string{}
		var updates []match.Source
		as := make([]AnchorStatus, 0, len(r.Anchors))
		for _, a := range r.Anchors {
			updates = append(updates, a.Updates...)
			as = append(as, AnchorStatus{a.Repo, a.Status, a.Commits, a.Note})
			for key, state := range a.Facts {
				checks[key] = state
			}
		}
		by, _ := core.Str(r.Entry.Get("verified_by"))
		sf.Entries[r.Entry.ID] = EntryStatus{Updates: updates, Facts: checks, Status: r.Status(), VerifiedAt: va, Anchors: as, CheckedAt: sf.CheckedAt,
			Unverifiable: len(core.AsList(r.Entry.Get("unverifiable"))), UnverifiableDays: ws.Settings.Fresh.UnverifiableDays, VerifiedBy: by,
			Dormant: IsDormant(r.Entry.ID, r.Status(), va, usage, ws.Settings.Fresh.DormantDays, now)}
	}
	return index.WriteJSONAtomic(ws.State("freshness.json"), sf)
}

// CheckAll 检查全部条目，写 last-check.txt 和 freshness.json；doNotify 时只在需要人看时弹通知（TOUCHED 不算）。
func CheckAll(ws *core.Workspace, store *core.Store, doFetch, doNotify bool, prog string) (string, []*Result, error) {
	entries, err := store.Entries("", false)
	if err != nil {
		return "", nil, err
	}
	fetched, failed := map[string]bool{}, map[string]bool{}
	var results []*Result
	for _, e := range entries {
		r := CheckEntry(ws, e, doFetch, fetched)
		for k := range r.FetchFailed {
			failed[k] = true
		}
		results = append(results, r)
	}
	counts := map[string]int{}
	for _, r := range results {
		counts[r.Status()]++
	}
	head := fmt.Sprintf("%s 巡检 %s：%d 条，FRESH %d，CHANGED %d，UNKNOWN %d", prog, time.Now().Format("2006-01-02 15:04"),
		len(results), counts[Fresh], counts[Changed], counts[Unknown])
	if counts[Touched] > 0 {
		head += fmt.Sprintf("，TOUCHED %d", counts[Touched])
	}
	if counts[Gone] > 0 {
		head += fmt.Sprintf("，GONE %d", counts[Gone])
	}
	var aged []string
	for _, r := range results {
		if r.AgedDays > 0 {
			aged = append(aged, r.Entry.ID)
		}
	}
	if len(aged) > 0 {
		head += fmt.Sprintf("；代码查不到的前提超过 %d 天没复核：%s", ws.Settings.Fresh.UnverifiableDays, strings.Join(aged, "、"))
	}
	out := []string{head}
	if len(failed) > 0 {
		out = append(out, "fetch 失败的仓库（结果基于本地已有的远端引用，可能不是最新）："+strings.Join(sortedKeys(failed), "、"))
	}
	for _, r := range results {
		out = append(out, fmt.Sprintf("%s %s（verified_at: %s）", r.Status(), r.Entry.ID, r.Entry.S("verified_at")))
		if r.Status() != Fresh {
			out = append(out, r.Lines()...)
		}
	}
	report := strings.Join(out, "\n")
	if err := os.MkdirAll(ws.StateDir(), 0o755); err != nil {
		return "", nil, err
	}
	reportPath := ws.State("last-check.txt")
	if err := os.WriteFile(reportPath, []byte(report+"\n"), 0o644); err != nil {
		return "", nil, err
	}
	if err := SaveStatus(ws, results, true); err != nil {
		return "", nil, err
	}
	RecordFetches(ws, fetched, time.Now())
	RecordLag(ws, repoNames(ws, fetched), time.Now())
	if n := len(dormantIDs(ws)); n > 0 {
		report = strings.Replace(report, head, head+fmt.Sprintf("；其中 %d 条过期又 %d 天没用到，休眠（不提醒、不自动复核）", n, ws.Settings.Fresh.DormantDays), 1)
		_ = os.WriteFile(reportPath, []byte(report+"\n"), 0o644)
	}
	if doNotify {
		if !NotifyStale(ws, prog) && len(failed) > 0 && len(failed) == len(fetched) {
			Notify(prog+" 巡检没能联网", "所有仓库 fetch 失败（VPN？），结果基于本地引用。详情见 "+core.Display(reportPath), ws, "")
		}
	}
	return report, results, nil
}

func dormantIDs(ws *core.Workspace) []string {
	var out []string
	for id, st := range LoadStatus(ws).Entries {
		if st.Dormant {
			out = append(out, id)
		}
	}
	sortStrings(out)
	return out
}

// NeedsHuman 是 freshness.json 里还要人复核的条目：CHANGED、GONE、UNKNOWN，休眠的不算（TOUCHED 依据还在，也不算）。
func NeedsHuman(ws *core.Workspace) []string {
	var out []string
	for id, st := range LoadStatus(ws).Entries {
		if st.Status != Fresh && st.Status != Touched && !st.Dormant {
			out = append(out, id)
		}
	}
	sortStrings(out)
	return out
}

// NotifyStale 按 freshness.json 当前状态弹“需要复核”的通知（定时任务在自动复核之后再调用，只提醒剩下的）。
// 有要提醒的返回 true。
func NotifyStale(ws *core.Workspace, prog string) bool {
	bad := NeedsHuman(ws)
	if len(bad) == 0 {
		return false
	}
	Notify(fmt.Sprintf("%s 巡检：%d 条需要复核", prog, len(bad)), strings.Join(bad, "、")+"。点开看需要复核的条目（详情也在 "+core.Display(ws.State("last-check.txt"))+"）", ws, "entries")
	return true
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sortStrings(out)
	return out
}
