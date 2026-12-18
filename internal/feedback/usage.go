package feedback

import (
	"sort"
	"strings"
	"time"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/effect"
	"github.com/Episkey-G/codecairn/internal/gaps"
)

// Only attribute a turn to one entry when both session and prompt match.
// A subsequent correction is a reason to review, never a verdict.
type turn struct {
	entry           string
	q               *effect.Question
	correction, end time.Time
}

func singleHints(recs []gaps.Rec, caps map[string]capture, since time.Time) []turn {
	var out []turn
	sessions := map[string]*effect.Session{}
	seen := map[*effect.Question]bool{}
	for _, r := range recs {
		if r.Event != "prompt" || r.SessionID == "" || r.Q == "" || len(r.IDs) != 1 || r.T.Before(since) {
			continue
		}
		c, ok := caps[r.SessionID]
		if !ok {
			continue
		}
		stop, err := time.Parse(time.RFC3339, c.Time)
		if err != nil || stop.Before(r.T) || time.Since(stop) < QuietFor {
			continue
		}
		s, ok := sessions[r.SessionID]
		if !ok {
			s = effect.ParseFile(c.TranscriptPath)
			sessions[r.SessionID] = s
		}
		if s == nil || s.ID != r.SessionID {
			continue
		}
		for i, q := range s.Questions {
			if seen[q] || q.Time.IsZero() || q.Time.Sub(r.T).Abs() > 3*time.Second || core.Head(strings.Join(strings.Fields(q.Full), " "), 200) != r.Q {
				continue
			}
			seen[q] = true
			h := turn{entry: r.IDs[0], q: q, end: stop.Add(time.Second)}
			if q.Next == "fix" && i+1 < len(s.Questions) {
				next := s.Questions[i+1].Time
				if next.After(q.Time) && next.Before(h.end) {
					h.correction = next
					if i+2 < len(s.Questions) {
						h.end = s.Questions[i+2].Time
					}
				}
			}
			out = append(out, h)
			break
		}
	}
	return out
}

// HintUsage reports what happened after a hint, not a causal savings estimate.
type HintUsage struct {
	Entry                                string
	Questions, NoCode, Code, Corrections int
}

func Usage(ws *core.Workspace, since time.Time) []HintUsage {
	if ws.Settings.Route.LogPrompts == "off" {
		return nil
	}
	rows := map[string]HintUsage{}
	for _, h := range singleHints(gaps.Load(ws), captures(ws), since) {
		if h.q.Next == "stop" {
			continue
		}
		r := rows[h.entry]
		r.Entry = h.entry
		r.Questions++
		if h.q.Code == 0 {
			r.NoCode++
		}
		r.Code += h.q.Code
		if !h.correction.IsZero() {
			r.Corrections++
		}
		rows[h.entry] = r
	}
	var result []HintUsage
	for _, r := range rows {
		result = append(result, r)
	}
	sort.Slice(result, func(i, j int) bool {
		a, b := result[i], result[j]
		if a.Corrections != b.Corrections {
			return a.Corrections > b.Corrections
		}
		if a.Code != b.Code {
			return a.Code > b.Code
		}
		return a.Entry < b.Entry
	})
	return result
}
