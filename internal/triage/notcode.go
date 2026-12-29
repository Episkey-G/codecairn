package triage

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/distill"
)

// 代码证明不了的候选，按类别处理：
//
//	procedure / external  看产生它的会话里是否真的执行过、并且成功（实操验证）：执行记录由程序从会话记录里取，
//	                      模型只能指认记录编号，程序再确认那条记录存在、没有报错；通过就并入并标明会话和日期
//	runtime               某个时间点的现状：同样要在来源会话的命令输出里实际观测到，才写成“截至某日，代码无法核实”并入
//	                      （triage.runtime: merge）；观测不到的交给人，runtime_days 天没人处理就过期
//	code                  交给人

const practiceSys = `你在判断一条操作类的候选事实有没有在会话里被实际验证过。给你从会话记录里取出的执行记录（命令和它的真实输出），
只看执行记录，不要相信助手或用户的文字总结。verified = 记录里确实执行了候选所说的操作，输出显示成功，且输出支持候选的说法；
否则 not_verified。verified 时 records 填作为依据的记录编号（1–3 个），sentence 写一句要并进条目的话（≤120 字）。只输出 JSON。`

var practiceSchema = map[string]any{"type": "object", "properties": map[string]any{
	"answer":   map[string]any{"type": "string", "enum": []string{"verified", "not_verified"}},
	"records":  map[string]any{"type": "array", "items": map[string]any{"type": "integer"}},
	"sentence": map[string]any{"type": "string"},
	"reason":   map[string]any{"type": "string"}}, "required": []string{"answer", "records", "reason"}}

// Exec 是会话里的一次工具执行：命令（或文件路径）和真实输出。
type Exec struct {
	N       int
	Tool    string
	Input   string
	Output  string
	IsError bool
}

// Execs 从会话记录里取出工具执行和结果。
func Execs(path string) []Exec {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	byID := map[string]int{}
	var out []Exec
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1024*1024), 64*1024*1024)
	for sc.Scan() {
		var x struct {
			Type    string `json:"type"`
			Message struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(sc.Bytes(), &x) != nil {
			continue
		}
		var parts []map[string]any
		if json.Unmarshal(x.Message.Content, &parts) != nil {
			continue
		}
		for _, c := range parts {
			switch c["type"] {
			case "tool_use":
				inp, _ := c["input"].(map[string]any)
				s := ""
				for _, k := range []string{"command", "file_path", "pattern", "url", "query"} {
					if v, ok := inp[k]; ok && v != nil && fmt.Sprint(v) != "" {
						s = fmt.Sprint(v)
						break
					}
				}
				if s == "" {
					b, _ := json.Marshal(inp)
					s = string(b)
				}
				id, _ := c["id"].(string)
				name, _ := c["name"].(string)
				out = append(out, Exec{N: len(out) + 1, Tool: name, Input: core.Head(s, 600)})
				byID[id] = len(out) - 1
			case "tool_result":
				id, _ := c["tool_use_id"].(string)
				i, ok := byID[id]
				if !ok {
					continue
				}
				isErr, _ := c["is_error"].(bool)
				out[i].IsError = isErr
				out[i].Output = core.Head(resultText(c["content"]), 1200)
			}
		}
	}
	return out
}

func resultText(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case []any:
		var b strings.Builder
		for _, it := range x {
			if m, ok := it.(map[string]any); ok {
				if t, ok := m["text"].(string); ok {
					b.WriteString(t)
					b.WriteString("\n")
				}
			}
		}
		return b.String()
	}
	return ""
}

// isRun 判断一次工具调用算不算“实际执行”：命令、对外部系统的查询算；读文件、改文件不算（改了代码不等于跑通了）。
func isRun(tool string) bool {
	switch tool {
	case "Bash", "BashOutput", "WebFetch":
		return true
	}
	return strings.HasPrefix(tool, "mcp__")
}

// transcriptFor 找候选来源会话的记录文件（从 capture.jsonl 取最近一次）。
func (t *Triager) transcriptFor(sessionID string) string {
	if sessionID == "" {
		return ""
	}
	f, err := os.Open(t.WS.State("capture.jsonl"))
	if err != nil {
		return ""
	}
	defer f.Close()
	path := ""
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for sc.Scan() {
		var c struct {
			SessionID      string `json:"session_id"`
			TranscriptPath string `json:"transcript_path"`
		}
		if json.Unmarshal(sc.Bytes(), &c) == nil && c.SessionID == sessionID && c.TranscriptPath != "" {
			path = c.TranscriptPath
		}
	}
	return path
}

var kindLabel = map[string]string{"procedure": "操作步骤", "runtime": "运行时现状", "external": "代码不在本机", "code": "代码里查不到依据"}

func (t *Triager) notInCode(it Item, e *core.Entry, v *Verdict) (Action, float64) {
	kind := v.Kind
	if kind == "" {
		kind = "code"
	}
	human := func(reason string) Action {
		if need := strings.TrimSpace(v.Need); need != "" && !strings.Contains(reason, need) {
			reason = strings.TrimRight(reason, "。 ") + "。需要：" + need
		}
		return Action{Item: it, Action: "human", Reason: kindLabel[kind] + "：" + reason, V: v}
	}
	switch kind {
	case "procedure", "external":
		ok, basis, sentence, why, cost := t.practice(it)
		if !ok {
			return human(why), cost
		}
		if sentence == "" {
			sentence = it.Claim
		}
		v.Sentence, v.Basis = core.KeepConcrete(sentence, it.Claim+" "+it.DraftLine, it.Evidence), basis
		return t.apply(Action{Item: it, Action: "merge", Reason: "实操验证：" + why, V: v}, e), cost
	case "runtime":
		// 运行时现状也要有出处：来源会话里实际观测到（命令输出里有），才按“截至某日”并入
		if t.WS.Settings.Triage.Runtime != "merge" {
			return human(v.Reason), 0
		}
		ok, basis, sentence, why, cost := t.practice(it)
		if !ok {
			return human(why), cost
		}
		if sentence == "" {
			sentence = it.Claim
		}
		v.Sentence = core.KeepConcrete(sentence, it.Claim+" "+it.DraftLine, it.Evidence)
		v.Basis = strings.Replace(basis, "实操验证，", "运行时现状，以当日实测为准；", 1)
		return t.apply(Action{Item: it, Action: "merge", Reason: "运行时现状，会话中实际观测到：" + why, V: v}, e), cost
	}
	return human(v.Reason), 0
}

// sourceExecs 找候选的来源会话，返回会话记录和里面实际执行过的操作。
// 来自记忆的候选只有记忆文件路径：在改过或提到过这个文件的会话里，取执行记录和候选最像的那个。
func (t *Triager) sourceExecs(it Item) (string, []Exec) {
	if !strings.HasSuffix(it.SourceKey, ".md") {
		tp := t.transcriptFor(it.SourceKey)
		if tp == "" {
			return "", nil
		}
		return tp, runs(Execs(tp), "")
	}
	best, bestExecs, top := "", []Exec(nil), -1.0
	for _, tp := range t.transcriptsMentioning(it.SourceKey) {
		execs := runs(Execs(tp), filepath.Base(it.SourceKey))
		for _, x := range execs {
			if s := distill.Similar(it.Claim+" "+it.Evidence, x.Input+" "+x.Output); s > top {
				best, bestExecs, top = tp, execs, s
			}
		}
	}
	return best, bestExecs
}

// runs 只留实际执行。note 非空时去掉读写记忆的命令：输出里就是候选的原话，不能反过来证明它。
func runs(all []Exec, note string) []Exec {
	var out []Exec
	for _, x := range all {
		if isRun(x.Tool) && (note == "" || !touchesMemory(x.Input, note)) {
			out = append(out, x)
		}
	}
	return out
}

func touchesMemory(input, note string) bool {
	return strings.Contains(input, note) || strings.Contains(input, "_inbox/memory") || strings.Contains(input, ".claude/projects")
}

// transcriptsMentioning 列出提到过这个记忆文件的会话记录（只看 capture.jsonl 里记过的会话）。
func (t *Triager) transcriptsMentioning(note string) []string {
	if out, ok := t.mentions[note]; ok {
		return out
	}
	f, err := os.Open(t.WS.State("capture.jsonl"))
	if err != nil {
		return nil
	}
	defer f.Close()
	name, seen := []byte(filepath.Base(note)), map[string]bool{}
	var out []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for sc.Scan() {
		var c struct {
			TranscriptPath string `json:"transcript_path"`
		}
		if json.Unmarshal(sc.Bytes(), &c) != nil || c.TranscriptPath == "" || seen[c.TranscriptPath] {
			continue
		}
		seen[c.TranscriptPath] = true
		if data, err := os.ReadFile(c.TranscriptPath); err == nil && bytes.Contains(data, name) {
			out = append(out, c.TranscriptPath)
		}
	}
	t.mentions[note] = out
	return out
}

// practice 看来源会话里有没有真的执行成功：返回是否通过、依据说明、要并入的句子、理由、花费。
func (t *Triager) practice(it Item) (bool, string, string, string, float64) {
	tp, execs := t.sourceExecs(it)
	if tp == "" {
		return false, "", "", "找不到产生它的会话记录，没法看是否实际操作过", 0
	}
	if len(execs) == 0 {
		return false, "", "", "会话里没有执行记录", 0
	}
	// 和候选最相关的执行记录在前，最多 20 条
	type scored struct {
		e Exec
		s float64
	}
	var ss []scored
	for _, x := range execs {
		ss = append(ss, scored{x, distill.Similar(it.Claim+" "+it.Evidence, x.Input+" "+x.Output)})
	}
	sort.SliceStable(ss, func(i, j int) bool { return ss[i].s > ss[j].s })
	if len(ss) > 20 {
		ss = ss[:20]
	}
	sort.SliceStable(ss, func(i, j int) bool { return ss[i].e.N < ss[j].e.N })
	var b strings.Builder
	for _, x := range ss {
		status := "成功"
		if x.e.IsError {
			status = "报错"
		}
		fmt.Fprintf(&b, "[%d] %s：%s\n（%s）%s\n\n", x.e.N, x.e.Tool, distill.Redact(x.e.Input), status, distill.Redact(x.e.Output))
	}
	raw, cost := t.Ask(practiceSys, fmt.Sprintf("候选事实：%s\n候选给的证据：%s\n\n执行记录：\n%s", it.Claim, it.Evidence, b.String()), practiceSchema, nil)
	if raw == nil {
		return false, "", "", "模型没给出结果", cost
	}
	ans, _ := raw["answer"].(string)
	why, _ := raw["reason"].(string)
	if ans != "verified" {
		return false, "", "", "会话里没有执行成功的记录（" + why + "）", cost
	}
	recs, _ := raw["records"].([]any)
	var cited []string
	for _, r := range recs {
		n := 0
		switch x := r.(type) {
		case float64:
			n = int(x)
		case int:
			n = x
		}
		x, found := Exec{}, false
		for _, e := range execs {
			if e.N == n {
				x, found = e, true
			}
		}
		if !found || x.IsError || strings.TrimSpace(x.Output) == "" {
			return false, "", "", "模型指认的执行记录不存在、报错或没有输出", cost
		}
		cited = append(cited, fmt.Sprintf("`%s`", core.Head(strings.ReplaceAll(distill.Redact(x.Input), "`", "'"), 80)))
	}
	if len(cited) == 0 {
		return false, "", "", "模型没指认执行记录", cost
	}
	sentence, _ := raw["sentence"].(string)
	day := it.Created.Format("2006-01-02")
	if fi, err := os.Stat(tp); err == nil {
		day = fi.ModTime().Format("2006-01-02")
	}
	basis := fmt.Sprintf("实操验证，会话 %s（%s）执行 %s", core.Head(strings.TrimSuffix(filepath.Base(tp), ".jsonl"), 8), day, strings.Join(cited, "、"))
	return true, basis, strings.TrimSpace(sentence), why, cost
}

// expireRuntime 把交给人、超过 runtime_days 天的运行时现状过期归档（triage.runtime 不是 merge 时）。
func (t *Triager) expireRuntime(sum *Summary, now time.Time) {
	days := t.WS.Settings.Triage.RuntimeDays
	if days <= 0 {
		return
	}
	latest := map[string]Record{}
	for _, r := range readLog(t.WS) {
		latest[r.ID] = r
	}
	for _, r := range latest {
		if r.Action != "human" || !strings.HasPrefix(r.Reason, kindLabel["runtime"]+"：") {
			continue
		}
		at, err := time.Parse(time.RFC3339, r.Time)
		if err != nil {
			at, err = time.Parse("2006-01-02T15:04:05Z", r.Time)
		}
		if err != nil || now.Sub(at) < time.Duration(days)*24*time.Hour {
			continue
		}
		it := Item{ID: r.ID, File: r.Card, Target: r.Target, Claim: r.Claim}
		t.record(sum, Action{Item: it, Action: "expire", Reason: fmt.Sprintf("运行时现状，%d 天没人处理，过期归档", days)})
	}
}
