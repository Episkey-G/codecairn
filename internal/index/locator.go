package index

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/match"
)

// 仅对条目声明的普通小文件定位，避免大文件或仓库外的软链接拖慢提问。
const maxSourceSize = 2 << 20

func sourceFile(ws *core.Workspace, file string) []byte {
	repo, path, ok := strings.Cut(file, ":")
	if !ok || !fs.ValidPath(path) || ws.Repos[repo] == "" {
		return nil
	}
	root, err := os.OpenRoot(ws.Repos[repo])
	if err != nil {
		return nil
	}
	defer root.Close()
	info, err := root.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxSourceSize {
		return nil
	}
	f, err := root.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxSourceSize+1))
	if err != nil || len(b) > maxSourceSize || bytes.IndexByte(b, 0) >= 0 {
		return nil
	}
	return b
}

// 只保存唯一位置和文件摘要，绝不把原文指纹或任意源码拼入提示。
func locate(ws *core.Workspace, repo, revision string, c core.Claim) match.Source {
	s := match.Source{ID: ClaimID(repo, revision, c), File: repo + ":" + c.File, Text: core.Redact(c.Text)}
	fp := strings.TrimSpace(c.Fingerprint)
	if fp == "" || strings.ContainsAny(fp, "\r\n") {
		return s
	}
	b := sourceFile(ws, s.File)
	i := bytes.Index(b, []byte(fp))
	if i < 0 || bytes.Contains(b[i+1:], []byte(fp)) {
		return s
	}
	s.Line = 1 + bytes.Count(b[:i], []byte("\n"))
	s.Branch, s.Input, s.Flow = branchRange(s.File, b, s.Line)
	s.Digest = fmt.Sprintf("%x", sha256.Sum256(b))
	s.LineHash = LineHash(bytes.Split(b, []byte("\n"))[s.Line-1])
	return s
}

// CurrentSource 在发送行号前核对工作树，文件移动、插行或缺失都不能沿用旧位置。
func CurrentSource(ws *core.Workspace, s match.Source) bool {
	if s.Line < 1 || s.Digest == "" {
		return false
	}
	b := sourceFile(ws, s.File)
	return len(b) > 0 && fmt.Sprintf("%x", sha256.Sum256(b)) == s.Digest
}

// symbolLocations 用 Markdown 已提到的标识符给出查找起点。只读登记的
// 明确路径，不递归展开 glob。标识符唯一出现只说明位置，不作事实核实。
func symbolLocations(ws *core.Workspace, e *core.Entry) []match.Source {
	names, wanted := namedSymbols(e)
	defs := map[string][]match.Source{}
	if len(names) == 0 {
		return nil
	}
	seen := map[string]bool{}
	count := map[string]int{}
	found := map[string]match.Source{}
	for _, a := range e.Anchors {
		if a.Verified == "" {
			continue
		}
		for _, p := range append(append([]string(nil), a.Paths...), a.Watch...) {
			if strings.ContainsAny(p, "*?[") {
				continue
			}
			file := a.Repo + ":" + p
			if seen[file] {
				continue
			}
			seen[file] = true
			data := sourceFile(ws, file)
			if data == nil {
				continue
			}
			for _, d := range definitions(file, data, wanted) {
				defs[d.Text] = append(defs[d.Text], d)
			}
			text := string(data)
			digest := ""
			for _, name := range names {
				if count[name] > 1 || privateName.MatchString(name) || !strings.Contains(text, name) || core.Redact(name) != name {
					continue
				}
				// 仅对包含目标字符串的行检查词边界，避免每个名字逐行遍历。
				for pos := 0; pos < len(text); {
					i := strings.Index(text[pos:], name)
					if i < 0 {
						break
					}
					i += pos
					start := strings.LastIndexByte(text[:i], '\n') + 1
					end := strings.IndexByte(text[i:], '\n')
					if end < 0 {
						end = len(text)
					} else {
						end += i
					}
					pos = end + 1
					if !core.ContainsWord(text[start:end], name) {
						continue
					}
					count[name]++
					if count[name] > 1 {
						break
					}
					if digest == "" {
						digest = fmt.Sprintf("%x", sha256.Sum256(data))
					}
					found[name] = match.Source{File: file, Text: name, Line: 1 + strings.Count(text[:start], "\n"), Digest: digest, LineHash: LineHash(data[start:end])}
				}
			}
		}
	}
	var out []match.Source
	for _, name := range names {
		if len(defs[name]) == 1 {
			out = append(out, defs[name][0])
		} else if len(defs[name]) == 0 && count[name] == 1 {
			out = append(out, found[name])
		}
	}
	return out
}

// LocalSymbols 仅用于显式查看证据。符号的定位成功不等于说明文字已核实。
func LocalSymbols(ws *core.Workspace, e *match.Entry) []match.Source {
	out := append([]match.Source(nil), e.Symbols...)
	var updated map[string]match.Source
	checked := map[string]bool{}
	for i, s := range out {
		if _, ok := checked[s.File]; !ok {
			checked[s.File] = CurrentSource(ws, s)
		}
		if checked[s.File] {
			continue
		}
		if updated == nil {
			updated = map[string]match.Source{}
			if doc, err := (&core.Store{WS: ws}).Load(e.Pack, e.ID); err == nil {
				for _, v := range symbolLocations(ws, doc) {
					updated[v.Text] = v
				}
			}
		}
		v := updated[s.Text]
		if v.File == s.File && v.LineHash == s.LineHash {
			out[i] = v
		} else {
			out[i].Line = 0
		}
	}
	return out
}
