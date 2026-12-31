package triage

import (
	"bufio"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/decide"
	"github.com/Episkey-G/codecairn/internal/gitx"
	"github.com/Episkey-G/codecairn/internal/inbox"
	"github.com/Episkey-G/codecairn/internal/index"
	"github.com/Episkey-G/codecairn/internal/install"
	"github.com/Episkey-G/codecairn/internal/ledger"
	"github.com/Episkey-G/codecairn/internal/scaffold"
)

// 原来要人拍板的三件事，现在由 AI 自己做完，照样每次写入单独提交、记 log.md、可撤回（triage undo）：
//
//	有出入    和条目矛盾、代码又判断不了谁对：条目末尾“有出入（待复核）”一节记下另一种说法，原句不动
//	新建条目  建议新建、又没有合适的已有条目：AI 定包、id、短名和标题，先对照代码核实；
//	          核实过的写进正文（status: verified），核实不了的放进“待核实”（status: draft）
//	草稿转正  草稿“待核实”里的每一条在之后的分诊里对照代码核实，核实一条挪进正文一条，全部核实完转正

const disputeHeading = "## 有出入（待复核）"

// dispute 把核实不了的冲突记进条目，而不是交给人。
func (t *Triager) dispute(a Action) Action {
	a.Action = "dispute"
	if t.DryRun {
		return a
	}
	e, err := t.Store.Find(a.Item.Target)
	if err != nil {
		a.Action, a.Reason = "hold", "目标条目找不到："+err.Error()
		return a
	}
	if t.dirty(e.Path) {
		a.Action, a.Reason = "defer", dirtyReason
		return a
	}
	text := readFile(e.Path)
	claim := strings.TrimSpace(a.Item.Claim)
	if strings.Contains(text, claim) {
		return a // 已经记过
	}
	if !strings.Contains(text, disputeHeading) {
		text = strings.TrimRight(text, "\n") + "\n\n" + disputeHeading + "\n\n" +
			"> 下面是会话里出现过、和上文矛盾的说法。代码判断不了谁对，原文没有改；用到相关内容时请先实测确认。\n"
	}
	src := a.Item.File
	if src == "" {
		src = "会话候选"
	}
	text = appendUnder(text, disputeHeading, fmt.Sprintf("- %s（%s，来自 %s；没能判断的原因：%s）",
		claim, t.Now().Format("2006-01-02"), src, core.Head(a.Reason, 80)))
	if err := os.WriteFile(e.Path, []byte(text), 0o644); err != nil {
		a.Action, a.Reason = "human", "写入失败："+err.Error()
		return a
	}
	note := "另一种说法：" + claim + "\n\n没能判断的原因：" + a.Reason + "\n\n来源候选：" + src
	ledger.Journal(t.WS, "", "triage-dispute", e.ID, "agent", note)
	a.Commit = t.commit(fmt.Sprintf("codecairn triage: %s %s\n\n%s", label["dispute"], e.ID, core.Head(note, 600)), e.Path)
	return a
}

func (t *Triager) dirty(path string) bool {
	root := t.WS.Root
	return gitx.IsRepo(root) && gitx.TopLevel(root) != "" && strings.TrimSpace(gitx.Run(root, "status", "--porcelain", "--", path).Stdout) != ""
}

const placeSys = `你在给知识库新建一个条目。给你知识库里的知识包（业务分类）和它们的命名约定，以及一条候选事实和它来自哪个仓库。
选一个最合适的包（pack 逐字复制列表里的包名）；按那个包的命名约定起 id：<前缀>-<对象>-<主题>，小写字母数字和连字符，
对象尽量用词表里已有的，不超过 32 个字符，不要写类别词（flow、pitfall、sop）和日期；
name 是 10 字左右的中文短名；title 一句话说清这条讲什么；kind 从 op troubleshoot change pitfall flow service data fact 里选；
triggers 给 2–5 个用户会说的短语、报错原文片段或命令名。只输出 JSON。`

var placeSchema = map[string]any{"type": "object", "properties": map[string]any{
	"pack":     map[string]any{"type": "string"},
	"id":       map[string]any{"type": "string"},
	"name":     map[string]any{"type": "string"},
	"title":    map[string]any{"type": "string"},
	"kind":     map[string]any{"type": "string", "enum": []string{"op", "troubleshoot", "change", "pitfall", "flow", "service", "data", "fact"}},
	"triggers": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
}, "required": []string{"pack", "id", "name", "title", "kind"}}

// Placement 是新条目放在哪、叫什么。
type Placement struct {
	Pack, ID, Name, Title, Kind string
	Triggers                    []string
}

// packList 给模型看的包列表：描述、命名前缀和对象词表、包里条目锚定的仓库。
func (t *Triager) packList() string {
	var b strings.Builder
	for _, p := range t.Store.PackDirs(true) {
		desc := ""
		if f, err := core.ReadFront(filepath.Join(t.WS.PacksDir(), p, "SKILL.md")); err == nil {
			desc = core.PyStr(f.Meta.Get("description"))
		}
		fmt.Fprintf(&b, "- 包 %s：%s\n", p, core.Head(desc, 200))
		if pn := t.WS.PackNaming(p); pn.Prefix != "" {
			var subs []string
			for _, k := range sortedKeys(pn.Subjects) {
				subs = append(subs, k+"="+pn.Subjects[k])
			}
			fmt.Fprintf(&b, "  前缀 %s；对象词表：%s\n", pn.Prefix, strings.Join(subs, "、"))
		}
		if repos := t.packRepos(p); len(repos) > 0 {
			fmt.Fprintf(&b, "  条目锚定的仓库：%s\n", strings.Join(repos, "、"))
		}
	}
	return b.String()
}

func (t *Triager) packRepos(pack string) []string {
	set := map[string]bool{}
	es, _ := t.Store.Entries(pack, false)
	for _, e := range es {
		for _, a := range e.Anchors {
			set[a.Repo] = true
		}
		if n := e.S("source_repo"); n != "" {
			set[n] = true
		}
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// place 让模型给新条目定包和名字，程序检查：包必须存在，id 合法、带本包前缀、不和已有条目（含旧 id）重名。
// home 是按来源仓库所属项目定下的包（见 packFor）：非空时只能放进它；newPrefix 非空表示这是要新建的包。
func (t *Triager) place(it Item, repo, home, newPrefix string) (*Placement, string, float64) {
	packs := t.Store.PackDirs(true)
	if len(packs) == 0 && home == "" {
		return nil, "知识库里还没有知识包", 0
	}
	src := "不知道"
	if repo != "" {
		src = repo + "（" + core.Display(t.WS.Repos[repo]) + "）"
	}
	list := t.packList()
	switch {
	case newPrefix != "":
		list += fmt.Sprintf("- 包 %s：（新项目，这条是它的第一条知识，包会随条目一起新建）\n  前缀 %s\n", home, newPrefix)
		list += "这条来自新项目 " + home + "，pack 必须填 " + home + "。\n"
	case home != "":
		list += "来源仓库属于项目 " + home + " 对应的包，pack 必须填 " + home + "。\n"
	}
	raw, cost := t.Ask(placeSys, fmt.Sprintf("知识包：\n%s\n候选事实：%s\n候选给的证据：%s\n来自仓库：%s",
		list, it.Claim, it.Evidence, src), placeSchema, nil)
	if raw == nil {
		return nil, "模型没给出放在哪", cost
	}
	var p Placement
	data, _ := json.Marshal(raw)
	_ = json.Unmarshal(data, &p)
	p.Pack, p.ID = strings.TrimSpace(p.Pack), strings.ToLower(strings.TrimSpace(p.ID))
	if home != "" {
		p.Pack = home // 包由项目决定，不由模型猜
	}
	ok := home != ""
	for _, k := range packs {
		ok = ok || k == p.Pack
	}
	if !ok {
		if len(packs) != 1 {
			return nil, "模型给的包 " + p.Pack + " 不存在", cost
		}
		p.Pack = packs[0]
	}
	if _, known := scaffold.Kinds[p.Kind]; !known {
		p.Kind = "fact"
	}
	prefix := t.WS.PackNaming(p.Pack).Prefix
	if newPrefix != "" {
		prefix = newPrefix
	}
	if prefix != "" && !strings.HasPrefix(p.ID, prefix+"-") {
		p.ID = prefix + "-" + p.ID
	}
	p.ID = strings.Trim(idJunk.ReplaceAllString(p.ID, "-"), "-")
	if max := t.WS.Settings.Naming.MaxLen; max > 0 && len(p.ID) > max {
		p.ID = strings.TrimRight(p.ID[:max], "-")
	}
	if !core.ValidID(p.ID) {
		return nil, "模型给的 id 不合法：" + p.ID, cost
	}
	base := p.ID
	for i := 2; ; i++ {
		if _, err := t.Store.Find(p.ID); err != nil {
			break
		}
		p.ID = fmt.Sprintf("%s-%d", base, i)
	}
	var trig []string
	for _, s := range p.Triggers {
		s = strings.TrimSpace(strings.NewReplacer(",", " ", "[", "", "]", "", "\n", " ").Replace(s))
		if s != "" && len(trig) < 5 {
			trig = append(trig, s)
		}
	}
	p.Triggers = trig
	if strings.TrimSpace(p.Title) == "" {
		p.Title = core.Head(it.Claim, 60)
	}
	return &p, "", cost
}

var idJunk = regexp.MustCompile(`[^a-z0-9]+`)

// create 处理“建议新建、又没有合适的已有条目”的结论：先定位置，再像补充一样对照代码核实，最后建条目。
func (t *Triager) create(it Item, why string) (Action, float64) {
	_, cwd := t.sessionInfo(it.SourceKey)
	repo := t.repoOf(cwd)
	home, isNew := t.packFor(repo)
	newPrefix := ""
	if isNew {
		newPrefix = t.WS.NewPrefix(home)
	}
	p, bad, cost := t.place(it, repo, home, newPrefix)
	if p == nil {
		return Action{Item: it, Action: "hold", Reason: "想新建条目但没能定下放哪（" + bad + "），先搁置"}, cost
	}
	it.Target = p.ID
	e := core.NewEntry(p.ID, p.Pack, filepath.Join(t.Store.EntriesDir(p.Pack), p.ID+".md"), nil)
	if repo != "" {
		e.Anchors = []core.Anchor{{Repo: repo}}
	}
	// 核实时不写：新条目还不存在，verifyEntry 里的 apply 只要给出结论
	dry, before := t.DryRun, t.failed
	t.DryRun = true
	a, c := t.verifyEntry(it, e)
	t.DryRun = dry
	cost += c
	if t.failed > before {
		return a, cost // 模型调用失败：不建草稿，下次再处理（见 one）
	}
	switch a.Action {
	case "archive":
		return a, cost
	case "merge":
		a.Action = "create"
	default:
		a.Action, a.Reason = "draft", "新主题（"+why+"），没能核实："+a.Reason
	}
	if t.DryRun {
		return a, cost
	}
	opt := scaffold.NewOptions{Pack: p.Pack, ID: p.ID, Kind: p.Kind, Title: p.Title, Name: p.Name, Force: true,
		Triggers: p.Triggers, SourceRepo: repo, Today: t.Now().Format("2006-01-02")}
	if a.Action == "create" {
		cite := citeOf(a.V.Quotes)
		if a.V.Basis != "" {
			cite = a.V.Basis
		}
		opt.Status = "verified"
		opt.Body = "> **速览**：" + a.V.Sentence + "\n\n## 要点\n\n- " + a.V.Sentence + "（依据：" + cite + "）\n"
		if len(a.V.Quotes) > 0 {
			opt.Repo = a.V.Quotes[0].Repo
			seen := map[string]bool{}
			for _, q := range a.V.Quotes {
				if q.Repo == opt.Repo && !seen[q.Path] {
					seen[q.Path] = true
					opt.Paths = append(opt.Paths, q.Path)
				}
			}
		}
	} else {
		opt.Status = "draft"
		opt.Body = "> **速览**：" + strings.TrimSpace(it.Claim) + "\n\n" + pendingHeading + "\n\n- " + strings.TrimSpace(it.Claim) + "\n"
	}
	var files []string // index.Refresh 可能刷新任何包的目录：都一起提交
	for _, k := range t.Store.PackDirs(true) {
		files = append(files, filepath.Join(t.WS.PacksDir(), k, "SKILL.md"))
	}
	if isNew {
		made, err := scaffold.NewPack(t.WS, p.Pack, scaffold.PackDesc(p.Pack, p.Title))
		if err != nil {
			return Action{Item: it, Action: "hold", Reason: "新建知识包 " + p.Pack + " 失败：" + err.Error(), V: a.V}, cost
		}
		files = append(files, made...)
		install.LinkSkills(t.WS, []string{p.Pack})
		a.NewPack = p.Pack
	}
	path, _, err := scaffold.New(t.WS, opt)
	if err != nil {
		return Action{Item: it, Action: "hold", Reason: "新建条目失败：" + err.Error(), V: a.V}, cost
	}
	index.Refresh(t.WS)
	if a.Action == "draft" {
		// 刚核实过没通过：草稿转正时不再为同一句花 token，等新的会话再提到
		ledger.Append(t.WS, inbox.TriageLog, Record{Time: ledger.UTC(), ID: draftID(p.ID, it.Claim), Target: p.ID,
			Claim: it.Claim, Action: "hold", Reason: "新建草稿时已核实过，没通过"})
	}
	note := fmt.Sprintf("AI 新建条目（包 %s，%s）：%s\n\n%s\n\n来源候选：%s", p.Pack, map[string]string{"create": "已核实", "draft": "草稿"}[a.Action],
		p.Title, a.Reason, it.File)
	if isNew {
		note = "新项目 " + p.Pack + "：新建知识包（前缀 " + t.WS.PackNaming(p.Pack).Prefix + "）\n\n" + note
	}
	ledger.Journal(t.WS, "", "triage-"+a.Action, p.ID, "agent", note)
	a.Commit = t.commit(fmt.Sprintf("codecairn triage: %s %s\n\n%s", label[a.Action], p.ID, core.Head(note, 600)),
		append(files, path)...)
	return a, cost
}

// packFor 按来源仓库所属的项目定包：包名就是项目名，或包里已有条目来自同一项目的仓库 → 那个包；
// 项目还没有包 → 返回项目名和 true（新建）。来源仓库不知道时返回空，由模型在已有的包里挑。
func (t *Triager) packFor(repo string) (string, bool) {
	project := t.WS.ProjectOf(repo)
	if project == "" {
		return "", false
	}
	packs := t.Store.PackDirs(true)
	for _, p := range packs {
		if core.Slug(p) == project {
			return p, false
		}
	}
	for _, p := range packs {
		for _, r := range t.packRepos(p) {
			if t.WS.ProjectOf(r) == project {
				return p, false
			}
		}
	}
	if !core.ValidID(project) {
		return "", false
	}
	return project, true
}

const pendingHeading = "## 待核实"

func draftID(entry, line string) string {
	h := fnv.New64a()
	_, _ = h.Write([]byte(entry + "\x00" + strings.TrimSpace(line)))
	return fmt.Sprintf("draft-%012x", h.Sum64()&0xffffffffffff)
}

// pendingLines 是草稿“待核实”一节里的说法。
func pendingLines(text string) []string {
	var out []string
	in := false
	for _, l := range strings.Split(core.BodyOf(text), "\n") {
		if strings.HasPrefix(l, "## ") {
			in = strings.HasPrefix(l, pendingHeading)
			continue
		}
		if in && strings.HasPrefix(l, "- ") {
			if s := strings.TrimSpace(l[2:]); s != "" {
				out = append(out, s)
			}
		}
	}
	return out
}

var noAnchorsRe = regexp.MustCompile(`(?m)^anchors:\s*\[\].*$`)

// anchorTo 给还没锚定的草稿补上锚点（核实时引用的文件）：不锚定的话，代码以后变了巡检也发现不了。
func (t *Triager) anchorTo(text string, quotes []Quote) string {
	paths := map[string][]string{}
	seen := map[string]bool{}
	for _, q := range quotes {
		if k := q.Repo + ":" + q.Path; !seen[k] {
			seen[k] = true
			paths[q.Repo] = append(paths[q.Repo], q.Path)
		}
	}
	if len(paths) == 0 {
		return text
	}
	block := "anchors:"
	for _, repo := range sortedKeys(paths) {
		block += "\n" + scaffold.Anchor(repo, paths[repo], scaffold.MainHead(t.WS.Repos[repo]))
	}
	fm := len(text) - len(core.BodyOf(text))
	return noAnchorsRe.ReplaceAllLiteralString(text[:fm], block) + text[fm:]
}

var statusDraftRe = regexp.MustCompile(`(?m)^status:\s*draft\s*$`)

// dropPending 从“待核实”里去掉一条；一条都不剩时去掉这一节并把 status 改成 verified。返回改后的全文和是否转正。
func dropPending(text, line string) (string, bool) {
	fm := len(text) - len(core.BodyOf(text))
	head, body := text[:fm], text[fm:]
	lines := strings.Split(body, "\n")
	var out []string
	in, removed, left, start := false, false, 0, -1
	for _, l := range lines {
		if strings.HasPrefix(l, "## ") {
			in = strings.HasPrefix(l, pendingHeading)
			if in {
				start = len(out)
			}
		}
		if in && !removed && strings.HasPrefix(l, "- ") && strings.TrimSpace(l[2:]) == strings.TrimSpace(line) {
			removed = true
			continue
		}
		if in && strings.HasPrefix(l, "- ") {
			left++
		}
		out = append(out, l)
	}
	if !removed || left > 0 || start < 0 {
		return head + strings.Join(out, "\n"), false
	}
	// 删掉整节（到下一个 ## 或结尾）
	end := len(out)
	for i := start + 1; i < len(out); i++ {
		if strings.HasPrefix(out[i], "## ") {
			end = i
			break
		}
	}
	out = append(out[:start], out[end:]...)
	body = strings.TrimRight(strings.Join(out, "\n"), "\n") + "\n"
	return statusDraftRe.ReplaceAllString(head, "status: verified") + body, true
}

// DraftState 是草稿处理到哪了：done = 待核实的说法都核实过、没找到依据，留作待核实；
// auto = 还有没核实过的，排队等分诊核实；空 = 自动分诊不会处理它，要人看。
func DraftState(ws *core.Workspace, store *core.Store) map[string]string {
	es, _ := store.Entries("", false)
	seen := handled(ws)
	auto := decide.Mode(ws.Settings.Triage.Mode, ws.Settings.Triage.Auto) == decide.Auto
	out := map[string]string{}
	for _, e := range es {
		lines := pendingLines(readFile(e.Path))
		if e.S("status") != "draft" || len(lines) == 0 {
			continue
		}
		st := "done"
		for _, l := range lines {
			if !seen[draftID(e.ID, l)] {
				st = ""
				if auto {
					st = "auto"
				}
				break
			}
		}
		out[e.ID] = st
	}
	return out
}

// promoteDrafts 核实草稿条目里待核实的说法（和候选共用每次运行的上限）。
func (t *Triager) promoteDrafts(sum *Summary, out func(string)) {
	seen := handled(t.WS)
	es, _ := t.Store.Entries("", false)
	for _, e := range es {
		if e.S("status") != "draft" {
			continue
		}
		for _, line := range pendingLines(readFile(e.Path)) {
			id := draftID(e.ID, line)
			if seen[id] {
				continue
			}
			if t.full(sum.CostUSD) {
				sum.Skipped++
				continue
			}
			it := Item{ID: id, Target: e.ID, Claim: line, Confidence: "medium", Sightings: 1, Created: t.Now(), DraftLine: line}
			if t.dirtyEntry(e.ID) {
				t.record(sum, Action{Item: it, Action: "defer", Reason: dirtyReason})
				continue
			}
			before := t.failed
			a, c := t.verifyEntry(it, e)
			if a.Action == "archive" {
				a.Action, a.Reason = "hold", "草稿里这条和代码不符，留在待核实："+a.Reason
			}
			if t.failed > before && a.Action == "human" {
				a = t.retryLater(it)
			} else {
				t.streak = 0
				a = t.settle(a)
			}
			a.Cost = c
			sum.CostUSD += c
			t.count(c)
			t.record(sum, a)
			if out != nil {
				out(fmt.Sprintf("%s（草稿）%s → %s：%s", e.ID, core.Head(line, 40), label[a.Action], core.Head(a.Reason, 120)))
			}
		}
	}
}

// sessionInfo 从 capture.jsonl 找来源会话的记录文件和工作目录（取最近一次）。
func (t *Triager) sessionInfo(sessionID string) (string, string) {
	if sessionID == "" {
		return "", ""
	}
	f, err := os.Open(t.WS.State("capture.jsonl"))
	if err != nil {
		return "", ""
	}
	defer f.Close()
	path, cwd := "", ""
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for sc.Scan() {
		var c struct {
			SessionID      string `json:"session_id"`
			TranscriptPath string `json:"transcript_path"`
			Cwd            string `json:"cwd"`
		}
		if json.Unmarshal(sc.Bytes(), &c) == nil && c.SessionID == sessionID {
			if c.TranscriptPath != "" {
				path = c.TranscriptPath
			}
			if c.Cwd != "" {
				cwd = c.Cwd
			}
		}
	}
	return path, cwd
}

// repoOf 是 cwd 所在的登记仓库（最长前缀）。
func (t *Triager) repoOf(cwd string) string {
	if cwd == "" {
		return ""
	}
	d := core.RealPath(cwd)
	best, name := -1, ""
	for n, p := range t.WS.Repos {
		rp := core.RealPath(p)
		if (d == rp || strings.HasPrefix(d, rp+string(os.PathSeparator))) && len(rp) > best {
			best, name = len(rp), n
		}
	}
	return name
}
