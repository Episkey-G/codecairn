package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Episkey-G/codecairn/internal/ab"
	"github.com/Episkey-G/codecairn/internal/core"
)

// effectCmd：codecairn effect [--json]  知识库帮了多少：只看对照测试（同一批题有/无知识库各跑几次）的结果。
// 装前装后、用上没用上这类观察数据比的是难度不同的问题，看不出知识库的作用，不再给结论。
func effectCmd(rest []string, root string, env *Env) (int, error) {
	a, err := parse(rest, []string{"json"}, []string{"days"})
	if err != nil {
		return 0, err
	}
	ws, _, err := open(root)
	if err != nil {
		return 0, err
	}
	return showAB(ws, a.bools["json"], env)
}

func showAB(ws *core.Workspace, asJSON bool, env *Env) (int, error) {
	r := ab.LoadResult(ws)
	if asJSON {
		b, err := json.MarshalIndent(r, "", "  ")
		if err != nil {
			return 0, err
		}
		env.out(string(b))
		return 0, nil
	}
	for _, l := range r.Text() {
		env.out(l)
	}
	return 0, nil
}

// abCmd：codecairn ab [run|hints] …  有/无知识库的对照测试
//
//	codecairn ab                      看最近一次结果
//	codecairn ab hints [--only q1,q2] 看每题“有知识库”组会拿到的提示（不调模型）
//	codecairn ab run [--model haiku] [--judge M] [--runs 2] [--parallel 4] [--only q1,q2]
//	codecairn ab run --steer builtin|<文件> [--steer-on-kb]  比较一段省步骤的引导语（结果另存，不进“效果”页）
func abCmd(rest []string, root string, env *Env) (int, error) {
	a, err := parse(rest, []string{"json", "steer-on-kb"}, []string{"model", "judge", "runs", "parallel", "only", "timeout", "steer"})
	if err != nil {
		return 0, err
	}
	ws, _, err := open(root)
	if err != nil {
		return 0, err
	}
	sub := ""
	if len(a.pos) > 0 {
		sub = a.pos[0]
	}
	if sub == "" || sub == "show" {
		return showAB(ws, a.bools["json"], env)
	}
	qs, err := ab.LoadQuestions(ws)
	if err != nil {
		return 0, err
	}
	only := map[string]bool{}
	for _, id := range strings.Split(a.vals["only"], ",") {
		if id = strings.TrimSpace(id); id != "" {
			only[id] = true
		}
	}
	switch sub {
	case "hints":
		for _, q := range qs {
			if len(only) > 0 && !only[q.ID] {
				continue
			}
			h, kind := ab.HintKind(ws, q)
			tag := map[string]string{"hit": "命中条目", "catalog": "没命中，给目录", "": "没有提示"}[kind]
			env.out(fmt.Sprintf("== %s（%s）%s\n%s\n", q.ID, tag, q.Q, h))
		}
		return 0, nil
	case "run":
		opt := ab.Options{Model: a.vals["model"], Judge: a.vals["judge"], Reps: 2, Parallel: 4, Only: only,
			Log: func(f string, x ...any) { fmt.Fprintf(os.Stderr, f+"\n", x...) }}
		for k, p := range map[string]*int{"runs": &opt.Reps, "parallel": &opt.Parallel} {
			if v := a.vals[k]; v != "" {
				if *p, err = strconv.Atoi(v); err != nil || *p <= 0 {
					return 0, core.Errorf("--%s 要是正整数", k)
				}
			}
		}
		if v := a.vals["timeout"]; v != "" {
			if opt.Timeout, err = time.ParseDuration(v); err != nil {
				return 0, core.Errorf("--timeout 写成 10m 这样")
			}
		}
		switch v := a.vals["steer"]; v {
		case "":
			if a.bools["steer-on-kb"] {
				return 0, core.Errorf("--steer-on-kb 要和 --steer 一起用")
			}
		case "builtin":
			opt.Steer = ab.DefaultSteer
		default:
			b, err := os.ReadFile(v)
			if err != nil {
				return 0, core.Errorf("读不了引导语文件 %s：%v", v, err)
			}
			if opt.Steer = strings.TrimSpace(string(b)); opt.Steer == "" {
				return 0, core.Errorf("引导语文件 %s 是空的", v)
			}
		}
		opt.SteerOnKB = a.bools["steer-on-kb"]
		res, err := ab.Execute(ws, qs, opt)
		if err != nil {
			return 0, err
		}
		if err := ab.Save(ws, res); err != nil {
			return 0, err
		}
		for _, l := range res.Text() {
			env.out(l)
		}
		if res.Steer != "" {
			env.out("结果已写入 " + core.Display(ab.SteerResultPath(ws)) + "（不影响“效果”页）")
			return 0, nil
		}
		env.out("结果已写入 " + core.Display(ab.ResultPath(ws)) + "，界面“效果”页会显示")
		return 0, nil
	}
	return 0, core.Errorf("不认识的子命令 %s：用 ab、ab hints 或 ab run", sub)
}
