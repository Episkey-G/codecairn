// Package ledger 是账本：会话内去重和各种只追加的日志。写失败一律忽略（hook 不能因此出错）。
//
//	hook-seen/<会话>.json   这个会话已经提示过的条目，同一条目或小节版本只提示一次（会话压缩后清空）
//	route-log.jsonl        每次匹配一行：事件、会话、命中条目、分数、被去重跳过的数量
package ledger

import (
	"encoding/json"
	"fmt"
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

// SafeID 是能当文件名用的会话 id。
func SafeID(sessionID string) string { return unsafeID.ReplaceAllString(sessionID, "") }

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

// ResetSeen 清掉这个会话的已提示记录。会话被压缩（compact）后，之前注入的条目已经不在上下文里，
// 不清的话同一条目在这个会话里再也不会被提示。
func ResetSeen(ws *core.Workspace, sessionID string) {
	if id := unsafeID.ReplaceAllString(sessionID, ""); id != "" {
		_ = os.Remove(filepath.Join(ws.State("hook-seen"), id+".json"))
	}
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

// journalHead 是 log.md 新建时的开头。
const journalHead = `# 知识库日志

只追加，进 git。每条一个二级标题：` + "`## [日期] 动作 | 条目 | 谁`" + `，下面一行是说明。
看最近几条：` + "`grep \"^## \\[\" log.md | tail -5`" + `。由 codecairn 自动追加，不要改旧的记录。
`

// Journal 往知识库根目录的 log.md（settings.log_file）追加一条记录。
// 和 state 下的 jsonl 不同，它进 git：多人共用知识库时，谁在哪天核实了什么、结论是什么，拉下来就能看到。
// 写失败不报错：日志不能挡住核实本身。
func Journal(ws *core.Workspace, date, action, id, who, note string) {
	name := ws.Settings.LogFile
	if name == "" || name == "-" {
		return
	}
	p := ws.Path(name)
	head := ""
	if _, err := os.Stat(p); err != nil {
		head = journalHead
	}
	if date == "" {
		date = time.Now().Format("2006-01-02")
	}
	line := fmt.Sprintf("\n## [%s] %s | %s", date, action, id)
	if who != "" {
		line += " | " + who
	}
	line += "\n"
	if note = strings.TrimSpace(note); note != "" {
		line += "\n" + strings.ReplaceAll(note, "\n## ", "\n### ") + "\n"
	}
	f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.WriteString(head + line)
}

// Usage 是条目最近被用到（提示命中）的情况，从 route-log.jsonl 统计。
type Usage struct {
	Last  map[string]time.Time // 条目 → 最近一次命中
	Count map[string]int       // 条目 → since 之后命中的次数
	Since time.Time            // route-log 最早一条记录的时间：观察期从这里开始
}

// LoadUsage 读 route-log.jsonl；count 只统计 since 之后的命中。读不到时返回空的 Usage。
func LoadUsage(ws *core.Workspace, since time.Time) Usage {
	u := Usage{Last: map[string]time.Time{}, Count: map[string]int{}}
	data, err := os.ReadFile(ws.State("route-log.jsonl"))
	if err != nil {
		return u
	}
	for _, line := range strings.Split(string(data), "\n") {
		var rec struct {
			Time string   `json:"time"`
			IDs  []string `json:"ids"`
		}
		if line == "" || json.Unmarshal([]byte(line), &rec) != nil {
			continue
		}
		t, err := time.Parse("2006-01-02T15:04:05Z", rec.Time)
		if err != nil {
			continue
		}
		if u.Since.IsZero() || t.Before(u.Since) {
			u.Since = t
		}
		for _, id := range rec.IDs {
			if t.After(u.Last[id]) {
				u.Last[id] = t
			}
			if !t.Before(since) {
				u.Count[id]++
			}
		}
	}
	return u
}

// Seen 是这个会话已经提示过的 key（不改记录）。
func Seen(ws *core.Workspace, sessionID string) map[string]bool {
	seen := map[string]bool{}
	if sessionID == "" {
		return seen
	}
	data, err := os.ReadFile(filepath.Join(ws.State("hook-seen"), unsafeID.ReplaceAllString(sessionID, "")+".json"))
	if err != nil {
		return seen
	}
	var list []string
	if json.Unmarshal(data, &list) == nil {
		for _, k := range list {
			seen[k] = true
		}
	}
	return seen
}
