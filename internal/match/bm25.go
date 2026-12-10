package match

import (
	"math"
	"sort"
	"strings"
)

// BM25 是按关键词相近程度的兜底检索：路由打分（触发词、现象、标题）一个都没命中时才用，
// 只用标准库、不调模型。条目的词频在生成路由表时算好（state/bm25.json），热路径只读它。
//
// 词和路由打分一样切：中文按字二元组，英文和数字按词，去掉停用词；但这里记次数，
// 并按字段加权（标题、触发词各算 3 次，现象和问法 2 次，速览和正文 1 次）。
type BM25 struct {
	V     int            `json:"v"`
	AvgDL float64        `json:"avgdl"`
	DF    map[string]int `json:"df"`
	Docs  []BM25Doc      `json:"docs"`
}

// BM25Doc 是一条条目的词频。
type BM25Doc struct {
	ID  string         `json:"id"`
	Len int            `json:"len"`
	TF  map[string]int `json:"tf"`
}

// BM25Version 是 bm25.json 的格式版本。
const BM25Version = 1

const (
	bm25K1 = 1.2
	bm25B  = 0.75
	// bm25BodyMax 是正文最多算多少字：长条目的正文会把词频冲淡，也让 bm25.json 变大
	bm25BodyMax = 6000
)

// Terms 是文本的词和次数（中文字二元组、英文词，去掉停用词）。
func Terms(text string) map[string]int {
	text = Norm(text)
	out := map[string]int{}
	var run []rune
	flush := func() {
		for i := 0; i+1 < len(run); i++ {
			if k := string(run[i : i+2]); !stopBigrams[k] {
				out[k]++
			}
		}
		run = run[:0]
	}
	for _, ch := range text {
		if IsCJK(ch) {
			run = append(run, ch)
		} else {
			flush()
		}
	}
	flush()
	for _, t := range asciiToken.FindAllString(text, -1) {
		if !stopTokens[t] && len(t) >= 2 {
			out[t]++
		}
	}
	return out
}

// BM25Fields 是一条条目参与关键词检索的文字。
type BM25Fields struct {
	ID, Title, Gist, Body string
	Triggers, Symptoms    []string
}

// BuildBM25 生成关键词索引。
func BuildBM25(docs []BM25Fields) *BM25 {
	idx := &BM25{V: BM25Version, DF: map[string]int{}}
	total := 0
	for _, d := range docs {
		tf := map[string]int{}
		add := func(text string, w int) {
			for k, n := range Terms(text) {
				tf[k] += n * w
			}
		}
		add(d.Title, 3)
		add(strings.Join(d.Triggers, " "), 3)
		add(strings.Join(d.Symptoms, " "), 2)
		add(d.Gist, 1)
		add(head(d.Body, bm25BodyMax), 1)
		n := 0
		for k, c := range tf {
			n += c
			idx.DF[k]++
		}
		total += n
		idx.Docs = append(idx.Docs, BM25Doc{ID: d.ID, Len: n, TF: tf})
	}
	if len(idx.Docs) > 0 {
		idx.AvgDL = float64(total) / float64(len(idx.Docs))
	}
	return idx
}

// BM25Hit 是一次关键词检索的结果。Terms 是提问里对上的词（最多 5 个，按贡献排序），用来解释为什么提示。
type BM25Hit struct {
	ID    string
	Score float64
	Terms []string
}

// Search 在 allowed 里的条目中按 BM25 打分（allowed 为 nil 表示全部），返回分数不低于 minScore、
// 且至少对上 minTerms 个不同的词的条目，按分数降序，最多 topK 条。
func (idx *BM25) Search(text string, allowed map[string]bool, minScore float64, minTerms, topK int) []BM25Hit {
	if idx == nil || len(idx.Docs) == 0 {
		return nil
	}
	q := Terms(text)
	n := float64(len(idx.Docs))
	var hits []BM25Hit
	for _, d := range idx.Docs {
		if allowed != nil && !allowed[d.ID] {
			continue
		}
		type part struct {
			t string
			s float64
		}
		var parts []part
		score := 0.0
		for t := range q {
			tf := float64(d.TF[t])
			if tf == 0 {
				continue
			}
			df := float64(idx.DF[t])
			idf := math.Log(1 + (n-df+0.5)/(df+0.5))
			norm := 1 - bm25B + bm25B*float64(d.Len)/math.Max(idx.AvgDL, 1)
			s := idf * tf * (bm25K1 + 1) / (tf + bm25K1*norm)
			score += s
			parts = append(parts, part{t, s})
		}
		if len(parts) < minTerms || score < minScore {
			continue
		}
		sort.Slice(parts, func(i, j int) bool { return parts[i].s > parts[j].s })
		var ts []string
		for i := 0; i < len(parts) && i < 5; i++ {
			ts = append(ts, parts[i].t)
		}
		hits = append(hits, BM25Hit{ID: d.ID, Score: score, Terms: ts})
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].Score > hits[j].Score })
	if topK > 0 && len(hits) > topK {
		hits = hits[:topK]
	}
	return hits
}
