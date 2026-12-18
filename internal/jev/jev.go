// Package jev 仅在知识库和用户都选择启用时发送简短的判断请求。
package jev

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/Episkey-G/codecairn/internal/core"
)

const model = "jev-1.16.0"
const endpoint = "https://api.typesafe.ai/v1/systemone"

type Usage struct {
	Status string `json:"status,omitempty"`
	Input  int    `json:"input_tokens,omitempty"`
	Output int    `json:"output_tokens,omitempty"`
}

func Enabled(ws *core.Workspace) bool {
	return ws.Settings.Route.Jev && strings.TrimSpace(os.Getenv("CODECAIRN_JEV_API_KEY")) != ""
}

type question struct {
	Type         string `json:"type"`
	Instructions string `json:"instructions"`
}
type answer struct {
	Type string   `json:"type"`
	Noul *float64 `json:"noul"`
}

var sensitive = regexp.MustCompile("(?i)(authorization|bearer |cookie:|sk-[a-z0-9_-]{12,}|https?://[^ /]+@|-----BEGIN )")

// Ask 批量判断同一个问题下的候选。缺少任何一个结果就保留原排序。
// 缓存文件名只含请求哈希，内容只有概率，不落地问题、密钥或返回原文。
func Ask(ws *core.Workspace, state string, checks []string) ([]float64, Usage) {
	if !Enabled(ws) || len(checks) == 0 || strings.TrimSpace(state) == "" {
		return nil, Usage{Status: "disabled"}
	}
	qs := map[string]question{}
	for i, c := range checks {
		qs[fmt.Sprintf("q%d", i)] = question{"noul", c}
	}
	text := state + "\n" + strings.Join(checks, "\n")
	if sensitive.MatchString(text) || core.Redact(text) != text {
		return nil, Usage{Status: "sensitive"}
	}
	payload, err := json.Marshal(map[string]any{"model": model, "state": state, "questions": qs})
	if err != nil || len(payload) > 32768 {
		return nil, Usage{Status: "invalid"}
	}
	path := ws.State("jev", fmt.Sprintf("%x.json", sha256.Sum256(payload)))
	var vals []*float64
	if b, err := os.ReadFile(path); err == nil && json.Unmarshal(b, &vals) == nil && len(vals) == len(checks) {
		var scores []float64
		for _, v := range vals {
			if v == nil || *v < 0 || *v > 1 {
				break
			}
			scores = append(scores, *v)
		}
		if len(scores) == len(checks) {
			return scores, Usage{Status: "cached"}
		}
	}
	req, err := http.NewRequest("POST", endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, Usage{Status: "invalid"}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(os.Getenv("CODECAIRN_JEV_API_KEY")))
	client := http.Client{Timeout: 1200 * time.Millisecond, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return nil, Usage{Status: "unavailable"}
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, Usage{Status: fmt.Sprintf("http_%d", res.StatusCode)}
	}
	var result struct {
		Answers map[string]answer `json:"answers"`
		Usage   Usage             `json:"usage"`
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, 65537))
	if err != nil || len(b) > 65536 || json.Unmarshal(b, &result) != nil || len(result.Answers) != len(qs) || result.Usage.Input < 0 || result.Usage.Output < 0 {
		return nil, Usage{Status: "invalid"}
	}
	scores := make([]float64, len(qs))
	for i := range scores {
		a := result.Answers[fmt.Sprintf("q%d", i)]
		if a.Type != "noul" || a.Noul == nil || *a.Noul < 0 || *a.Noul > 1 {
			return nil, Usage{Status: "invalid"}
		}
		scores[i] = *a.Noul
	}
	if os.MkdirAll(ws.State("jev"), 0700) == nil {
		if encoded, err := json.Marshal(scores); err == nil {
			_ = os.WriteFile(path, encoded, 0600)
		}
	}
	result.Usage.Status = "ok"
	return scores, result.Usage
}

// EstimatedUSD 以公开标准单价估算预算，不计临时折扣。实际账单以服务端为准。
func (u Usage) EstimatedUSD() float64 { return float64(u.Input) * 0.042 / 1e6 }
