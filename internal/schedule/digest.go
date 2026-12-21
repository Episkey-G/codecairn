package schedule

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/Episkey-G/codecairn/internal/claim"
	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/fresh"
	"github.com/Episkey-G/codecairn/internal/inbox"
	"github.com/Episkey-G/codecairn/internal/organize"
	"github.com/Episkey-G/codecairn/internal/triage"
)

// 周摘要：每周一次（默认周五 18:00）告诉人这一周 codecairn 自己做了什么、还剩什么要人做。
// 平时有事才通知（体检出错、要复核）；周摘要是唯一一条“例行”通知，点开直接到要处理的页面。

// DefaultDigest 是周摘要的默认时间。
const DefaultDigest = "fri 18:00"

var weekdays = map[string]time.Weekday{"sun": time.Sunday, "mon": time.Monday, "tue": time.Tuesday, "wed": time.Wednesday,
	"thu": time.Thursday, "fri": time.Friday, "sat": time.Saturday}

// ParseDigest 解析 "fri 18:00"；"off" 返回 ok=false。
func ParseDigest(spec string) (wd time.Weekday, hh, mm int, ok bool, err error) {
	spec = strings.ToLower(strings.TrimSpace(spec))
	if spec == "off" || spec == "none" {
		return 0, 0, 0, false, nil
	}
	day, at, found := strings.Cut(spec, " ")
	w, known := weekdays[strings.TrimSpace(day)]
	if !found || !known {
		return 0, 0, 0, false, core.Errorf("--digest 要写成 \"fri 18:00\"（星期用 mon…sun 的前三个字母），或 off 关闭")
	}
	if hh, mm, err = ParseAt(strings.TrimSpace(at)); err != nil {
		return 0, 0, 0, false, core.Errorf("--digest 要写成 \"fri 18:00\"：%v", err)
	}
	return w, hh, mm, true, nil
}

// digestSlot 是 now 之前（含）最近一次周摘要的时间点。
func digestSlot(wd time.Weekday, hh, mm int, now time.Time) time.Time {
	t := time.Date(now.Year(), now.Month(), now.Day(), hh, mm, 0, 0, now.Location())
	back := (int(now.Weekday()) - int(wd) + 7) % 7
	t = t.AddDate(0, 0, -back)
	if t.After(now.Add(CatchUpSlack)) {
		t = t.AddDate(0, 0, -7)
	}
	return t
}

// DigestDue 判断该不该发周摘要：最近一次时间点已过，安装早于它，且上次周摘要早于它（错过了就在下次运行时补发）。
func DigestDue(spec, installedAt, lastAt string, now time.Time) bool {
	wd, hh, mm, on, err := ParseDigest(spec)
	if err != nil || !on {
		return false
	}
	slot := digestSlot(wd, hh, mm, now).Add(-CatchUpSlack)
	if t, err := time.Parse(time.RFC3339, installedAt); err == nil && !t.Before(slot) {
		return false
	}
	if t, err := time.Parse(time.RFC3339, lastAt); err == nil && !t.Before(slot) {
		return false
	}
	return true
}

// DigestLast 读上次周摘要的时间（知识库的 state/digest-last.json）。
func DigestLast(ws *core.Workspace) string {
	b, err := os.ReadFile(ws.State("digest-last.json"))
	if err != nil {
		return ""
	}
	var d struct {
		At string `json:"at"`
	}
	_ = json.Unmarshal(b, &d)
	return d.At
}

// Week 是一周的汇总。
type Week struct {
	Since                          time.Time
	Merged, Corrected, Archived    int
	Held, Rechecked, Fixed         int
	Created, Drafted, Promoted     int
	Disputed                       int
	CostUSD                        float64
	NeedsYou, Conflicts, Proposals int
	Unclaimed                      int
	// Organized 是整理自动合并的重复条目；EntryConflicts 是条目之间还没解决的矛盾
	Organized      int
	EntryConflicts []organize.Conflict
}

// Summarize 汇总 since 以来自动做了什么（撤回过的不算），以及现在要人处理的。
func Summarize(ws *core.Workspace, since time.Time) Week {
	w := Week{Since: since}
	undone := map[string]bool{}
	type rec struct {
		Time, ID, Action string
		Cost             float64 `json:"cost_usd"`
	}
	var trs []rec
	eachLine(ws.State(inbox.TriageLog), func(b []byte) {
		var r rec
		if json.Unmarshal(b, &r) == nil {
			if r.Action == "undo" {
				undone[r.ID] = true
			}
			trs = append(trs, r)
		}
	})
	for _, r := range trs {
		t, err := time.Parse(time.RFC3339, r.Time)
		if err != nil || t.Before(since) {
			continue
		}
		w.CostUSD += r.Cost
		if undone[r.ID] {
			continue
		}
		switch r.Action {
		case "create":
			w.Created++
		case "draft":
			w.Drafted++
		case "promote":
			w.Promoted++
		case "dispute":
			w.Disputed++
		case "merge":
			w.Merged++
		case "supersede":
			w.Corrected++
		case "archive", "expire", "dedupe":
			w.Archived++
		case "hold":
			w.Held++
		}
	}
	eachLine(ws.State(triage.ReverifyLog), func(b []byte) {
		var r rec
		if json.Unmarshal(b, &r) != nil {
			return
		}
		if t, err := time.Parse(time.RFC3339, r.Time); err != nil || t.Before(since) {
			return
		}
		w.CostUSD += r.Cost
		switch r.Action {
		case "stamp":
			w.Rechecked++
		case "update":
			w.Fixed++
		}
	})
	for _, p := range organize.LoadState(ws).Pairs {
		if t, err := time.Parse(time.RFC3339, p.Time); err == nil && !t.Before(since) && p.Merged != "" {
			w.Organized++
		}
	}
	w.EntryConflicts = organize.Conflicts(ws)
	_, w.Conflicts, w.NeedsYou = inbox.Pending(ws)
	if uc := core.LoadUserConfig(); !uc.AutoKB { // 自动认领开着时不再为没 remote 的本地仓库问人
		w.Unclaimed = len(claim.Pending(uc))
	}
	return w
}

func eachLine(path string, fn func([]byte)) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		fn(sc.Bytes())
	}
}

// Message 是通知正文。
func (w Week) Message() string {
	var did []string
	for _, x := range []struct {
		n int
		s string
	}{{w.Created, "新建条目 %d 条"}, {w.Drafted, "新建草稿 %d 条"}, {w.Promoted, "草稿转正 %d 条"}, {w.Merged, "并入 %d 条"}, {w.Organized, "合并重复条目 %d 对"}, {w.Corrected, "改正 %d 处"}, {w.Fixed, "按代码更新 %d 条"}, {w.Rechecked, "复核 %d 条仍成立"},
		{w.Disputed, "标注有出入 %d 处"}, {w.Archived, "归档 %d 条"}, {w.Held, "搁置 %d 条没核实的"}} {
		if x.n > 0 {
			did = append(did, fmt.Sprintf(x.s, x.n))
		}
	}
	msg := "本周自动：" + strings.Join(did, "、")
	if len(did) == 0 {
		msg = "本周没有新的自动处理"
	}
	if w.CostUSD > 0 {
		msg += fmt.Sprintf("（$%.2f）", w.CostUSD)
	}
	var need []string
	if w.NeedsYou > 0 {
		s := fmt.Sprintf("%d 条候选", w.NeedsYou)
		if w.Conflicts > 0 {
			s += fmt.Sprintf("（%d 条和条目矛盾）", w.Conflicts)
		}
		need = append(need, s)
	}
	if n := len(w.EntryConflicts); n > 0 {
		s := fmt.Sprintf("%d 对条目说法矛盾（", n)
		for i, c := range w.EntryConflicts {
			if i == 3 {
				s += "…"
				break
			}
			if i > 0 {
				s += "；"
			}
			s += c.A + " ↔ " + c.B
		}
		need = append(need, s+"，codecairn organize --conflicts）")
	}
	if w.Unclaimed > 0 {
		need = append(need, fmt.Sprintf("%d 个仓库待认领（codecairn claim）", w.Unclaimed))
	}
	if len(need) == 0 {
		return msg + "。没有要你处理的。"
	}
	return msg + "。要你看：" + strings.Join(need, "、") + "。"
}

// SendDigest 发一个知识库的周摘要，记下时间，返回正文。
func SendDigest(ws *core.Workspace, prog string, now time.Time) string {
	since := now.AddDate(0, 0, -7)
	if t, err := time.Parse(time.RFC3339, DigestLast(ws)); err == nil && t.After(since) {
		since = t
	}
	w := Summarize(ws, since)
	msg := w.Message()
	view := "overview"
	if w.NeedsYou > 0 {
		view = "inbox"
	}
	fresh.Notify(prog+" 本周", msg, ws, view)
	b, _ := json.Marshal(map[string]string{"at": now.Format(time.RFC3339), "message": msg})
	_ = os.WriteFile(ws.State("digest-last.json"), append(b, '\n'), 0o644)
	return msg
}
