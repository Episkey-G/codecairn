package index

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/match"
)

// 向量按模型和实际送入模型的内容缓存。条目改了、删了、移出范围后旧向量不会被用到。
type embeddings map[string][]float32

func vectorInput(e *match.Entry, s match.Section) string {
	text := e.Title + "\n" + s.Heading
	if s.Heading == "" {
		text += "\n" + e.Gist + "\n" + strings.Join(e.Symptoms, " ")
	}
	return core.Head(text+"\n"+strings.Join(s.Lines, "\n"), 1400)
}

func vectorKey(model, text string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(model+"\x00"+text)))
}

func embed(model string, texts []string, timeout time.Duration) ([][]float32, int, error) {
	if strings.Contains(strings.ToLower(model), "cloud") || strings.TrimSpace(model) == "" {
		return nil, 0, fmt.Errorf("embedding_model 需要本机模型名")
	}
	payload, err := json.Marshal(map[string]any{"model": model, "input": texts})
	if err != nil {
		return nil, 0, err
	}
	client := http.Client{Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Post("http://127.0.0.1:11434/api/embed", "application/json", bytes.NewReader(payload))
	if err != nil {
		return nil, 0, fmt.Errorf("本机 Ollama 不可用，请检查 ollama serve")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil, 0, fmt.Errorf("Ollama HTTP %d，请检查本地模型 %q", res.StatusCode, model)
	}
	var r struct {
		Embeddings [][]float32
		Tokens     int `json:"prompt_eval_count"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(&r); err != nil || len(r.Embeddings) != len(texts) || r.Tokens < 0 {
		return nil, 0, fmt.Errorf("Ollama 向量响应无效")
	}
	for _, v := range r.Embeddings {
		if len(v) == 0 || len(v) != len(r.Embeddings[0]) {
			return nil, 0, fmt.Errorf("向量维度不一致")
		}
		var sum float64
		for _, x := range v {
			sum += float64(x) * float64(x)
		}
		if sum == 0 {
			return nil, 0, fmt.Errorf("Ollama 返回零向量")
		}
		for i, x := range v {
			v[i] = float32(float64(x) / math.Sqrt(sum))
		}
	}
	return r.Embeddings, r.Tokens, nil
}

func readEmbeddings(ws *core.Workspace) (embeddings, error) {
	b, err := os.ReadFile(ws.State("vectors.json"))
	if err != nil {
		return nil, err
	}
	var v embeddings
	if err = json.Unmarshal(b, &v); err != nil {
		return nil, err
	}
	return v, nil
}

// WriteVectors 只由用户显式 index 调用，hook 刷新本地索引不启动模型。
func WriteVectors(ws *core.Workspace, r *Route) (int, error) {
	model := ws.Settings.Route.EmbeddingModel
	if model == "" {
		return 0, nil
	}
	idx := LoadBM25(ws)
	if idx == nil {
		return 0, fmt.Errorf("缺少小节索引")
	}
	byID := map[string]*match.Entry{}
	for _, e := range r.Entries {
		byID[e.ID] = e
	}
	old, _ := readEmbeddings(ws)
	next := embeddings{}
	var inputs []string
	for _, doc := range idx.Docs {
		e := byID[doc.ID]
		if e == nil {
			continue
		}
		text := vectorInput(e, doc.Section)
		k := vectorKey(model, text)
		if _, ok := next[k]; ok {
			continue
		}
		next[k] = old[k]
		if len(old[k]) == 0 {
			inputs = append(inputs, text)
		}
	}
	for start := 0; start < len(inputs); start += 16 {
		batch := inputs[start:min(start+16, len(inputs))]
		vs, _, err := embed(model, batch, 60*time.Second)
		if err != nil {
			return 0, err
		}
		for i, v := range vs {
			next[vectorKey(model, batch[i])] = v
		}
	}
	return len(inputs), WriteJSONAtomic(ws.State("vectors.json"), next)
}

// Semantic 在当前作用域内做余弦检索。只补候选，不能用余弦分直接覆盖 BM25 分数。
func Semantic(ws *core.Workspace, idx *match.BM25, scope map[string]*match.Entry, text string) ([]match.Hit, int, error) {
	model := ws.Settings.Route.EmbeddingModel
	if model == "" || len(scope) == 0 || idx == nil {
		return nil, 0, nil
	}
	cache, err := readEmbeddings(ws)
	if err != nil {
		return nil, 0, fmt.Errorf("缺少向量，请运行 codecairn index")
	}
	vs, tokens, err := embed(model, []string{text}, 650*time.Millisecond)
	if err != nil {
		return nil, 0, err
	}
	q := vs[0]
	byID := map[string]match.Hit{}
	for _, d := range idx.Docs {
		e := scope[d.ID]
		if e == nil {
			continue
		}
		v := cache[vectorKey(model, vectorInput(e, d.Section))]
		if len(v) != len(q) {
			continue
		}
		var score float64
		for i, a := range q {
			score += float64(a) * float64(v[i])
		}
		if score < 0.6 || score <= byID[e.ID].Score {
			continue
		}
		sec := d.Section
		sec.Excerpt = sec.BestLine(text)
		byID[e.ID] = match.Hit{Entry: e, Section: sec, Score: score, Why: []string{fmt.Sprintf("语义相似 %.2f", score)}}
	}
	var hits []match.Hit
	for _, h := range byID {
		hits = append(hits, h)
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].Score == hits[j].Score {
			return hits[i].Entry.ID < hits[j].Entry.ID
		}
		return hits[i].Score > hits[j].Score
	})
	if k := ws.Settings.Route.TopK; k > 0 && len(hits) > k {
		hits = hits[:k]
	}
	return hits, tokens, nil
}
