package index

import (
	"bytes"
	"crypto/sha256"
	"fmt"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/match"
)

// ClaimID 不受行号偏移影响。修改说法、文件或指纹后，不能沿用旧巡检结论。
func ClaimID(repo, revision string, c core.Claim) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(repo+"\x00"+revision+"\x00"+c.File+"\x00"+c.Text+"\x00"+c.Fingerprint)))
}

func LineHash(line []byte) string {
	return fmt.Sprintf("%x", sha256.Sum256(bytes.TrimSpace(line)))
}

// LocalSources 每个文件只读一次。文件有变化时逐条重定位，检查完整证据行，
// 例如只匹配到变量名而其值已经改变时，旧说法不能继续用于回答。
func LocalSources(ws *core.Workspace, e *match.Entry) []match.Source {
	type snapshot struct {
		data   []byte
		digest string
	}
	files := map[string]snapshot{}
	result := append([]match.Source(nil), e.Sources...)
	var claims map[string]core.Claim
	var recovered, derived map[string]match.Source
	read := func(path string) snapshot {
		if f, ok := files[path]; ok {
			return f
		}
		data := sourceFile(ws, path)
		f := snapshot{data, fmt.Sprintf("%x", sha256.Sum256(data))}
		files[path] = f
		return f
	}
	for i := range result {
		s := &result[i]
		if s.Line == 0 {
			continue
		}
		if s.MovedFrom != "" && !missingPath(ws, s.MovedFrom) {
			s.Line = 0
			continue
		}
		file := read(s.File)
		valid := file.digest == s.Digest
		for _, proof := range s.Support {
			if read(proof.File).digest != proof.Digest {
				valid = false
				break
			}
		}
		if valid {
			continue
		}
		if s.Receipt || s.Symbol != "" {
			cache := &derived
			if s.Receipt {
				cache = &recovered
			}
			if *cache == nil {
				*cache = map[string]match.Source{}
				if doc, err := (&core.Store{WS: ws}).Load(e.Pack, e.ID); err == nil {
					var src []match.Source
					if s.Receipt {
						src = receiptSources(ws, doc, reviewed(ws)[e.ID])
					} else {
						src = derive(ws, doc)
					}
					for _, v := range src {
						(*cache)[v.ID] = v
					}
				}
			}
			if v, ok := (*cache)[s.ID]; ok && v.LineHash == s.LineHash && !v.Blocked && len(v.Support) == len(s.Support) {
				*s = v
			} else {
				s.Line = 0
			}
			continue
		}
		if claims == nil {
			claims = map[string]core.Claim{}
			if entry, err := (&core.Store{WS: ws}).Load(e.Pack, e.ID); err == nil {
				for _, a := range entry.Anchors {
					for _, c := range a.Claims {
						claims[ClaimID(a.Repo, a.Verified, c)] = c
					}
				}
			}
		}
		s.Line = 0
		c, ok := claims[s.ID]
		if !ok || len(file.data) == 0 {
			continue
		}
		fp := bytes.TrimSpace([]byte(c.Fingerprint))
		pos := bytes.Index(file.data, fp)
		if len(fp) == 0 || pos < 0 || bytes.Contains(file.data[pos+1:], fp) {
			continue
		}
		line := bytes.Count(file.data[:pos], []byte("\n"))
		if LineHash(bytes.Split(file.data, []byte("\n"))[line]) == s.LineHash {
			s.Line = line + 1
			s.Branch, s.Input, s.Flow = branchRange(s.File, file.data, s.Line)
		}
	}
	return result
}
