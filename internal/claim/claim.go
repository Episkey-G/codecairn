// Package claim 处理“认不出归属的仓库”：会话发生在一个哪个知识库都不认的 git 仓库里时，
// 不出提示、不花 token，只把会话记在用户级的待认领区（~/.local/state/codecairn/unclaimed.jsonl）。
// 人之后认领一次（归到某个库，或忽略），这个仓库以后就自动归位，之前记下的会话补进那个库的沉淀队列。
package claim

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/ledger"
)

// Capture 是待认领区的一条会话记录；字段和知识库 capture.jsonl 一致，多了仓库和 remote。
type Capture struct {
	Time           string `json:"time"`
	SessionID      string `json:"session_id"`
	Cwd            string `json:"cwd"`
	TranscriptPath string `json:"transcript_path"`
	Repo           string `json:"repo"`
	Remote         string `json:"remote,omitempty"`
}

// Repo 是一个待认领的仓库。
type Repo struct {
	Path     string `json:"path"`
	Remote   string `json:"remote,omitempty"`
	Owner    string `json:"owner,omitempty"`
	Sessions int    `json:"sessions"`
	Last     string `json:"last"`
}

func unclaimedPath() string { return filepath.Join(core.UserStateDir(), "unclaimed.jsonl") }
func ignoredPath() string   { return filepath.Join(core.UserStateDir(), "ignored.json") }

// Ignored 返回被忽略的仓库（真实路径）。
func Ignored() map[string]bool {
	out := map[string]bool{}
	data, err := os.ReadFile(ignoredPath())
	if err != nil {
		return out
	}
	var list []string
	if json.Unmarshal(data, &list) == nil {
		for _, p := range list {
			out[p] = true
		}
	}
	return out
}

// Log 记一次待认领的会话。不在 git 仓库里、或仓库已被忽略时什么都不做。
func Log(a core.Attribution, sessionID, cwd, transcript string) {
	if a.RepoTop == "" || transcript == "" || Ignored()[a.RepoTop] {
		return
	}
	if err := os.MkdirAll(core.UserStateDir(), 0o700); err != nil {
		return
	}
	data, err := json.Marshal(Capture{ledger.UTC(), sessionID, cwd, transcript, a.RepoTop, a.Remote})
	if err != nil {
		return
	}
	f, err := os.OpenFile(unclaimedPath(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(data, '\n'))
}

func readAll() []Capture {
	f, err := os.Open(unclaimedPath())
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []Capture
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		var c Capture
		if json.Unmarshal(sc.Bytes(), &c) == nil && c.Repo != "" {
			out = append(out, c)
		}
	}
	return out
}

func writeAll(list []Capture) error {
	if len(list) == 0 {
		err := os.Remove(unclaimedPath())
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var b strings.Builder
	for _, c := range list {
		data, err := json.Marshal(c)
		if err != nil {
			return err
		}
		b.Write(data)
		b.WriteByte('\n')
	}
	tmp := unclaimedPath() + ".tmp"
	if err := os.WriteFile(tmp, []byte(b.String()), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, unclaimedPath())
}

// Pending 列出待认领的仓库：会话多的在前。已经能归到某个库的（比如后来手动登记了）不再列。
func Pending(uc core.UserConfig) []Repo {
	by := map[string]*Repo{}
	ignored := Ignored()
	for _, c := range readAll() {
		if ignored[c.Repo] {
			continue
		}
		r := by[c.Repo]
		if r == nil {
			if uc.Attribute(c.Repo).OK() {
				by[c.Repo] = &Repo{Path: ""} // 占位：已经有归属
				continue
			}
			r = &Repo{Path: c.Repo, Remote: c.Remote, Owner: core.RemoteOwner(c.Remote)}
			by[c.Repo] = r
		}
		if r.Path == "" {
			continue
		}
		r.Sessions++
		if c.Time > r.Last {
			r.Last = c.Time
		}
	}
	var out []Repo
	for _, r := range by {
		if r.Path != "" {
			out = append(out, *r)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Sessions != out[j].Sessions {
			return out[i].Sessions > out[j].Sessions
		}
		return out[i].Path < out[j].Path
	})
	return out
}

// To 把仓库归到知识库 ws：登记进 repos.conf，之前记下的会话移进这个库的 capture.jsonl（下次沉淀就会处理）。
// 返回登记用的名字和移过去的会话数。
func To(ws *core.Workspace, repo string) (name string, moved int, err error) {
	repo = core.RealPath(repo)
	top := core.RepoTop(repo)
	if top == "" {
		return "", 0, core.Errorf("%s 不在 git 仓库里", core.Display(repo))
	}
	name, _, err = core.RegisterRepo(ws, top, core.RemoteOwner(core.RemoteURL(top)))
	if err != nil {
		return "", 0, err
	}
	var keep []Capture
	for _, c := range readAll() {
		if c.Repo != top {
			keep = append(keep, c)
			continue
		}
		ledger.Append(ws, "capture.jsonl", struct {
			Time           string `json:"time"`
			SessionID      string `json:"session_id"`
			Cwd            string `json:"cwd"`
			TranscriptPath string `json:"transcript_path"`
		}{c.Time, c.SessionID, c.Cwd, c.TranscriptPath})
		moved++
	}
	ledger.Journal(ws, "", "claim", name, "", "登记仓库 "+core.Display(top))
	return name, moved, writeAll(keep)
}

// Ignore 忽略仓库：以后在里面的会话不再记，已记下的删掉。
func Ignore(repo string) (int, error) {
	top := core.RepoTop(core.RealPath(repo))
	if top == "" {
		top = core.RealPath(repo)
	}
	ig := Ignored()
	ig[top] = true
	list := make([]string, 0, len(ig))
	for p := range ig {
		list = append(list, p)
	}
	sort.Strings(list)
	if err := os.MkdirAll(core.UserStateDir(), 0o700); err != nil {
		return 0, err
	}
	data, _ := json.MarshalIndent(list, "", "  ")
	if err := os.WriteFile(ignoredPath(), data, 0o600); err != nil {
		return 0, err
	}
	var keep []Capture
	dropped := 0
	for _, c := range readAll() {
		if c.Repo == top {
			dropped++
			continue
		}
		keep = append(keep, c)
	}
	return dropped, writeAll(keep)
}

// Prune 删掉 days 天前的待认领记录（会话记录本身 Claude Code 也会清理），返回删了几条。
func Prune(days int, now time.Time) (int, error) {
	cut := now.AddDate(0, 0, -days).UTC().Format("2006-01-02")
	var keep []Capture
	n := 0
	for _, c := range readAll() {
		if len(c.Time) >= 10 && c.Time[:10] < cut {
			n++
			continue
		}
		keep = append(keep, c)
	}
	if n == 0 {
		return 0, nil
	}
	return n, writeAll(keep)
}
