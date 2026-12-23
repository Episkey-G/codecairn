package feedback

import (
	"os"
	"testing"
	"time"

	"github.com/Episkey-G/codecairn/internal/testkit"
)

// 网页每次拉数据都会汇总一遍：内容没变时不能改文件时间，不然网页以为知识库变了，一直刷新
func TestRefreshRankingDoesNotRewriteUnchanged(t *testing.T) {
	root := testkit.MakeKB(t, t.TempDir(), nil, nil, "")
	ws, _ := testkit.Open(t, root)
	recs := []Record{{Q: "怎么查日志", SessionID: "s1", Entry: "gw-logs", Type: "irrelevant"}}
	p := ws.State(rankingFile)
	testkit.WriteFile(t, p, "旧内容")
	refreshRanking(ws, recs)
	if b, _ := os.ReadFile(p); string(b) == "旧内容" {
		t.Fatal("内容变了要写")
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(p, old, old); err != nil {
		t.Fatal(err)
	}
	refreshRanking(ws, recs)
	if fi, _ := os.Stat(p); !fi.ModTime().Equal(old) {
		t.Fatal("内容没变不该重写")
	}
}
