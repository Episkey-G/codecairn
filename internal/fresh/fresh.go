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
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/Episkey-G/codecairn/internal/brand"
	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/gitx"
	"github.com/Episkey-G/codecairn/internal/index"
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
	Repo, Status string
	Lines        []string
	Commits      int
	Note         string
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

func checkAnchor(ws *core.Workspace, a core.Anchor, doFetch bool, fetched map[string]bool, failed map[string]bool, idents []string) AnchorResult {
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
		var claims []ClaimCount
		for _, c := range a.Claims {
			claims = append(claims, ClaimCount{c, core.CountFingerprint(gitx.FileAt(local, branch, c.File), c.Fingerprint)})
		}
		var blob *string
		if len(claims) == 0 {
			if t, ok := gitx.DiffText(local, a.Verified, branch, a.Watch); ok {
				blob = &t
			}
		}
		var reasons []string
		status, reasons = Judge(claims, idents, blob)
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
	return AnchorResult{Repo: a.Repo, Status: status, Lines: lines, Commits: len(changed)}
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
		res.Anchors = append(res.Anchors, checkAnchor(ws, a, doFetch, fetched, res.FetchFailed, idents))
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
	Status     string         `json:"status"`
	VerifiedAt string         `json:"verified_at"`
	Anchors    []AnchorStatus `json:"anchors"`
	CheckedAt  string         `json:"checked_at"`
	// Unverifiable 是条目里代码查不到的前提有几条；UnverifiableDays 是巡检时的提醒阈值（fresh.unverifiable_days）。
	// 这部分 git 判断不了，只能按核实日期老化。
	Unverifiable     int    `json:"unverifiable,omitempty"`
	UnverifiableDays int    `json:"unverifiable_days,omitempty"`
	VerifiedBy       string `json:"verified_by,omitempty"`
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
	sf.CheckedAt = time.Now().Format("2006-01-02T15:04:05")
	for _, r := range results {
		va := ""
		if v := r.Entry.Get("verified_at"); v != nil {
			va = core.PyStr(v)
		}
		as := make([]AnchorStatus, 0, len(r.Anchors))
		for _, a := range r.Anchors {
			as = append(as, AnchorStatus{a.Repo, a.Status, a.Commits, a.Note})
		}
		by, _ := core.Str(r.Entry.Get("verified_by"))
		sf.Entries[r.Entry.ID] = EntryStatus{Status: r.Status(), VerifiedAt: va, Anchors: as, CheckedAt: sf.CheckedAt,
			Unverifiable: len(core.AsList(r.Entry.Get("unverifiable"))), UnverifiableDays: ws.Settings.Fresh.UnverifiableDays, VerifiedBy: by}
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
	var bad []string
	for _, r := range results {
		s := r.Status()
		counts[s]++
		if s != Fresh && s != Touched {
			bad = append(bad, r.Entry.ID)
		}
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
	if doNotify {
		where := core.Display(reportPath)
		if len(bad) > 0 {
			Notify(fmt.Sprintf("%s 巡检：%d 条需要复核", prog, len(bad)), strings.Join(bad, "、")+"。详情见 "+where)
		} else if len(failed) > 0 && len(failed) == len(fetched) {
			Notify(prog+" 巡检没能联网", "所有仓库 fetch 失败（VPN？），结果基于本地引用。详情见 "+where)
		}
	}
	return report, results, nil
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sortStrings(out)
	return out
}

// Notify 发桌面通知。目前只有 macOS：装了 terminal-notifier 就用它并带上 codecairn 标志，
// 否则用 osascript（它没法换图标）；其他平台打印到 stderr，不报错。测试里可替换。
var Notify = func(title, message string) {
	if runtime.GOOS == "darwin" {
		if tn, err := exec.LookPath("terminal-notifier"); err == nil {
			args := []string{"-title", title, "-message", message, "-group", "codecairn"}
			if icon, err := brand.IconPath(); err == nil {
				args = append(args, "-contentImage", icon)
			}
			if exec.Command(tn, args...).Run() == nil {
				return
			}
		}
		q := func(s string) string { b, _ := json.Marshal(s); return string(b) }
		if exec.Command("osascript", "-e", "display notification "+q(message)+" with title "+q(title)).Run() == nil {
			return
		}
	}
	fmt.Fprintf(os.Stderr, "[%s] %s\n", title, message)
}
