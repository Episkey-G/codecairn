package ui

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/llm"
	"github.com/Episkey-G/codecairn/internal/secrets"
)

// 模型页：选沉淀和评测用哪个模型、填密钥、加自己的端点、测连通。
//
// 写到哪：选择和自定义端点写个人设置 ~/.config/codecairn/models.yml；密钥写系统钥匙串
// （或 0600 的 credentials 文件），都在知识库之外，不进 git。环境变量仍然优先。
// 密钥只进不出：页面只拿得到“从哪来”和末 4 位。

type modelForm struct {
	API       string  `json:"api"`
	BaseURL   string  `json:"base_url"`
	Model     string  `json:"model"`
	KeyEnv    string  `json:"key_env"`
	JSONMode  bool    `json:"json_mode"`
	PriceIn   float64 `json:"price_in"`
	PriceOut  float64 `json:"price_out"`
	PriceRead float64 `json:"price_read"`
}

var modelNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,39}$`)

func (s *Server) models(w http.ResponseWriter, r *http.Request) {
	ws, _, err := s.open(r)
	if err != nil {
		fail(w, err)
		return
	}
	p, perr := core.LoadPersonal()
	warn := ""
	if perr != nil {
		warn = perr.Error()
	}
	list := llm.List(ws)
	if list == nil {
		list = []llm.Info{}
	}
	bench := p.Bench.Models
	if bench == nil {
		bench = []string{}
	}
	writeJSON(w, map[string]any{
		"models":   list,
		"distill":  map[string]string{"model": ws.Settings.Distill.Model, "judge_model": ws.Settings.Distill.JudgeModel, "kb_model": ws.KBDistill.Model, "kb_judge_model": ws.KBDistill.JudgeModel, "personal_model": p.Distill.Model, "personal_judge_model": p.Distill.JudgeModel},
		"bench":    bench,
		"store":    secrets.BackendLabel(),
		"personal": core.Display(core.PersonalPath()),
		"claude":   llm.ClaudeBin() != "",
		"warn":     warn,
		"presets":  llm.PresetNames(),
	})
}

func modelExists(ws *core.Workspace, name string) bool {
	_, err := llm.Resolve(ws, name)
	return err == nil
}

func (s *Server) modelActions() map[string]actFn {
	return map[string]actFn{
		// 存或删一个密钥。name 是环境变量名（DEEPSEEK_API_KEY）
		"model-key": func(_ *core.Workspace, _ *core.Store, q actReq) (string, error) {
			if q.Delete {
				if err := secrets.Delete(q.Name); err != nil {
					return "", err
				}
				return "已删除 " + q.Name, nil
			}
			if err := secrets.Set(q.Name, q.Key); err != nil {
				return "", err
			}
			return "已保存 " + q.Name + " 到" + secrets.BackendLabel(), nil
		},
		// 加或改一个自定义端点（个人设置）
		"model-save": func(ws *core.Workspace, _ *core.Store, q actReq) (string, error) {
			if !modelNameRe.MatchString(q.Name) {
				return "", core.Errorf("名字只能用小写字母、数字和 . _ -，40 个字符以内")
			}
			f := q.Model
			if f == nil {
				return "", core.Errorf("缺少端点配置")
			}
			if f.API != "openai" && f.API != "anthropic" {
				return "", core.Errorf("接口格式只能是 openai 或 anthropic")
			}
			if !strings.HasPrefix(f.BaseURL, "https://") && !strings.HasPrefix(f.BaseURL, "http://localhost") && !strings.HasPrefix(f.BaseURL, "http://127.0.0.1") {
				return "", core.Errorf("地址要以 https:// 开头（本机的 http://localhost 也可以）")
			}
			if strings.TrimSpace(f.Model) == "" {
				return "", core.Errorf("缺模型名")
			}
			if f.KeyEnv != "" {
				if err := secrets.ValidName(f.KeyEnv); err != nil {
					return "", err
				}
			}
			p, err := core.LoadPersonal()
			if err != nil {
				return "", err
			}
			if p.Models == nil {
				p.Models = map[string]core.ModelConfig{}
			}
			p.Models[q.Name] = core.ModelConfig{API: f.API, BaseURL: strings.TrimRight(strings.TrimSpace(f.BaseURL), "/"), Model: strings.TrimSpace(f.Model),
				APIKeyEnv: f.KeyEnv, JSONMode: f.JSONMode, Price: core.ModelPrice{Input: f.PriceIn, Output: f.PriceOut, CacheRead: f.PriceRead}}
			if err := core.SavePersonal(p); err != nil {
				return "", err
			}
			return "已保存端点 " + q.Name, nil
		},
		"model-remove": func(_ *core.Workspace, _ *core.Store, q actReq) (string, error) {
			p, err := core.LoadPersonal()
			if err != nil {
				return "", err
			}
			if _, ok := p.Models[q.Name]; !ok {
				return "", core.Errorf("个人设置里没有 %s", q.Name)
			}
			delete(p.Models, q.Name)
			return "已删除端点 " + q.Name, core.SavePersonal(p)
		},
		// 选沉淀模型、对照模型、评测默认用的模型（空字符串 = 跟知识库配置走）
		"model-choose": func(ws *core.Workspace, _ *core.Store, q actReq) (string, error) {
			for _, n := range append([]string{q.Distill, q.Judge}, q.Bench...) {
				if n != "" && !modelExists(ws, n) {
					return "", core.Errorf("不认识的模型 %s", n)
				}
			}
			p, err := core.LoadPersonal()
			if err != nil {
				return "", err
			}
			p.Distill.Model, p.Distill.JudgeModel = q.Distill, q.Judge
			bench := []string{}
			seen := map[string]bool{}
			for _, n := range q.Bench {
				if n != "" && !seen[n] {
					seen[n] = true
					bench = append(bench, n)
				}
			}
			sort.Strings(bench)
			p.Bench.Models = bench
			return "已保存模型选择", core.SavePersonal(p)
		},
		"model-test": func(ws *core.Workspace, _ *core.Store, q actReq) (string, error) {
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			r, err := llm.Ping(ctx, ws, q.Name)
			if err != nil {
				return "", core.Errorf("%s 连不上：%s", q.Name, core.Head(err.Error(), 300))
			}
			cost := ""
			if r.Usage.CostUSD > 0 {
				cost = fmt.Sprintf("，$%.5f", r.Usage.CostUSD)
			}
			return fmt.Sprintf("%s 可用：%.1f 秒，回复“%s”（输入 %d、输出 %d tokens%s）", q.Name, r.Latency.Seconds(), core.Head(strings.TrimSpace(r.Text), 40),
				r.Usage.InputTokens+r.Usage.CacheRead+r.Usage.CacheWrite, r.Usage.OutputTokens, cost), nil
		},
	}
}
