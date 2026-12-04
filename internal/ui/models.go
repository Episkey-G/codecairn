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

// 模型页：像 Cherry Studio、LobeChat 那样按服务商配置。每个服务商一个地址、一把密钥；
// 填好后从服务商拉模型列表，挑要用的模型；再选沉淀、评测用哪个。每一步单独保存。
//
// 写到哪：服务商、启用的模型和选择写个人设置 ~/.config/codecairn/models.yml；密钥写系统钥匙串
// （或 0600 的 credentials 文件），都在知识库之外，不进 git。环境变量仍然优先。
// 密钥只进不出：页面只拿得到“从哪来”和末 4 位。

var localURL = regexp.MustCompile(`^http://(localhost|127\.0\.0\.1)(:\d+)?(/|$)`)

// providerView 是页面上的一个服务商。
type providerView struct {
	llm.ProviderDef
	KeySource string          `json:"key_source"` // env | keychain | file | ""（缺）| none
	KeyHint   string          `json:"key_hint,omitempty"`
	Enabled   []providerModel `json:"enabled"`
	Overrides bool            `json:"overrides"` // 内置服务商改过地址
}

type providerModel struct {
	ID    string          `json:"id"`
	Price core.ModelPrice `json:"price"`
	Used  bool            `json:"used"`
}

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
	used := map[string]bool{ws.Settings.Distill.Model: true, ws.Settings.Distill.JudgeModel: true}
	for _, b := range p.Bench.Models {
		used[b] = true
	}
	provs := []providerView{}
	for _, d := range llm.Providers() {
		v := providerView{ProviderDef: d, Enabled: []providerModel{}}
		v.KeySource, v.KeyHint = d.KeyState()
		v.Overrides = d.Builtin && d.BaseURL != d.DefaultBaseURL
		for _, m := range d.Models {
			v.Enabled = append(v.Enabled, providerModel{ID: m, Price: d.ModelConfig(m).Price, Used: used[d.ID+"/"+m]})
		}
		provs = append(provs, v)
	}
	bench := p.Bench.Models
	if bench == nil {
		bench = []string{}
	}
	writeJSON(w, map[string]any{
		"providers": provs,
		"choices":   llm.Choices(ws),
		"distill":   map[string]string{"model": ws.Settings.Distill.Model, "judge_model": ws.Settings.Distill.JudgeModel, "kb_model": ws.KBDistill.Model, "kb_judge_model": ws.KBDistill.JudgeModel, "personal_model": p.Distill.Model, "personal_judge_model": p.Distill.JudgeModel},
		"bench":     bench,
		"store":     secrets.BackendLabel(),
		"personal":  core.Display(core.PersonalPath()),
		"claude":    llm.ClaudeBin() != "",
		"warn":      warn,
	})
}

// fetchModels 向服务商要模型列表（会用到密钥、会发外网请求，所以和写操作一样要令牌）。
func (s *Server) fetchModels(_ *core.Workspace, q actReq) (any, error) {
	d, ok := llm.FindProvider(q.ID)
	if !ok {
		return nil, core.Errorf("没有服务商 %s", q.ID)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	ms, err := llm.FetchModels(ctx, d)
	if err != nil {
		return nil, core.Errorf("%s 没给模型列表：%s。可以手动填模型 ID", d.Name, core.Head(err.Error(), 300))
	}
	return map[string]any{"models": ms}, nil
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
		// 加一个服务商，或改它的名字、接口格式、地址。内置服务商地址留空 = 恢复默认
		"provider-save": func(_ *core.Workspace, _ *core.Store, q actReq) (string, error) {
			id := strings.TrimSpace(q.ID)
			if err := llm.ValidProviderID(id); err != nil {
				return "", err
			}
			builtin := llm.IsBuiltinProvider(id)
			base := strings.TrimRight(strings.TrimSpace(q.BaseURL), "/")
			if base != "" && !strings.HasPrefix(base, "https://") && !localURL.MatchString(base) {
				return "", core.Errorf("地址要以 https:// 开头（本机的 http://localhost 也可以）")
			}
			if !builtin && base == "" {
				return "", core.Errorf("缺地址")
			}
			if q.API != "" && q.API != "openai" && q.API != "anthropic" {
				return "", core.Errorf("接口格式只能是 openai 或 anthropic")
			}
			p, err := core.LoadPersonal()
			if err != nil {
				return "", err
			}
			if p.Providers == nil {
				p.Providers = map[string]core.Provider{}
			}
			cur, exists := p.Providers[id]
			if q.New && (exists || builtin) {
				return "", core.Errorf("已经有服务商 %s 了", id)
			}
			cur.BaseURL = base
			if builtin {
				// 内置的只记改过的地址和接口格式
				def, _ := llm.FindProvider(id)
				if base == def.DefaultBaseURL {
					cur.BaseURL = ""
				}
				cur.API = ""
				if q.API != "" && q.API != def.API && cur.BaseURL != "" {
					cur.API = q.API
				}
			} else {
				cur.API = q.API
				if cur.API == "" {
					cur.API = "openai"
				}
				cur.Name = strings.TrimSpace(q.Label)
				if len([]rune(cur.Name)) > 40 {
					return "", core.Errorf("名字太长")
				}
				cur.KeyEnv = llm.KeyEnvFor(id)
			}
			p.Providers[id] = cur
			if err := core.SavePersonal(p); err != nil {
				return "", err
			}
			if q.New {
				return "已添加服务商 " + id + "，下一步填密钥", nil
			}
			return "已保存 " + id + " 的地址", nil
		},
		"provider-remove": func(_ *core.Workspace, _ *core.Store, q actReq) (string, error) {
			if llm.IsBuiltinProvider(q.ID) {
				return "", core.Errorf("内置服务商不能删；不用就不填密钥")
			}
			p, err := core.LoadPersonal()
			if err != nil {
				return "", err
			}
			if _, ok := p.Providers[q.ID]; !ok {
				return "", core.Errorf("没有服务商 %s", q.ID)
			}
			delete(p.Providers, q.ID)
			return "已删除服务商 " + q.ID + "（密钥还在，要删请先删密钥）", core.SavePersonal(p)
		},
		// 启用或停用服务商下的一个模型
		"provider-model": func(_ *core.Workspace, _ *core.Store, q actReq) (string, error) {
			d, ok := llm.FindProvider(q.ID)
			if !ok {
				return "", core.Errorf("没有服务商 %s", q.ID)
			}
			m := strings.TrimSpace(q.ModelID)
			if err := llm.ValidModelID(m); err != nil {
				return "", err
			}
			p, err := core.LoadPersonal()
			if err != nil {
				return "", err
			}
			if p.Providers == nil {
				p.Providers = map[string]core.Provider{}
			}
			cur := p.Providers[q.ID]
			var keep []string
			for _, x := range d.Models {
				if x != m {
					keep = append(keep, x)
				}
			}
			msg := "已停用 " + q.ID + "/" + m
			if !q.Delete {
				keep = append(keep, m)
				msg = "已启用 " + q.ID + "/" + m
			}
			cur.Models = keep
			p.Providers[q.ID] = cur
			return msg, core.SavePersonal(p)
		},
		// 检查服务商的地址和密钥
		"provider-check": func(_ *core.Workspace, _ *core.Store, q actReq) (string, error) {
			d, ok := llm.FindProvider(q.ID)
			if !ok {
				return "", core.Errorf("没有服务商 %s", q.ID)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			return llm.CheckProvider(ctx, d)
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
