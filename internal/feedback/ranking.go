package feedback

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"sort"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/index"
	"github.com/Episkey-G/codecairn/internal/match"
)

const rankingFile = "feedback-ranking.json"

func questionKey(q string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(match.Norm(q)))) }

// 同一会话后来的判断替代先前的。只在后台汇总，不在提问时扫描全部会话。
func refreshRanking(ws *core.Workspace, records []Record) {
	type key struct{ query, id string }
	votes := map[key]map[string]bool{}
	for _, r := range records {
		if r.Q == "" || r.SessionID == "" || r.Entry == "" || len([]rune(r.Q)) >= 200 {
			continue
		}
		switch r.Type {
		case "irrelevant", "ok", "incomplete", "incorrect":
		default:
			continue
		}
		k := key{questionKey(r.Q), r.Entry}
		if votes[k] == nil {
			votes[k] = map[string]bool{}
		}
		votes[k][r.SessionID] = r.Type == "irrelevant"
	}
	rank := map[string]map[string]bool{}
	for k, group := range votes {
		n := 0
		for _, negative := range group {
			if negative {
				n++
			}
		}
		if n >= 2 && n*2 > len(group) {
			if rank[k.query] == nil {
				rank[k.query] = map[string]bool{}
			}
			rank[k.query][k.id] = true
		}
	}
	// 内容没变就不写：网页每次刷新都会汇总一遍，写了文件又会让网页以为知识库变了、再刷新，一直闪
	if data, err := index.MarshalJSON(rank, ""); err == nil {
		if old, err := os.ReadFile(ws.State(rankingFile)); err == nil && bytes.Equal(old, data) {
			return
		}
	}
	_ = index.WriteJSONAtomic(ws.State(rankingFile), rank)
}

// PreferRelevant 仅对相同问法的多个候选降权，保留可用的唯一证据。
func PreferRelevant(ws *core.Workspace, q string, hits []match.Hit) {
	if len(hits) < 2 || q == "" {
		return
	}
	b, err := os.ReadFile(ws.State(rankingFile))
	if err != nil {
		return
	}
	var rank map[string]map[string]bool
	if json.Unmarshal(b, &rank) != nil {
		return
	}
	down := rank[questionKey(q)]
	if len(down) > 0 {
		sort.SliceStable(hits, func(i, j int) bool { return !down[hits[i].Entry.ID] && down[hits[j].Entry.ID] })
	}
}
