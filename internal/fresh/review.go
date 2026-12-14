package fresh

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/gitx"
	"github.com/Episkey-G/codecairn/internal/ledger"
)

// ---------- 复核水位 ----------
//
// 核实点是“这条条目对照代码看到了哪里”。stamp 以前把所有锚点一律推到远端最新，
// 没读过的提交也一起算成已复核，条目就此看起来新鲜。现在像代码评审一样把认可钉在看过的那个版本上：
// `codecairn check` 列出 old..head 之间触及关注路径的提交时记一张回执；stamp 时这段里的每个提交
// 要么回执列过，要么复核结论里写了它的提交号。回执之后又来的提交没人看过，锚点只推进到回执的位置；
// 一个都没看过的锚点原地不动。没有触及关注路径的提交不用看，照常推到最新。

// ReviewLog 是复核回执：state/review-receipts.jsonl。
const ReviewLog = "review-receipts.jsonl"

// ReceiptTTL 是回执的有效期：太久以前的 check 不算这次复核。
const ReceiptTTL = 24 * time.Hour

// Receipt 是一次 check 给 Agent 看过的一段提交。
type Receipt struct {
	Time    string   `json:"time"`
	Entry   string   `json:"entry"`
	Repo    string   `json:"repo"`
	From    string   `json:"from"`
	To      string   `json:"to"`
	Commits []string `json:"commits"`
}

// RecordReceipts 把一次 check 的结果记成回执（只记有比对范围的锚点）。
func RecordReceipts(ws *core.Workspace, r *Result) {
	for _, a := range r.Anchors {
		if a.From == "" || a.To == "" {
			continue
		}
		var hs []string
		for _, c := range a.Changed {
			if f := strings.Fields(c); len(f) > 0 {
				hs = append(hs, f[0])
			}
		}
		ledger.Append(ws, ReviewLog, Receipt{Time: ledger.UTC(), Entry: r.Entry.ID, Repo: a.Repo, From: a.From, To: a.To, Commits: hs})
	}
}

func loadReceipts(ws *core.Workspace, id, repo string, now time.Time) []Receipt {
	f, err := os.Open(ws.State(ReviewLog))
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []Receipt
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 8*1024*1024)
	for sc.Scan() {
		var r Receipt
		if json.Unmarshal(sc.Bytes(), &r) != nil || r.Entry != id || r.Repo != repo {
			continue
		}
		if t, err := time.Parse(time.RFC3339, r.Time); err == nil && now.Sub(t) <= ReceiptTTL {
			out = append(out, r)
		}
	}
	return out
}

// sameCommit 比较两个可能长短不一的提交号。
func sameCommit(a, b string) bool {
	if len(a) < 7 || len(b) < 7 {
		return a == b && a != ""
	}
	return strings.HasPrefix(a, b) || strings.HasPrefix(b, a)
}

// mentioned 判断复核结论里有没有写这个提交号（至少 7 位）。
func mentioned(note, hash string) bool {
	if len(hash) < 7 {
		return false
	}
	return strings.Contains(note, hash[:7])
}

func hashes(lines []string) []string {
	var out []string
	for _, l := range lines {
		if f := strings.Fields(l); len(f) > 0 {
			out = append(out, f[0])
		}
	}
	return out
}

// GateReviewed 按复核水位收紧 heads（就地修改），返回说明。被扣下的锚点从 heads 里去掉，保留原核实点。
func GateReviewed(ws *core.Workspace, e *core.Entry, heads *Heads, note string, now time.Time) []string {
	watch := map[string][]string{}
	for _, a := range e.Anchors {
		watch[a.Repo] = append(watch[a.Repo], a.Watch...)
	}
	var msgs, keep []string
	for _, repo := range heads.Repos {
		h := heads.By[repo]
		local := ws.Repos[repo]
		if h.Old == "" || sameCommit(h.Old, h.New) || len(watch[repo]) == 0 {
			keep = append(keep, repo)
			continue
		}
		lines, ok := gitx.LogPaths(local, h.Old, h.New, watch[repo])
		if !ok {
			msgs = append(msgs, fmt.Sprintf("%s 留在 %s：git log %s..%s 失败，判断不了哪些提交看过", repo, h.Old, h.Old, h.New))
			delete(heads.By, repo)
			continue
		}
		receipts := loadReceipts(ws, e.ID, repo, now)
		seen := func(c string) bool {
			if mentioned(note, c) {
				return true
			}
			for _, r := range receipts {
				for _, x := range r.Commits {
					if sameCommit(x, c) {
						return true
					}
				}
			}
			return false
		}
		var unseen []string
		for _, c := range hashes(lines) {
			if !seen(c) {
				unseen = append(unseen, c)
			}
		}
		if len(unseen) == 0 {
			keep = append(keep, repo)
			continue
		}
		// 水位：最近一张从核实点出发的回执看到了哪里；没看过的提交都在它之后，就推进到那里
		var mark string
		for _, r := range receipts {
			if sameCommit(r.From, h.Old) && !sameCommit(r.To, h.Old) {
				mark = r.To
			}
		}
		if mark != "" {
			after, ok := gitx.LogPaths(local, mark, h.New, watch[repo])
			inAfter := map[string]bool{}
			for _, c := range hashes(after) {
				inAfter[c] = true
			}
			all := ok
			for _, c := range unseen {
				if !inAfter[c] {
					all = false
				}
			}
			if all {
				heads.By[repo] = Head{Old: h.Old, New: mark}
				keep = append(keep, repo)
				msgs = append(msgs, fmt.Sprintf("%s 只推进到 %s：之后还有 %d 个提交没复核（%s），再跑 `codecairn check %s`", repo, mark, len(unseen), strings.Join(unseen, " "), e.ID))
				continue
			}
		}
		delete(heads.By, repo)
		msgs = append(msgs, fmt.Sprintf("%s 留在 %s：有 %d 个提交没复核（%s）。先 `codecairn check %s` 读 diff，或在 --note 里写明看过的提交号", repo, h.Old, len(unseen), strings.Join(unseen, " "), e.ID))
	}
	heads.Repos = keep
	return msgs
}
