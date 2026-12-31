package ui

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/decide"
	"github.com/Episkey-G/codecairn/internal/fresh"
	"github.com/Episkey-G/codecairn/internal/inbox"
	"github.com/Episkey-G/codecairn/internal/ledger"
	"github.com/Episkey-G/codecairn/internal/proposal"
)

// 页面上的写操作。和命令行做的是同一件事，调用同一个函数：
//   archive  归档候选卡            = codecairn inbox done <卡>
//   confirm  确认一条核实提议      = codecairn confirm <id>（逐条，人点了才算）
//   drop     驳回一条核实提议      （删提议文件，条目不动）
//   stamp    人直接核实            = codecairn stamp <id>
//   check    重新检查一条的新鲜度  = codecairn check <id>
//   triage-limit  改每天自动处理的花费上限，写进用户配置（所有知识库合计）
//   open     用系统默认程序打开条目或候选卡（编辑交给编辑器 / Obsidian）

// NewToken 生成写操作的令牌。
func NewToken() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// allowWrite 判断一个非 GET 请求能不能进：开了写、是 POST 到 /api/act/、令牌对、来源是本页。
func (s *Server) allowWrite(r *http.Request) bool {
	if s.Token == "" || r.Method != http.MethodPost || !strings.HasPrefix(r.URL.Path, "/api/act/") {
		return false
	}
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Codecairn-Token")), []byte(s.Token)) != 1 {
		return false
	}
	if o := r.Header.Get("Origin"); o != "" && o != "http://"+r.Host {
		return false
	}
	return strings.HasPrefix(r.Header.Get("Content-Type"), "application/json")
}

type actReq struct {
	ID   string `json:"id"`
	File string `json:"file"`
	// 模型页用
	Name    string   `json:"name"`
	Key     string   `json:"key"`
	Delete  bool     `json:"delete"`
	Distill string   `json:"distill"`
	Judge   string   `json:"judge"`
	Bench   []string `json:"bench"`
	// 服务商：ID 是服务商 ID
	Label   string `json:"label"`
	API     string `json:"api"`
	BaseURL string `json:"base_url"`
	ModelID string `json:"model_id"`
	New     bool   `json:"new"`
	// 分诊的上限：没带的不改
	MaxUSDPerDay *float64 `json:"max_usd_per_day"`
	MaxItems     *int     `json:"max_items"`
}

type actFn func(ws *core.Workspace, store *core.Store, q actReq) (string, error)

func (s *Server) act(fn actFn) http.HandlerFunc {
	return s.actData(func(ws *core.Workspace, store *core.Store, q actReq) (any, error) {
		msg, err := fn(ws, store, q)
		return map[string]any{"msg": msg}, err
	})
}

// actData 是要回数据的操作（比如拉模型列表）：返回的对象并进 {"ok": true, ...}。
func (s *Server) actData(fn func(ws *core.Workspace, store *core.Store, q actReq) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
			return
		}
		var q actReq
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&q); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		ws, store, err := s.open(r)
		if err != nil {
			fail(w, err)
			return
		}
		data, err := fn(ws, store, q)
		if err != nil {
			fail(w, err)
			return
		}
		out := map[string]any{"ok": true}
		if m, ok := data.(map[string]any); ok {
			for k, v := range m {
				out[k] = v
			}
		}
		writeJSON(w, out)
	}
}

// pendingCard 只接受候选目录里、状态还是 pending 的卡的文件名，挡住路径穿越。
func pendingCard(ws *core.Workspace, name string) (string, error) {
	base := filepath.Base(name)
	if base == name && strings.HasSuffix(base, ".md") {
		p := filepath.Join(inbox.CardsDir(ws), base)
		if data, err := os.ReadFile(p); err == nil && frontKey.FindString(string(data)) != "" && strings.Contains(string(data), "status: pending") {
			return p, nil
		}
	}
	return "", core.Errorf("没有这张待处理的候选卡：%s", name)
}

func (s *Server) actions() map[string]actFn {
	m := s.baseActions()
	for k, v := range s.modelActions() {
		m[k] = v
	}
	// 观察档记下的决定：人标同意或不同意（= codecairn decisions agree|disagree <编号>）
	judge := func(agree bool) actFn {
		return func(ws *core.Workspace, _ *core.Store, q actReq) (string, error) {
			d, err := decide.Load(ws).Find(q.ID)
			if err != nil {
				return "", err
			}
			decide.Judge(ws, d, agree, "")
			if agree {
				return "记下了：同意", nil
			}
			return "记下了：不同意", nil
		}
	}
	m["decide-agree"], m["decide-disagree"] = judge(true), judge(false)
	return m
}

func (s *Server) baseActions() map[string]actFn {
	return map[string]actFn{
		// 改每天自动处理的花费上限（max_usd_per_day，写进用户配置，所有知识库合计）或条数上限（max_items，0 = 只按花费停，写进知识库的 codecairn.yml）
		"triage-limit": func(ws *core.Workspace, _ *core.Store, q actReq) (string, error) {
			if q.MaxItems != nil {
				if err := ws.SetTriageMaxItems(*q.MaxItems); err != nil {
					return "", err
				}
			}
			if q.MaxUSDPerDay == nil {
				return "已保存，下次处理时生效", nil
			}
			usd := *q.MaxUSDPerDay
			if err := core.SetMaxUSDPerDay(usd); err != nil {
				return "", err
			}
			if usd == 0 {
				return "已保存：每天不限花费，下次处理时生效", nil
			}
			return "已保存：所有知识库每天合计最多花 $" + strconv.FormatFloat(usd, 'f', -1, 64) + "，下次处理时生效", nil
		},
		"archive": func(ws *core.Workspace, _ *core.Store, q actReq) (string, error) {
			if _, err := pendingCard(ws, q.File); err != nil {
				return "", err
			}
			return strings.Join(inbox.Archive(ws, []string{q.File}), "\n"), nil
		},
		"confirm": func(ws *core.Workspace, store *core.Store, q actReq) (string, error) {
			if q.ID == "" {
				return "", core.Errorf("缺少条目 id")
			}
			var log []string
			n, err := proposal.Confirm(ws, store, []string{q.ID}, func(string) string { return "y" }, true, "", func(m string) { log = append(log, m) })
			if err != nil {
				return "", err
			}
			if n == 0 {
				why := "没有确认"
				if len(log) > 0 {
					why = strings.TrimSpace(log[len(log)-1])
				}
				return "", core.Errorf("%s", why)
			}
			return "已核实 " + q.ID, nil
		},
		"drop": func(ws *core.Workspace, _ *core.Store, q actReq) (string, error) {
			return "已驳回 " + q.ID + " 的提议", proposal.Drop(ws, q.ID, "human")
		},
		"stamp": func(ws *core.Workspace, store *core.Store, q actReq) (string, error) {
			e, err := store.Find(q.ID)
			if err != nil {
				return "", err
			}
			msgs, err := fresh.Stamp(ws, e, "", nil, "human")
			if err == nil {
				ledger.Journal(ws, "", "verify", e.ID, "human", "在 codecairn ui 里核实")
			}
			return strings.Join(msgs, "\n"), err
		},
		"check": func(ws *core.Workspace, store *core.Store, q actReq) (string, error) {
			e, err := store.Find(q.ID)
			if err != nil {
				return "", err
			}
			res := fresh.CheckEntry(ws, e, true, nil)
			if err := fresh.SaveStatus(ws, []*fresh.Result{res}, false); err != nil {
				return "", err
			}
			return fresh.FormatOne(res), nil
		},
		"open": func(ws *core.Workspace, store *core.Store, q actReq) (string, error) {
			var p string
			if q.File != "" {
				c, err := pendingCard(ws, q.File)
				if err != nil {
					return "", err
				}
				p = c
			} else {
				e, err := store.Find(q.ID)
				if err != nil {
					return "", err
				}
				p = e.Path
			}
			if err := OpenFile(p); err != nil {
				return "", core.Errorf("打不开 %s：%v", core.Display(p), err)
			}
			return "已用默认程序打开 " + core.Display(p), nil
		},
	}
}
