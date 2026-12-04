package index

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/testkit"
)

// 条目改了、还没跑 index 时，路由表要自动重建：不然新加的触发词在 hook、bench、eval 里都悄悄不生效。
func TestLoadRouteRebuildsWhenStale(t *testing.T) {
	root := t.TempDir()
	testkit.Sh(t, ".", "cp", "-r", "../../examples/kb/.", root)
	_ = os.RemoveAll(filepath.Join(root, ".state"))
	ws, err := core.OpenWorkspace(root, "")
	if err != nil {
		t.Fatal(err)
	}
	has := func(r *Route, trig string) bool {
		for _, e := range r.Entries {
			for _, x := range e.Triggers {
				if x == trig {
					return true
				}
			}
		}
		return false
	}
	if !RouteStale(ws) || !has(LoadRoute(ws), "最低分阈值") {
		t.Fatal("没有路由表时应生成")
	}
	if RouteStale(ws) {
		t.Fatal("刚生成的路由表不该算旧")
	}
	// 手改条目加一个触发词（模拟 git pull 或编辑器改了文件）
	p := filepath.Join(root, "packs", "codecairn", "references", "cc-route-tuning.md")
	data, _ := os.ReadFile(p)
	testkit.WriteFile(t, p, strings.Replace(string(data), "最低分阈值,", "最低分阈值, 新触发词甲,", 1))
	past := time.Now().Add(-10 * time.Second)
	_ = os.Chtimes(ws.State("route.json"), past, past)
	if !RouteStale(ws) || !has(LoadRoute(ws), "新触发词甲") {
		t.Fatal("条目比路由表新时应重建")
	}
	// SKILL.md 的目录也一起重写，而且写完后路由表不会又被判成旧的
	if stale, _ := Stale(&core.Store{WS: ws}, "codecairn"); stale {
		t.Fatal("SKILL.md 目录应自动重写")
	}
	if RouteStale(ws) {
		t.Fatal("重写 SKILL.md 之后路由表不该又算旧")
	}
}
