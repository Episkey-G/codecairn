package gaps

import (
	"time"

	"github.com/Episkey-G/codecairn/internal/match"
)

// Need 是一条提问需不需要知识库、需要的给到了没有。
type Need string

const (
	NeedGiven   Need = "given"   // 给到了：按字面提示、后台补了原文，或者要用的条目本会话已经给过
	NeedMissed  Need = "missed"  // 知识库里有，但没给到
	NeedNone    Need = "none"    // 不需要，或者知识库里没有
	NeedUnknown Need = "unknown" // 没提示，当时还没开后台找原文，判断不了
	NeedAuto    Need = "auto"    // 不是用户在问：系统、其他 Agent 或客户端发的
)

// Asked 表示这条 prompt 是用户在问。以 < 开头的系统和 Agent 消息、斜杠命令，hook 不记原文（Q 为空）。
func Asked(r Rec) bool { return r.Event == "prompt" && r.Q != "" && !match.FromApp(r.Q) }

// Needs 给每条 prompt（按日志下标）分类。后台找原文（route.locate_model）时，模型读了全部条目和前几轮对话，
// 返回空就是“不需要或知识库里没有”；之后 Agent 自己打开了没给过的条目，说明模型判断错了，算没给到。
//
// from 是能判断的起点：第一条后台找过原文的提问的时间。这之前没提示的提问分不清要不要知识库，
// 算比例时只用 from 之后的，免得前后口径混在一起。从没开过后台找原文时 from 为零值，
// 没提示的提问除了“继续”“提交”这类指令都算没给到，比例偏低。
func Needs(recs []Rec) (needs map[int]Need, from time.Time) {
	missed := map[string]bool{}
	for _, c := range Cases(recs, time.Time{}) {
		if c.Type == "missed" {
			missed[c.SessionID+"\x00"+c.Time+"\x00"+c.Q] = true
		}
	}
	ran, found := map[int]bool{}, map[int][]string{}
	last := map[string]int{} // 会话 → 最近一条用户提问的下标
	given := map[string]map[string]bool{}
	needs = map[int]Need{}
	for i, r := range recs {
		if r.SessionID == "" {
			continue
		}
		switch r.Event {
		case "prompt":
			if r.Q != "" {
				last[r.SessionID] = i
			}
		case "locate":
			if j, ok := last[r.SessionID]; ok {
				ran[j] = true
				if from.IsZero() {
					from = recs[j].T
				}
				for _, id := range r.IDs {
					if !given[r.SessionID][id] {
						found[j] = append(found[j], id)
					} else {
						needs[j] = NeedGiven // 找到的条目本会话已经给过
					}
				}
			}
			continue
		}
		if r.Event == "prompt" || r.Event == "tool" {
			if given[r.SessionID] == nil {
				given[r.SessionID] = map[string]bool{}
			}
			for _, id := range r.IDs {
				given[r.SessionID][id] = true
			}
		}
	}
	after := AfterPrompt(recs)
	for i, r := range recs {
		if r.Event != "prompt" {
			continue
		}
		switch {
		case !Asked(r):
			needs[i] = NeedAuto
		case len(r.IDs) > 0 || r.Skipped > 0 || len(after[i].Located) > 0:
			needs[i] = NeedGiven
		case len(found[i]) > 0 || missed[r.SessionID+"\x00"+r.T.UTC().Format(stamp)+"\x00"+r.Q]:
			needs[i] = NeedMissed
		case needs[i] == NeedGiven:
		case ran[i] || match.Directive(r.Q):
			needs[i] = NeedNone
		case r.T.Before(from):
			needs[i] = NeedUnknown
		default:
			needs[i] = NeedMissed
		}
	}
	return needs, from
}
