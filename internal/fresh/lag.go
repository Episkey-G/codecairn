package fresh

import (
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/gitx"
	"github.com/Episkey-G/codecairn/internal/index"
)

// ---------- 本机检出落后远端多少 ----------
//
// 条目按远端主分支核实（巡检也对照 origin/<主分支>），可本机检出常常落后一两百个提交。
// Agent 读完条目再看本地代码，两边对不上就不敢下结论，或者回头逐个核实。
// 巡检拉完远端后顺手记下每个仓库落后多少（state/repo-lag.json），提示时 0 成本读出来，告诉 Agent 以远端为准。

// RepoLag 是一个仓库当前检出落后远端主分支的提交数。
type RepoLag struct {
	Path   string `json:"path"`
	Branch string `json:"branch"` // 如 origin/master
	Behind int    `json:"behind"`
	At     string `json:"at"`
}

// LoadLag 读 repo-lag.json：仓库名 → 落后情况。
func LoadLag(ws *core.Workspace) map[string]RepoLag {
	m := map[string]RepoLag{}
	if b, err := os.ReadFile(ws.State("repo-lag.json")); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	return m
}

// RecordLag 量一遍这些仓库（仓库名）当前检出落后远端主分支多少，合并写进 repo-lag.json。
// 没有远端、算不出来的仓库删掉旧记录，不留过时的数字。
func RecordLag(ws *core.Workspace, repos []string, now time.Time) {
	if len(repos) == 0 {
		return
	}
	m := LoadLag(ws)
	for _, name := range repos {
		local, ok := ws.Repos[name]
		if !ok || !gitx.IsRepo(local) {
			delete(m, name)
			continue
		}
		branch := gitx.DefaultBranch(local)
		if branch == "" {
			delete(m, name)
			continue
		}
		r := gitx.Run(local, "rev-list", "--count", "HEAD.."+branch)
		n, err := strconv.Atoi(strings.TrimSpace(r.Stdout))
		if !r.OK() || err != nil {
			delete(m, name)
			continue
		}
		m[name] = RepoLag{Path: local, Branch: branch, Behind: n, At: now.Format(time.RFC3339)}
	}
	if err := os.MkdirAll(ws.StateDir(), 0o755); err == nil {
		_ = index.WriteJSONAtomic(ws.State("repo-lag.json"), m)
	}
}

// repoNames 把本地路径换回仓库名。
func repoNames(ws *core.Workspace, paths map[string]bool) []string {
	var out []string
	for name, p := range ws.Repos {
		if paths[p] {
			out = append(out, name)
		}
	}
	return out
}
