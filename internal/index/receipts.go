package index

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/match"
)

// 只从本地已有的、未撤回的分诊回执恢复依据。旧日志中 claim 是输入候选，
// 不一定等于模型核实后写入的句子。按条目、卡片、引用列表交叉检查。
type receipt struct {
	ID, Action, Target, Card, New, Old, Claim string
	Quotes                                    []struct{ Repo, Path, Text string }
}

func (r receipt) citations() string {
	var cites []string
	for _, q := range r.Quotes {
		cites = append(cites, "`"+q.Repo+":"+q.Path+"`")
	}
	return strings.Join(cites, "、")
}

func reviewed(ws *core.Workspace) map[string][]receipt {
	f, err := os.Open(ws.State("triage-log.jsonl"))
	if err != nil {
		return nil
	}
	defer f.Close()
	current := map[string]receipt{}
	var ids []string
	scan := bufio.NewScanner(f)
	scan.Buffer(make([]byte, 65536), 4<<20)
	for scan.Scan() {
		var r receipt
		if json.Unmarshal(scan.Bytes(), &r) != nil || r.ID == "" {
			continue
		}
		if _, exists := current[r.ID]; !exists {
			ids = append(ids, r.ID)
		}
		current[r.ID] = r
	}
	if scan.Err() != nil {
		return nil
	}
	journal := map[string][]string{}
	if name := ws.Settings.LogFile; name != "" && name != "-" {
		b, _ := os.ReadFile(ws.Path(name))
		for _, part := range strings.Split("\n"+string(b), "\n## [") {
			header, note, ok := strings.Cut(part, "\n")
			if !ok {
				continue
			}
			_, target, ok := strings.Cut(header, "] triage-merge | ")
			if !ok {
				continue
			}
			target, _, _ = strings.Cut(target, " | ")
			sentence, rest, ok := strings.Cut(strings.TrimSpace(note), "\n\n依据：")
			if !ok || !strings.HasPrefix(sentence, "并入：") {
				continue
			}
			cite, card, ok := strings.Cut(rest, "\n\n来源候选：")
			if !ok {
				continue
			}
			key := target + "\x00" + strings.TrimSpace(card) + "\x00" + cite
			journal[key] = append(journal[key], strings.TrimPrefix(sentence, "并入："))
		}
	}
	out := map[string][]receipt{}
	for _, id := range ids {
		r := current[id]
		if r.Action == "dispute" && r.Old != "" && r.Claim != "" {
			out[r.Target] = append(out[r.Target], r)
			continue
		}
		switch r.Action {
		case "merge", "promote", "create", "supersede":
		default:
			continue
		}
		if len(r.Quotes) == 0 || r.Target == "" {
			continue
		}
		if r.New == "" {
			matches := journal[r.Target+"\x00"+r.Card+"\x00"+r.citations()]
			if len(matches) != 1 {
				continue
			}
			r.New = matches[0]
		}
		if strings.TrimSpace(r.New) != "" {
			out[r.Target] = append(out[r.Target], r)
		}
	}
	return out
}

// 一条说法的所有引用必须都能在已登记的工作树中精确且唯一定位。
func receiptSources(ws *core.Workspace, e *core.Entry, records []receipt) []match.Source {
	if e.S("status") != "verified" || len(records) == 0 {
		return nil
	}
	var out []match.Source
	for _, r := range records {
		if r.Action == "dispute" {
			continue
		}
		sentence := r.New
		if r.Action != "supersede" {
			sentence += "（依据：" + r.citations() + "）"
		}
		if strings.Count(e.Body(), sentence) != 1 {
			continue
		}
		var refs []match.Source
		proofSet := sha256.New()
		for _, q := range r.Quotes {
			fp := bytes.TrimSpace([]byte(q.Text))
			if len(bytes.Join(bytes.Fields(fp), nil)) < 8 || bytes.Contains(fp, []byte("...")) {
				break
			}
			file := q.Repo + ":" + q.Path
			data := sourceFile(ws, file)
			pos := bytes.Index(data, fp)
			if strings.HasSuffix(q.Path, ".go") {
				if start, complete := formattedDeclaration(data, fp); complete {
					if start < 0 {
						break
					}
					hash := LineHash(fp)
					fmt.Fprintf(proofSet, "%q %s\n", file, hash)
					refs = append(refs, match.Source{File: file, Line: 1 + bytes.Count(data[:start], []byte("\n")), LineHash: hash, Digest: fmt.Sprintf("%x", sha256.Sum256(data))})
					continue
				}
			}
			if pos < 0 || bytes.Contains(data[pos+1:], fp) {
				break
			}
			line := 1 + bytes.Count(data[:pos], []byte("\n"))
			start := bytes.LastIndexByte(data[:pos], '\n') + 1
			end := pos + len(fp)
			if offset := bytes.IndexByte(data[end:], '\n'); offset >= 0 {
				end += offset
			} else {
				end = len(data)
			}
			full := bytes.TrimSpace(data[start:end])
			if (bytes.HasPrefix(full, []byte("//")) || bytes.HasPrefix(full, []byte("#"))) && !bytes.HasPrefix(fp, full) {
				break
			}
			hash := LineHash(full)
			fmt.Fprintf(proofSet, "%q %s\n", file, hash)
			refs = append(refs, match.Source{File: file, Line: line, LineHash: hash, Digest: fmt.Sprintf("%x", sha256.Sum256(data))})
		}
		// 保留失效标记。丢弃记录会让旧句在下一轮重新从速览或正文进入提示。
		s := match.Source{File: r.Quotes[0].Repo + ":" + r.Quotes[0].Path}
		if len(refs) == len(r.Quotes) {
			s = refs[0]
			s.LineHash = fmt.Sprintf("%x", proofSet.Sum(nil))
			s.Support = refs[1:]
		} else {
			q := r.Quotes[len(refs)]
			s.File = q.Repo + ":" + q.Path
		}
		s.ID = fmt.Sprintf("%x", sha256.Sum256([]byte(r.ID+"\x00"+r.New)))
		s.Text = core.Redact(r.New)
		s.Receipt = true
		out = append(out, s)
	}
	return out
}
