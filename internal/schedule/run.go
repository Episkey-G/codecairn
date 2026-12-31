package schedule

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Episkey-G/codecairn/internal/agentmem"
	"github.com/Episkey-G/codecairn/internal/audit"
	"github.com/Episkey-G/codecairn/internal/auditrun"
	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/decide"
	"github.com/Episkey-G/codecairn/internal/distill"
	"github.com/Episkey-G/codecairn/internal/feedback"
	"github.com/Episkey-G/codecairn/internal/fresh"
	"github.com/Episkey-G/codecairn/internal/ledger"
	"github.com/Episkey-G/codecairn/internal/lint"
	"github.com/Episkey-G/codecairn/internal/organize"
	"github.com/Episkey-G/codecairn/internal/triage"
	"github.com/Episkey-G/codecairn/internal/tune"
)

// Target 是一次巡检要处理的知识库。
type Target struct{ Name, Root string }

// Targets 是要巡检的知识库：给了 root 就只有它；否则是用户配置里登记的全部（按真实路径去重）。
func Targets(root string) []Target {
	if root != "" {
		return []Target{{Name: filepath.Base(root), Root: core.RealPath(root)}}
	}
	var out []Target
	for _, w := range core.LoadWorkspaces() {
		out = append(out, Target{w.Name, w.Root})
	}
	return out
}

// LockTTL 之内上一次巡检的锁还在，就跳过这次（上次还没跑完，或刚手动跑过）；超过就当它崩了，接着跑。
const LockTTL = time.Hour

// Last 是一个知识库最近一次定时巡检的结果，写在它的 state/schedule-last.json。
type Last struct {
	At       string `json:"at"`
	OK       bool   `json:"ok"`
	Check    string `json:"check,omitempty"`
	Lint     string `json:"lint,omitempty"`
	Distill  string `json:"distill,omitempty"`
	Triage   string `json:"triage,omitempty"`
	Reverify string `json:"reverify,omitempty"`
	Tune     string `json:"tune,omitempty"`
	Feedback string `json:"feedback,omitempty"`
	Audit    string `json:"audit,omitempty"`
	Memory   string `json:"memory,omitempty"`
	Organize string `json:"organize,omitempty"`
	Sync     string `json:"sync,omitempty"`
	Error    string `json:"error,omitempty"`
}

// RunsLog 是历次定时巡检的结果，一次一行。
const RunsLog = "schedule-runs.jsonl"

// LoadLast 读一个知识库最近一次定时巡检的结果；没有时返回 nil。
func LoadLast(ws *core.Workspace) *Last {
	b, err := os.ReadFile(ws.State("schedule-last.json"))
	if err != nil {
		return nil
	}
	var l Last
	if json.Unmarshal(b, &l) != nil {
		return nil
	}
	return &l
}

func openKB(root string) (*core.Workspace, error) {
	ws, err := core.NewWorkspace(root, nil)
	if err != nil {
		return nil, err
	}
	if !core.IsFile(filepath.Join(root, core.ConfigName)) {
		return nil, core.Errorf("%s 里没有 %s，不像一个知识库（用户配置里登记的路径还对吗？）", root, core.ConfigName)
	}
	return ws, nil
}

// ShortestFirst 把排队少的知识库排在前面：花费上限是合计的，积压多的先做会把当天的都用完，别的库轮不到。
func ShortestFirst(ts []Target) []Target {
	n := map[string]int{}
	for _, t := range ts {
		if ws, err := core.NewWorkspace(t.Root, nil); err == nil {
			q := triage.LoadQueue(ws, &core.Store{WS: ws}, time.Now())
			n[t.Root] = q.Pending + q.Stale
		}
	}
	sort.SliceStable(ts, func(i, j int) bool { return n[ts[i].Root] < n[ts[j].Root] })
	return ts
}

// Drain 在两次每日巡检之间处理排队的候选和过期条目，不做巡检的其他步骤。和巡检用同一把锁，不会同时跑两份。
// 没有排队的、今天的花费到了上限时什么都不做，不调模型。结果记在各自的日志里，不算一次巡检。
func Drain(root string, ask triage.Asker, out func(string)) error {
	ws, err := openKB(root)
	if err != nil {
		return err
	}
	store := &core.Store{WS: ws}
	q := triage.LoadQueue(ws, store, time.Now())
	if q.Pending+q.Stale == 0 {
		return nil
	}
	if max := core.MaxUSDPerDay(); max > 0 && q.Today >= max {
		out(fmt.Sprintf("还有 %d 条候选、%d 条过期条目在排队，今天的花费到了上限 $%.2f，明天接着处理", q.Pending, q.Stale, max))
		return nil
	}
	if ask == nil && distill.ClaudeBin() == "" {
		return core.Errorf("有排队的要处理，但找不到 claude 命令")
	}
	release, held := lock(ws.State("schedule.lock"))
	if held {
		return core.Errorf("上一次还没跑完，这次跳过")
	}
	defer release()
	if q.Pending > 0 {
		sum, err := triage.New(ws, store, ask).Run(out)
		if err != nil {
			return err
		}
		out(triage.Format(sum, false))
	}
	if q.Stale > 0 {
		sum, err := triage.New(ws, store, ask).Reverify(nil, out)
		if err != nil {
			return err
		}
		out(triage.FormatReverify(sum, false))
	}
	return nil
}

// RunOne 巡检一个知识库：check --all（会 fetch，0 token）→ lint → 开了 distill 才调模型。
// 每一步失败都记下来接着做下一步；结果写进该库的 state/schedule-last.json，并追加一行到 state/schedule.log。
func RunOne(root string, withDistill bool, prog string, out func(string)) (*Last, error) {
	ws, err := openKB(root)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(ws.StateDir(), 0o755); err != nil {
		return nil, err
	}
	release, held := lock(ws.State("schedule.lock"))
	if held {
		return nil, core.Errorf("上一次巡检还没结束（%s 不到 %v），这次跳过", core.Display(ws.State("schedule.lock")), LockTTL)
	}
	defer release()

	store := &core.Store{WS: ws}
	last := &Last{At: time.Now().Format(time.RFC3339), OK: true}
	var errs []string

	// 会自动复核时，“需要复核”的通知等复核完再弹，只提醒剩下要人看的
	triageMode := decide.Mode(ws.Settings.Triage.Mode, ws.Settings.Triage.Auto)
	reverifyMode := decide.Mode(ws.Settings.Reverify.Mode, ws.Settings.Reverify.Auto)
	reverify := withDistill && reverifyMode == decide.Auto
	report, _, err := fresh.CheckAll(ws, store, true, !reverify, prog)
	if err != nil {
		errs = append(errs, "check："+err.Error())
	} else {
		last.Check = strings.SplitN(report, "\n", 2)[0]
		out(last.Check)
	}

	fs, err := lint.Run(ws, store)
	if err != nil {
		errs = append(errs, "lint："+err.Error())
	} else {
		last.Lint = lint.Summary(fs)
		out(last.Lint)
		for _, f := range fs {
			out("  " + f.String())
		}
		if n := lint.Errors(fs); n > 0 {
			fresh.Notify(fmt.Sprintf("%s 体检：%d 个错误", prog, n), fmt.Sprintf("点开看体检结果（或运行 %s --root %s lint）", prog, core.Display(root)), ws, "lint")
		}
	}

	if withDistill {
		if err := distill.Check(ws); err != nil {
			errs = append(errs, "distill："+err.Error()+"，跳过")
		} else {
			n, err := distill.New(ws, store, nil).Run("", 0, false, true, out, prog)
			if err != nil {
				errs = append(errs, "distill："+err.Error())
			} else {
				last.Distill = fmt.Sprintf("distill：处理了 %d 个来源", n)
				out(last.Distill)
			}
			// 使用反馈：该用没用、用错条目记下来（tune 补触发词），条目说错、不全写成候选卡，紧接着的分诊会核实写入
			if ws.Settings.Feedback.Auto {
				sum, err := feedback.Run(ws, store, feedback.DistillAsker(ws, store), ws.Settings.Feedback.MaxItems, false, out)
				if err != nil {
					errs = append(errs, "feedback："+err.Error())
				} else {
					last.Feedback = sum.String()
					out(last.Feedback)
				}
				// 反复被问、没有条目的提问：会话里有答案的写成候选卡，紧接着的分诊核实
				if gs, err := feedback.ReviewGaps(ws, store, feedback.DistillAsker(ws, store), out); err != nil {
					errs = append(errs, "gaps："+err.Error())
				} else if gs != (feedback.GapSummary{}) {
					out(gs.String())
				}
			}
			// 漏写审查：条目写成时就漏掉、新鲜度检查看不到的事实；新线索写成候选卡，紧接着的分诊核实
			if ws.Settings.Audit.Auto {
				sum, err := auditrun.Run(ws, store, audit.Asker(feedback.DistillAsker(ws, store)), ws.Settings.Audit.MaxEntries, out)
				if err != nil {
					errs = append(errs, "audit："+err.Error())
				} else {
					last.Audit = sum.String()
					out(last.Audit)
				}
			}
			if triageMode != decide.Off {
				t := triage.New(ws, store, nil)
				t.Observe = triageMode == decide.Observe
				sum, err := t.Run(out)
				if err != nil {
					errs = append(errs, "triage："+err.Error())
				} else {
					last.Triage = triage.Format(sum, t.Observe)
					if t.Observe {
						last.Triage = "（观察档，没写入）" + last.Triage
					}
					out(last.Triage)
				}
			}
			if reverifyMode != decide.Off {
				t := triage.New(ws, store, nil)
				t.Observe = reverifyMode == decide.Observe
				sum, err := t.Reverify(nil, out)
				if err != nil {
					errs = append(errs, "reverify："+err.Error())
				} else {
					last.Reverify = strings.SplitN(triage.FormatReverify(sum, t.Observe), "\n", 2)[0]
					if t.Observe {
						last.Reverify = "（观察档，没写入）" + last.Reverify
					}
					out(last.Reverify)
				}
			}
			// Agent 自带记忆的核对：observe（默认）只记结果，auto 在过时的笔记后面加说明
			if mode := decide.Mode(ws.Settings.Memory.Mode, false); mode != decide.Off {
				t := triage.New(ws, store, nil)
				t.Observe = mode == decide.Observe
				sum := t.CheckMemory(agentmem.Scan(ws, agentmem.Dirs{}), ws.Settings.Memory.MaxItems, out)
				if sum.Checked > 0 {
					last.Memory = triage.FormatMemory(sum, t.Observe, false)
					out(last.Memory)
				}
			}
			// 整理：包首页、大条目的当前结论、重复合并、矛盾；输入没变的不调模型
			if mode := decide.Mode(ws.Settings.Organize.Mode, false); mode != decide.Off {
				if o, err := organize.New(ws, store); err != nil {
					errs = append(errs, "organize："+err.Error())
				} else {
					o.Observe = mode == decide.Observe
					sum, err := o.Run(out)
					if err != nil {
						errs = append(errs, "organize："+err.Error())
					}
					last.Organize = sum.String()
					if o.Observe {
						last.Organize = "（观察档，没写入）" + last.Organize
					}
					out(last.Organize)
				}
			}
		}
	}
	feedback.Sync(ws) // 该用没用、用错条目：0 token，不管开没开沉淀都记
	// 补触发词：0 token，不管开没开沉淀都跑
	if mode := decide.Mode(ws.Settings.Tune.Mode, false); mode != decide.Off {
		if res, err := tune.Propose(ws, store, ws.Settings.Tune.MinSessions); err != nil {
			errs = append(errs, "tune："+err.Error())
		} else if len(res.Proposals) > 0 {
			applied := 0
			for _, p := range res.Proposals {
				if mode == decide.Auto {
					if c, skip, err := tune.Apply(ws, store, p); err == nil && skip == "" {
						applied++
						out(fmt.Sprintf("tune：%s 补触发词“%s” %s", p.ID, p.Phrase, c))
					}
					continue
				}
				seen := decide.Load(ws).Observed("tune", tune.Rule(ws.Settings.Tune.MinSessions))
				key := p.ID + "+" + p.Phrase
				if !seen[key] {
					decide.Record(ws, decide.Decision{Action: "tune", Key: key, Target: p.ID, Would: "add-trigger",
						What: "补触发词“" + p.Phrase + "”", Reason: fmt.Sprintf("%d 个会话这样问过、没被提示、之后自己打开了它；evals.md 通过 %d → %d", p.Sessions, p.EvalBefore, p.EvalAfter),
						Rule: tune.Rule(ws.Settings.Tune.MinSessions)})
				}
			}
			if mode == decide.Auto {
				last.Tune = fmt.Sprintf("tune：补了 %d 个触发词", applied)
			} else {
				last.Tune = fmt.Sprintf("tune：%d 条补触发词的提议（观察档，codecairn decisions 查看）", len(res.Proposals))
			}
			out(last.Tune)
		}
	}
	if reverify {
		fresh.NotifyStale(ws, prog)
	}

	if key, e := syncSetting(root); e != nil {
		errs = append(errs, "sync："+e.Error())
	} else if key != "" {
		if len(errs) > 0 || lint.Errors(fs) > 0 {
			last.Sync = "同步跳过，巡检或体检有错误"
		} else if last.Sync, err = Sync(root, "now"); err != nil {
			errs = append(errs, "sync："+err.Error())
			fresh.Notify(prog+" 同步失败", core.Display(root)+" "+err.Error(), ws, "obs")
		}
		if last.Sync != "" {
			out(last.Sync)
		}
	}

	if len(errs) > 0 {
		last.OK, last.Error = false, strings.Join(errs, "；")
		out(last.Error)
	}
	b, _ := json.MarshalIndent(last, "", "  ")
	_ = os.WriteFile(ws.State("schedule-last.json"), append(b, '\n'), 0o644)
	ledger.Append(ws, RunsLog, last) // 每次都留一行：可观测性页看历次运行有没有出错
	line := fmt.Sprintf("%s %s", last.At, last.Check)
	if last.Lint != "" {
		line += " | " + last.Lint
	}
	if last.Distill != "" {
		line += " | " + last.Distill
	}
	if last.Sync != "" {
		line += " | " + last.Sync
	}
	if last.Error != "" {
		line += " | 出错：" + last.Error
	}
	if f, err := os.OpenFile(ws.State("schedule.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
		fmt.Fprintln(f, line)
		f.Close()
	}
	return last, nil
}

// lock 用独占创建文件做锁；文件超过 LockTTL 就当作上次崩了没清掉，接管。
func lock(path string) (release func(), held bool) {
	for i := 0; i < 2; i++ {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err == nil {
			fmt.Fprintf(f, "%d %s\n", os.Getpid(), time.Now().Format(time.RFC3339))
			f.Close()
			// 花费上限调高后一次巡检可能超过 LockTTL：还在跑就定时更新修改时间，免得被别的巡检当成崩了接管
			stop := make(chan struct{})
			go func() {
				tick := time.NewTicker(LockTTL / 6)
				defer tick.Stop()
				for {
					select {
					case <-stop:
						return
					case now := <-tick.C:
						_ = os.Chtimes(path, now, now)
					}
				}
			}()
			return func() { close(stop); _ = os.Remove(path) }, false
		}
		fi, serr := os.Stat(path)
		if serr != nil || time.Since(fi.ModTime()) < LockTTL {
			return func() {}, true
		}
		_ = os.Remove(path)
	}
	return func() {}, true
}

// CatchUpSlack 是判断“到点了没有”“今天跑过没有”时的容差：定时器可能比设定时间早几秒触发。
const CatchUpSlack = 2 * time.Minute

// Due 判断开机或登录时要不要补跑今天这一次：今天的 at 已经过了，安装早于这个时间，且 lastAt 早于这个时间
// （lastAt 为空表示没跑过）。只补今天的，不补前几天的；返回不补的原因。
func Due(at, installedAt, lastAt string, now time.Time) (bool, string) {
	hh, mm, err := ParseAt(at)
	if err != nil {
		return false, "安装记录里的时间不对：" + at
	}
	slot := time.Date(now.Year(), now.Month(), now.Day(), hh, mm, 0, 0, now.Location()).Add(-CatchUpSlack)
	if now.Before(slot) {
		return false, fmt.Sprintf("还没到今天的 %s", at)
	}
	if t, err := time.Parse(time.RFC3339, installedAt); err == nil && !t.Before(slot) {
		return false, fmt.Sprintf("今天 %s 之后才安装，从明天开始", at)
	}
	if t, err := time.Parse(time.RFC3339, lastAt); err == nil && !t.Before(slot) {
		return false, fmt.Sprintf("今天 %s 之后已经跑过", at)
	}
	return true, ""
}
