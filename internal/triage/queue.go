package triage

import (
	"bufio"
	"encoding/json"
	"os"
	"time"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/decide"
)

// Queue 是排队等 AI 处理的：候选（含草稿里待核实的）和代码变了的条目。只读文件，不调模型。
type Queue struct {
	Pending  int     // 等分诊的候选；分诊没开 auto 时是 0
	PerItem  float64 // 最近 7 天平均每条候选花多少美元，没有记录时是 0
	Stale    int     // 等复核的过期条目；复核没开 auto 时是 0
	PerStale float64 // 最近 7 天平均每条过期条目花多少美元（含第二遍），没有记录时是 0
	Today    float64 // 今天分诊和复核已经花了多少美元，所有知识库合计
}

// LoadQueue 数一遍现在排队的。
func LoadQueue(ws *core.Workspace, store *core.Store, now time.Time) Queue {
	since := now.AddDate(0, 0, -7)
	q := Queue{Stale: len(AutoReverify(ws, store)), PerStale: perStale(ws, since)}
	n, per := Backlog(ws, store, since)
	q.PerItem = per
	if decide.Mode(ws.Settings.Triage.Mode, ws.Settings.Triage.Auto) == decide.Auto {
		q.Pending = n
	}
	q.Today = (&Triager{WS: ws}).spentBefore(now).day
	return q
}

// perStale 是 since 以来复核完一条平均花多少：推迟过的，几次的花费都算在它头上。
func perStale(ws *core.Workspace, since time.Time) float64 {
	f, err := os.Open(ws.State(ReverifyLog))
	if err != nil {
		return 0
	}
	defer f.Close()
	cost, done := 0.0, 0
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		var r ReverifyRecord
		if json.Unmarshal(sc.Bytes(), &r) != nil {
			continue
		}
		if at, err := time.Parse(time.RFC3339, r.Time); err != nil || at.Before(since) || r.CostUSD == 0 {
			continue
		}
		cost += r.CostUSD
		if r.Action != "defer" {
			done++
		}
	}
	if done == 0 {
		return 0
	}
	return cost / float64(done)
}
