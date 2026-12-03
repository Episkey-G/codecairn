// Package ledger 是账本：会话内去重和各种只追加的日志。写失败一律忽略（hook 不能因此出错）。
//
//	hook-seen/<会话>.json   这个会话已经提示过的条目，同一条目只提示一次
//	route-log.jsonl        每次匹配一行：事件、会话、命中条目、分数、被去重跳过的数量
package ledger

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/index"
)

// UTC 是日志用的 UTC 时间戳。
func UTC() string { return time.Now().UTC().Format("2006-01-02T15:04:05Z") }

var unsafeID = regexp.MustCompile(`[^A-Za-z0-9_-]`)

// SeenFilter 返回还没提示过的 key，并把它们记为已提示。sessionID 为空时不去重。
func SeenFilter(ws *core.Workspace, sessionID string, keys []string) []string {
	if sessionID == "" {
		return keys
	}
	d := ws.State("hook-seen")
	_ = os.MkdirAll(d, 0o755)
	p := filepath.Join(d, unsafeID.ReplaceAllString(sessionID, "")+".json")
	seen := map[string]bool{}
	if data, err := os.ReadFile(p); err == nil {
		var list []string
		if json.Unmarshal(data, &list) == nil {
			for _, k := range list {
				seen[k] = true
			}
		}
	}
	var fresh []string
	for _, k := range keys {
		if !seen[k] {
			fresh = append(fresh, k)
		}
	}
	if len(fresh) > 0 {
		for _, k := range fresh {
			seen[k] = true
		}
		all := make([]string, 0, len(seen))
		for k := range seen {
			all = append(all, k)
		}
		sort.Strings(all)
		if data, err := json.Marshal(all); err == nil {
			_ = os.WriteFile(p, data, 0o644)
		}
	}
	return fresh
}

// Append 往 state/<name> 追加一行 JSON。
func Append(ws *core.Workspace, name string, record any) {
	if err := os.MkdirAll(ws.StateDir(), 0o755); err != nil {
		return
	}
	data, err := index.MarshalJSON(record, "")
	if err != nil {
		return
	}
	f, err := os.OpenFile(ws.State(name), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(data, '\n'))
}

// LogRoute 记一次路由匹配。
func LogRoute(ws *core.Workspace, event, sessionID, cwd string, ids []string, extra map[string]any) {
	if ids == nil {
		ids = []string{}
	}
	rec := map[string]any{"time": UTC(), "event": event, "session_id": sessionID, "cwd": cwd, "ids": ids}
	for k, v := range extra {
		rec[k] = v
	}
	Append(ws, "route-log.jsonl", rec)
}

// MarkOnce 第一次调用时把当前时间写进 state/<name>，之后不再改：记录某项功能从什么时候开始生效。
func MarkOnce(ws *core.Workspace, name string) {
	p := ws.State(name)
	if _, err := os.Stat(p); err == nil {
		return
	}
	_ = os.MkdirAll(ws.StateDir(), 0o755)
	_ = os.WriteFile(p, []byte(UTC()+"\n"), 0o644)
}

// ReadMark 读 MarkOnce 写下的时间；没有时返回空串。
func ReadMark(ws *core.Workspace, name string) string {
	b, err := os.ReadFile(ws.State(name))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// OpensTrackedSince 是开始记录“打开条目”的标记名。
const OpensTrackedSince = "opens-tracked-since"
