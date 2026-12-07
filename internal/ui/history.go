package ui

import (
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/gitx"
)

// 修改记录：知识库是 git 仓库，每一次写入（AI 分诊、复核、补触发词、改名，或人手改）都是一个提交。
// 这里按条目（git log --follow）或按整个知识库读出提交说明和条目文件的改动，给页面展示。只读。

type diffLine struct {
	K string `json:"k"` // + - 空格 @（块头）
	T string `json:"t"`
}

type fileChange struct {
	Path  string     `json:"path"`
	Entry string     `json:"entry"` // 条目 id（references 下的 .md）
	Pack  string     `json:"pack"`
	Add   int        `json:"add"`
	Del   int        `json:"del"`
	Lines []diffLine `json:"lines"`
	New   bool       `json:"new"`
	Gone  bool       `json:"gone"`
}

type commitView struct {
	SHA     string       `json:"sha"`
	Short   string       `json:"short"`
	Time    string       `json:"time"`
	Author  string       `json:"author"`
	Subject string       `json:"subject"`
	Body    string       `json:"body"`
	Who     string       `json:"who"`  // AI 分诊 | AI 复核 | 补触发词 | 改名 | 认领 | 人工
	Kind    string       `json:"kind"` // triage | reverify | tune | mv | claim | human
	Undo    string       `json:"undo"`
	Files   []fileChange `json:"files"`
}

const (
	recSep  = "\x1e"
	fldSep  = "\x1f"
	headEnd = "\x1d"
)

// whoOf 按提交说明判断是谁改的。
func whoOf(subject, short string) (string, string, string) {
	switch {
	case strings.HasPrefix(subject, "codecairn triage"):
		return "AI 分诊", "triage", "codecairn triage undo " + short
	case strings.HasPrefix(subject, "codecairn reverify"):
		return "AI 复核", "reverify", "codecairn reverify undo " + short
	case strings.HasPrefix(subject, "codecairn tune"), strings.HasPrefix(subject, "tune: "):
		return "补触发词", "tune", "codecairn tune undo " + short
	case strings.HasPrefix(subject, "codecairn mv"), strings.HasPrefix(subject, "codecairn: rename"):
		return "改名", "mv", ""
	case strings.HasPrefix(subject, "codecairn claim"), strings.HasPrefix(subject, "codecairn: 按组织"):
		return "自动认领", "claim", ""
	case strings.HasPrefix(subject, "codecairn"):
		return "codecairn", "tool", ""
	}
	return "人工", "human", ""
}

// gitLog 跑 git log -p，只保留条目文件（packs/<包>/<entries_dir>/*.md）的改动。
func gitLog(ws *core.Workspace, n int, extra ...string) []commitView {
	root := ws.Root
	if !gitx.IsRepo(root) {
		return nil
	}
	args := append([]string{"log", "-n", strconv.Itoa(n), "--no-color", "--no-ext-diff", "-M", "-U2",
		"--format=" + recSep + "%H" + fldSep + "%h" + fldSep + "%aI" + fldSep + "%an" + fldSep + "%s" + fldSep + "%b" + headEnd, "-p"}, extra...)
	r := gitx.Run(root, args...)
	if !r.OK() {
		return nil
	}
	top := core.RealPath(gitx.TopLevel(root))
	kbRel, _ := filepath.Rel(top, core.RealPath(root))
	packsRel := filepath.ToSlash(filepath.Join(kbRel, ws.Settings.PacksDir)) + "/"
	packsRel = strings.TrimPrefix(packsRel, "./")
	var out []commitView
	for _, rec := range strings.Split(r.Stdout, recSep) {
		head, diff, ok := strings.Cut(rec, headEnd)
		if !ok {
			continue
		}
		f := strings.SplitN(head, fldSep, 6)
		if len(f) < 6 {
			continue
		}
		c := commitView{SHA: f[0], Short: f[1], Time: f[2], Author: f[3], Subject: f[4], Body: strings.TrimSpace(f[5]), Files: []fileChange{}}
		c.Who, c.Kind, c.Undo = whoOf(c.Subject, c.Short)
		c.Files = parseDiff(diff, packsRel, ws.Settings.EntriesDir)
		out = append(out, c)
	}
	return out
}

func parseDiff(diff, packsRel, entriesDir string) []fileChange {
	var files []fileChange
	var cur *fileChange
	flush := func() {
		if cur != nil && cur.Entry != "" {
			files = append(files, *cur)
		}
		cur = nil
	}
	for _, l := range strings.Split(diff, "\n") {
		switch {
		case strings.HasPrefix(l, "diff --git "):
			flush()
			cur = &fileChange{Lines: []diffLine{}}
			parts := strings.Split(l, " b/")
			path := parts[len(parts)-1]
			cur.Path = path
			if rel, ok := strings.CutPrefix(path, packsRel); ok {
				seg := strings.Split(rel, "/")
				if len(seg) == 3 && seg[1] == entriesDir && strings.HasSuffix(seg[2], ".md") {
					cur.Pack, cur.Entry = seg[0], strings.TrimSuffix(seg[2], ".md")
				}
			}
		case cur == nil:
		case strings.HasPrefix(l, "new file"):
			cur.New = true
		case strings.HasPrefix(l, "deleted file"):
			cur.Gone = true
		case strings.HasPrefix(l, "+++"), strings.HasPrefix(l, "---"), strings.HasPrefix(l, "index "),
			strings.HasPrefix(l, "similarity"), strings.HasPrefix(l, "rename "), strings.HasPrefix(l, "\\ No newline"):
		case strings.HasPrefix(l, "@@"):
			cur.Lines = append(cur.Lines, diffLine{K: "@", T: l})
		case strings.HasPrefix(l, "+"):
			cur.Add++
			cur.Lines = append(cur.Lines, diffLine{K: "+", T: l[1:]})
		case strings.HasPrefix(l, "-"):
			cur.Del++
			cur.Lines = append(cur.Lines, diffLine{K: "-", T: l[1:]})
		case strings.HasPrefix(l, " "):
			cur.Lines = append(cur.Lines, diffLine{K: " ", T: l[1:]})
		}
	}
	flush()
	// 太长的改动（新建的大条目）只留前 400 行
	for i := range files {
		if len(files[i].Lines) > 400 {
			files[i].Lines = append(files[i].Lines[:400], diffLine{K: "@", T: "…（还有 " + strconv.Itoa(len(files[i].Lines)-400) + " 行，在编辑器或 git 里看全部）"})
		}
	}
	return files
}

// history：?id=<条目> 读这一条的修改记录（跟着改名走）；不带 id 读整个知识库最近的修改（只含改了条目的提交）。
func (s *Server) history(w http.ResponseWriter, r *http.Request) {
	ws, store, err := s.open(r)
	if err != nil {
		fail(w, err)
		return
	}
	if !gitx.IsRepo(ws.Root) {
		writeJSON(w, map[string]any{"git": false, "commits": []commitView{}})
		return
	}
	n := 200
	if v, err := strconv.Atoi(r.URL.Query().Get("n")); err == nil && v > 0 && v <= 1000 {
		n = v
	}
	var cs []commitView
	if id := r.URL.Query().Get("id"); id != "" {
		e, err := store.Find(id)
		if err != nil {
			fail(w, err)
			return
		}
		cs = gitLog(ws, n, "--follow", "--", e.Path)
	} else {
		var kept []commitView
		for _, c := range gitLog(ws, n, "--", ws.PacksDir()) {
			if len(c.Files) > 0 {
				kept = append(kept, c)
			}
		}
		cs = kept
	}
	if cs == nil {
		cs = []commitView{}
	}
	writeJSON(w, map[string]any{"git": true, "commits": cs})
}
